package runs

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Budget is what the broker needs to know before it forwards a request.
type Budget struct {
	RunID      string
	Credential string
	Limits     spec.Limits
	// Exceeded names the limit that is used up, or is empty.
	Exceeded string
	// Stop is set when the run is being stopped.
	Stop string
}

// BudgetOf checks that an attempt is still the agent's and how much of its
// budget is left.
func (s *Service) BudgetOf(ctx context.Context, agentID, attemptID string) (Budget, error) {
	c, err := s.current(ctx, s.st.Read(), agentID, attemptID)
	if err != nil {
		return Budget{}, err
	}
	b := Budget{RunID: c.runID, Credential: c.credential, Stop: c.stop}
	var sp, usage string
	var cost int64
	if err := s.st.Read().QueryRowContext(ctx, `SELECT spec, usage, cost FROM runs WHERE id = ?`, c.runID).Scan(&sp, &usage, &cost); err != nil {
		return b, err
	}
	var run spec.Run
	var used event.Tokens
	if err := json.Unmarshal([]byte(sp), &run); err != nil {
		return b, err
	}
	if err := json.Unmarshal([]byte(usage), &used); err != nil {
		return b, err
	}
	b.Limits = run.Limits
	b.Exceeded = exceeded(run.Limits, used, money.USD(cost))
	return b, nil
}

// exceeded names the first limit that usage reached.
func exceeded(l spec.Limits, t event.Tokens, cost money.USD) string {
	over := func(limit, used int64) bool { return limit > 0 && used >= limit }
	switch {
	case over(l.InputTokens, t.Input+t.CacheWrite):
		return "input_tokens"
	case over(l.OutputTokens, t.Output):
		return "output_tokens"
	case over(l.TotalTokens, t.Input+t.Output+t.CacheWrite):
		return "tokens"
	}
	if l.CostUSD != "" && l.CostUSD != "-1" {
		if max, err := money.Parse(l.CostUSD); err == nil && max > 0 && cost >= max {
			return "cost"
		}
	}
	return ""
}

// AddUsage counts tokens the broker saw for a run, prices them, and returns
// the limit they used up, if any.
func (s *Service) AddUsage(ctx context.Context, runID, model string, t event.Tokens) (string, error) {
	var over string
	err := s.st.Tx(ctx, "run.usage", func(tx *sqlitedb.Tx) error {
		var sp, usage string
		var cost int64
		var complete bool
		if err := tx.QueryRowContext(ctx, `SELECT spec, usage, cost, cost_complete FROM runs WHERE id = ?`, runID).Scan(&sp, &usage, &cost, &complete); err != nil {
			return err
		}
		var run spec.Run
		var used event.Tokens
		if err := json.Unmarshal([]byte(sp), &run); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(usage), &used); err != nil {
			return err
		}
		used = used.Add(t)
		p, ok, err := Price(ctx, tx, model)
		if err != nil {
			return err
		}
		var c money.USD
		if ok {
			if c, err = p.Cost(t); err != nil {
				return fmt.Errorf("price %s: %w", model, err)
			}
			cost += int64(c)
		} else {
			complete = false
		}
		if err := recordUsage(ctx, tx, runID, model, t, c, ok, 1); err != nil {
			return err
		}
		body, _ := json.Marshal(used)
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET usage = ?, tokens = ?, cost = ?, cost_complete = ? WHERE id = ?`,
			string(body), used.Input+used.Output+used.CacheWrite, cost, complete, runID); err != nil {
			return err
		}
		over = exceeded(run.Limits, used, money.USD(cost))
		return nil
	})
	return over, err
}

// MCPAccess is what the MCP gateway needs to serve one server to an attempt.
type MCPAccess struct {
	RunID string
	// Tools are the server's tools the run may call.
	Tools []string
	// Limit is the most MCP calls of the run; 0 means no limit.
	Limit int
	Stop  string
}

// MCPAccessOf checks that an attempt is still the agent's and returns what
// its task allows of an MCP server. A server the task does not name is not
// found.
func (s *Service) MCPAccessOf(ctx context.Context, agentID, attemptID, server string) (MCPAccess, error) {
	c, err := s.current(ctx, s.st.Read(), agentID, attemptID)
	if err != nil {
		return MCPAccess{}, err
	}
	var sp string
	if err := s.st.Read().QueryRowContext(ctx, `SELECT spec FROM runs WHERE id = ?`, c.runID).Scan(&sp); err != nil {
		return MCPAccess{}, err
	}
	var run spec.Run
	if err := json.Unmarshal([]byte(sp), &run); err != nil {
		return MCPAccess{}, err
	}
	for _, g := range run.Tools.MCP {
		if g.Server == server {
			return MCPAccess{RunID: c.runID, Tools: g.Tools, Limit: run.Limits.MCPCalls, Stop: c.stop}, nil
		}
	}
	return MCPAccess{}, apperr.New(apperr.CodeNotFound, "the run may not use the MCP server %q", server)
}

// MCPCall is one tool call through the gateway.
type MCPCall struct {
	RunID, AttemptID, Server, Tool string
	Allowed                        bool
	// Status is ok, error (the tool reported failure), failed (it could
	// not be reached), denied or limit.
	Status    string
	Message   string
	Arguments string
	Duration  time.Duration
}

// TakeMCPCall counts a call against the run's limit; false means the limit
// is used up and the call must not be made.
func (s *Service) TakeMCPCall(ctx context.Context, runID string, limit int) (bool, error) {
	ok := false
	err := s.st.Tx(ctx, "run.mcp_call", func(tx *sqlitedb.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE runs SET mcp_calls = mcp_calls + 1 WHERE id = ?1 AND (?2 <= 0 OR mcp_calls < ?2)`, runID, limit)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ok = n == 1
		if !ok {
			return nil
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "run", Action: "update", ID: runID})
	})
	return ok, err
}

