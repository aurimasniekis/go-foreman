// Package broker forwards a run's model requests to the provider with the
// real API key, which never enters the container. It checks the run's budget
// before each request and counts the tokens of each answer.
package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Broker forwards requests.
type Broker struct {
	Runs  *runs.Service
	Creds *credentials.Service
	// Client sends to the provider; its transport decides which addresses are
	// reachable.
	Client *http.Client
	Log    *slog.Logger

	mu     sync.Mutex
	health map[string]string // credential → last reported health
}

// allowed are the provider paths a run may use.
func allowed(method, path string) bool {
	switch {
	case method == http.MethodPost && (path == "/v1/messages" || path == "/v1/messages/count_tokens"):
		return true
	case method == http.MethodGet && (path == "/v1/models" || strings.HasPrefix(path, "/v1/models/")):
		return true
	}
	return false
}

// forwarded are the request headers that reach the provider.
var forwarded = []string{"Anthropic-Version", "Anthropic-Beta", "Content-Type", "Accept", "User-Agent", "X-Stainless-Retry-Count", "X-Stainless-Timeout"} //nolint:gochecknoglobals // read-only

// fail answers in the shape of the Messages API, so the runtime shows the reason.
func fail(w http.ResponseWriter, status int, typ, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": typ, "message": message}})
}

// Serve forwards one request of an attempt. path is the provider path, such
// as /v1/messages.
func (b *Broker) Serve(w http.ResponseWriter, r *http.Request, agentID, attemptID, path string) {
	ctx := r.Context()
	if !allowed(r.Method, path) {
		fail(w, http.StatusNotFound, "not_found_error", "Foreman does not forward "+r.Method+" "+path)
		return
	}
	bud, err := b.Runs.BudgetOf(ctx, agentID, attemptID)
	if err != nil {
		if runs.ErrSuperseded(err) {
			fail(w, http.StatusConflict, "invalid_request_error", "This run attempt has ended.")
			return
		}
		b.Log.Error("broker: read the run", "attempt", attemptID, "error", err)
		fail(w, http.StatusInternalServerError, "api_error", "Foreman could not read the run.")
		return
	}
	if bud.Stop != "" {
		fail(w, http.StatusConflict, "invalid_request_error", "The run is being stopped.")
		return
	}
	if bud.Exceeded != "" {
		b.overBudget(ctx, bud.RunID, bud.Exceeded)
		fail(w, http.StatusTooManyRequests, "rate_limit_error", "The run used up its "+strings.ReplaceAll(bud.Exceeded, "_", " ")+" budget.")
		return
	}
	kind, secret, err := b.Creds.Open(ctx, bud.Credential)
	if err != nil || kind != runs.KindAPIKey {
		fail(w, http.StatusForbidden, "permission_error", "The run has no API key to use.")
		return
	}
	base, err := b.Creds.Endpoint(ctx, bud.Credential)
	if err != nil {
		fail(w, http.StatusInternalServerError, "api_error", "Foreman could not read the credential.")
		return
	}
	target := strings.TrimRight(base, "/") + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	// The administrator's endpoint and an allowed path.
	up, err := http.NewRequestWithContext(ctx, r.Method, target, r.Body) //nolint:gosec // see above
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request_error", "The request cannot be forwarded.")
		return
	}
	up.ContentLength = r.ContentLength
	for _, h := range forwarded {
		if v := r.Header.Values(h); len(v) > 0 {
			up.Header[h] = v
		}
	}
	up.Header.Set("X-Api-Key", secret)
	res, err := b.Client.Do(up) //nolint:gosec // as above
	if err != nil {
		if ctx.Err() == nil {
			b.Log.Warn("broker: the provider did not answer", "attempt", attemptID, "error", err)
		}
		fail(w, http.StatusBadGateway, "api_error", "The provider did not answer.")
		return
	}
	defer func() { _ = res.Body.Close() }()
	b.judge(ctx, bud.Credential, res)

	for k, v := range res.Header {
		if l := strings.ToLower(k); l == "content-type" || l == "request-id" || l == "retry-after" || strings.HasPrefix(l, "anthropic-ratelimit-") {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	counter := &usageCounter{stream: strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream")}
	flusher := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			counter.Write(buf[:n])
			if _, err := w.Write(buf[:n]); err != nil {
				break
			}
			_ = flusher.Flush()
		}
		if rerr != nil {
			break
		}
	}
	if res.StatusCode/100 != 2 || path != "/v1/messages" {
		return
	}
	model, tokens := counter.Result()
	if model == "" {
		return
	}
	over, err := b.Runs.AddUsage(context.WithoutCancel(ctx), bud.RunID, model, tokens)
	if err != nil {
		b.Log.Error("broker: count usage", "run", bud.RunID, "error", err)
		return
	}
	if over != "" {
		b.overBudget(ctx, bud.RunID, over)
	}
}

