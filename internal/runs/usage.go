package runs

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/spec"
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
		if ok {
			c, err := p.Cost(t)
			if err != nil {
				return fmt.Errorf("price %s: %w", model, err)
			}
			cost += int64(c)
		} else {
			complete = false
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