// LogMCPCall keeps a call for the run's record.
func (s *Service) LogMCPCall(ctx context.Context, c MCPCall) error {
	const maxArgs = 4 << 10
	if len(c.Arguments) > maxArgs {
		c.Arguments = c.Arguments[:maxArgs] + "…"
	}
	return s.st.Tx(ctx, "run.mcp_log", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO mcp_calls (run_id, attempt_id, server, tool, allowed, status, message, arguments, duration_ms, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.RunID, c.AttemptID, c.Server, c.Tool, c.Allowed, c.Status, c.Message, c.Arguments, c.Duration.Milliseconds(), tx.NowMillis())
		return err
	})
}

// recordUsage adds tokens to the run's row for this hour, model and
// credential in usage_hours, which the Usage page reads.
func recordUsage(ctx context.Context, tx *sqlitedb.Tx, runID, model string, t event.Tokens, cost money.USD, priced bool, requests int64) error {
	if t == (event.Tokens{}) && requests == 0 {
		return nil
	}
	var unpriced int64
	if !priced {
		unpriced = t.Input + t.Output + t.CacheRead + t.CacheWrite
	}
	hour := tx.NowMillis() / 3_600_000 * 3_600_000
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_hours (hour, run_id, task_id, credential_id, agent_id, trigger_kind, model,
			input, output, cache_read, cache_write, cost, unpriced, requests)
		SELECT ?, r.id, r.task_id, COALESCE(a.credential_id, ''), r.agent_id, r.trigger_kind, ?, ?, ?, ?, ?, ?, ?, ?
		FROM runs r LEFT JOIN run_attempts a ON a.id = r.attempt_id WHERE r.id = ?
		ON CONFLICT (hour, run_id, model, credential_id) DO UPDATE SET
			input = input + excluded.input, output = output + excluded.output,
			cache_read = cache_read + excluded.cache_read, cache_write = cache_write + excluded.cache_write,
			cost = cost + excluded.cost, unpriced = unpriced + excluded.unpriced, requests = requests + excluded.requests`,
		hour, model, t.Input, t.Output, t.CacheRead, t.CacheWrite, int64(cost), unpriced, requests, runID)
	return err
}

// recordedUsage is what usage_hours already holds for a run's model.
func recordedUsage(ctx context.Context, tx *sqlitedb.Tx, runID, model string) (event.Tokens, error) {
	var t event.Tokens
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(input), 0), COALESCE(SUM(output), 0), COALESCE(SUM(cache_read), 0), COALESCE(SUM(cache_write), 0)
		FROM usage_hours WHERE run_id = ? AND model = ?`, runID, model).Scan(&t.Input, &t.Output, &t.CacheRead, &t.CacheWrite)
	return t, err
}