func (b *Broker) overBudget(ctx context.Context, runID, limit string) {
	msg := "The run used up its " + strings.ReplaceAll(limit, "_", " ") + " budget."
	if err := b.Runs.StopFor(context.WithoutCancel(ctx), runID, spec.StateBudgetExceeded, limit, msg); err != nil {
		b.Log.Error("broker: stop a run over budget", "run", runID, "error", err)
	}
}

// judge records what the provider's answer says about the credential.
func (b *Broker) judge(ctx context.Context, id string, res *http.Response) {
	health, reason, until := credentials.HealthOK, "", time.Time{}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		health, reason = credentials.HealthRejected, "The provider refused the key ("+res.Status+")."
	case res.StatusCode == http.StatusTooManyRequests:
		wait := 60 * time.Second
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		health, reason, until = credentials.HealthCooldown, "The provider asked to wait.", time.Now().Add(wait)
	case res.StatusCode/100 != 2:
		return
	}
	b.mu.Lock()
	if b.health == nil {
		b.health = map[string]string{}
	}
	same := b.health[id] == health && health == credentials.HealthOK
	b.health[id] = health
	b.mu.Unlock()
	if same {
		return
	}
	if err := b.Creds.Report(context.WithoutCancel(ctx), id, health, reason, until); err != nil {
		b.Log.Warn("broker: record credential health", "credential", id, "error", err)
	}
}

// usageCounter reads token counts from an answer as it passes: a JSON body,
// or the message_start and message_delta events of a stream.
type usageCounter struct {
	stream bool
	body   bytes.Buffer
	line   []byte
	model  string
	tokens event.Tokens
}

// apiUsage is the usage object of the Messages API.
type apiUsage struct {
	Input         int64 `json:"input_tokens"`
	Output        int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheCreation int64 `json:"cache_creation_input_tokens"`
	Creation      *struct {
		FiveMinutes int64 `json:"ephemeral_5m_input_tokens"`
		OneHour     int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (u apiUsage) tokens() event.Tokens {
	t := event.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheCreation}
	if u.Creation != nil {
		t.CacheWrite1h = u.Creation.OneHour
	}
	return t
}

const maxBody = 8 << 20

func (c *usageCounter) Write(p []byte) {
	if !c.stream {
		if c.body.Len()+len(p) <= maxBody {
			c.body.Write(p)
		}
		return
	}
	c.line = append(c.line, p...)
	for {
		i := bytes.IndexByte(c.line, '\n')
		if i < 0 {
			if len(c.line) > maxBody {
				c.line = c.line[:0]
			}
			return
		}
		c.event(bytes.TrimSpace(c.line[:i]))
		c.line = c.line[i+1:]
	}
}

func (c *usageCounter) event(line []byte) {
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return
	}
	var e struct {
		Type    string `json:"type"`
		Message *struct {
			Model string   `json:"model"`
			Usage apiUsage `json:"usage"`
		} `json:"message"`
		Usage *apiUsage `json:"usage"`
	}
	if json.Unmarshal(bytes.TrimSpace(data), &e) != nil {
		return
	}
	switch e.Type {
	case "message_start":
		if e.Message != nil {
			c.model, c.tokens = e.Message.Model, e.Message.Usage.tokens()
		}
	case "message_delta":
		if e.Usage != nil {
			// Counts in a delta are totals so far, not additions.
			t := e.Usage.tokens()
			c.tokens.Output = t.Output
			if t.Input > 0 {
				c.tokens.Input = t.Input
			}
			if t.CacheRead > 0 {
				c.tokens.CacheRead = t.CacheRead
			}
			if t.CacheWrite > 0 {
				c.tokens.CacheWrite, c.tokens.CacheWrite1h = t.CacheWrite, t.CacheWrite1h
			}
		}
	}
}

// Result is the model and tokens of the answer.
func (c *usageCounter) Result() (string, event.Tokens) {
	if c.stream {
		return c.model, c.tokens
	}
	var m struct {
		Model string   `json:"model"`
		Usage apiUsage `json:"usage"`
	}
	if json.Unmarshal(c.body.Bytes(), &m) != nil {
		return "", event.Tokens{}
	}
	return m.Model, m.Usage.tokens()
}
