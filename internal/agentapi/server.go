// Package agentapi is the protocol between the server and its execution
// agents, under /api/agent/v1. Agents dial out and poll; the server never
// connects to them. Every write names the attempt it is for, and a write for
// an attempt that is no longer the agent's is refused with 409.
package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/httpserver"
	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/broker"
	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/gateway"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Prefix is where the protocol is served.
const Prefix = "/api/agent/v1"

// Limits of what an agent may send.
const (
	MaxJSON  = 16 << 20
	MaxFile  = 2 << 30
	MaxModel = 64 << 20
	// MaxTerminal limits one batch of terminal records (base64 grows the
	// runner's 2 MiB batches).
	MaxTerminal = 4 << 20
	// MaxMCP limits an MCP request of the runtime.
	MaxMCP   = 4 << 20
	longPoll = 25 * time.Second
)

// SyncRequest is what an agent says when it polls.
type SyncRequest struct {
	Version string          `json:"version"`
	Host    json.RawMessage `json:"host,omitempty"`
	// Attempts are the attempts the agent has containers for.
	Attempts []runs.Report `json:"attempts"`
	// Wait asks the server to hold the answer until something changes.
	Wait bool `json:"wait,omitempty"`
}

// SyncResponse is what the agent should be running.
type SyncResponse struct {
	Attempts []runs.Assignment `json:"attempts"`
	// LeaseSeconds is how long the server waits for the next sync before it
	// gives the agent's attempts up.
	LeaseSeconds int `json:"lease_seconds"`
	// ClaudeCode is the Claude Code runs use: a channel, a version, or
	// "image". Agents keep it ready and lend it to the attempts.
	ClaudeCode string `json:"claude_code,omitempty"`
}

// ProgressRequest moves an attempt forward.
type ProgressRequest struct {
	State       string          `json:"state"`
	Message     string          `json:"message,omitempty"`
	Environment json.RawMessage `json:"environment,omitempty"`
}

// EventsRequest carries runner events.
type EventsRequest struct {
	Events []event.Event `json:"events"`
}

// EventsResponse says which runner events the server holds.
type EventsResponse struct {
	LastEvent int64 `json:"last_event"`
}

// TerminalRequest carries terminal records of an attempt, numbered by the
// runtime's recorder.
type TerminalRequest struct {
	Records []recording.Record `json:"records"`
}

// TerminalResponse says up to which record the server has stored.
type TerminalResponse struct {
	Stored uint64 `json:"stored"`
}

// FinishRequest ends an attempt.
type FinishRequest struct {
	Outcome spec.Outcome `json:"outcome"`
	// StateProblems say why the archive of a kind of kept state was not
	// sent, such as a directory over its limit.
	StateProblems map[string]string `json:"state_problems,omitempty"`
}

// Headers of a file upload.
const (
	HeaderSHA256      = "X-Foreman-Sha256"
	HeaderKind        = "X-Foreman-Kind"
	HeaderDescription = "X-Foreman-Description"
	// HeaderSize is the whole file's size and HeaderOffset where the body
	// starts, for an upload sent in parts. The server's answers carry
	// HeaderOffset too: how much of the file it holds.
	HeaderSize   = "X-Foreman-Size"
	HeaderOffset = "X-Foreman-Offset"
)

// Server serves the protocol.
type Server struct {
	Agents *agents.Service
	Runs   *runs.Service
	Creds  runs.Credentials
	Broker *broker.Broker
	MCP    *gateway.MCP
	Log    *slog.Logger
	// ClaudeCode reads the Claude Code setting; nil: the default.
	ClaudeCode func(context.Context) (string, error)
}

type agentKey struct{}

// Handler is the protocol's routes, behind agent authentication.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+Prefix+"/sync", s.sync)
	mux.HandleFunc("POST "+Prefix+"/attempts/{attempt}/progress", s.progress)
	mux.HandleFunc("POST "+Prefix+"/attempts/{attempt}/events", s.events)
	mux.HandleFunc("POST "+Prefix+"/attempts/{attempt}/terminal", s.terminal)
	mux.HandleFunc("PUT "+Prefix+"/attempts/{attempt}/files/{category}/{name...}", s.file)
	mux.HandleFunc("HEAD "+Prefix+"/attempts/{attempt}/files/{category}/{name...}", s.received)
	mux.HandleFunc("POST "+Prefix+"/attempts/{attempt}/finish", s.finish)
	mux.HandleFunc("GET "+Prefix+"/attempts/{attempt}/state/{kind}", s.state)
	mux.HandleFunc(Prefix+"/attempts/{attempt}/llm/{path...}", s.llm)
	mux.HandleFunc(Prefix+"/attempts/{attempt}/mcp/{server}", s.mcp)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			problem(w, apperr.New(apperr.CodeUnauthenticated, "send the agent token as a bearer token"))
			return
		}
		a, err := s.Agents.Authenticate(r.Context(), token)
		if err != nil {
			problem(w, err)
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentKey{}, a)))
	})
}

func agentOf(r *http.Request) agents.Agent {
	a, _ := r.Context().Value(agentKey{}).(agents.Agent)
	return a
}

// Problem is an error answer.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func problem(w http.ResponseWriter, err error) {
	code := apperr.CodeOf(err)
	status := apperr.HTTPStatus(code)
	msg := err.Error()
	if status >= 500 {
		msg = "the server failed; see its log"
	}
	if runs.ErrSuperseded(err) {
		code = "superseded"
	}
	reply(w, status, Problem{Code: string(code), Message: msg})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxJSON)).Decode(v); err != nil {
		problem(w, apperr.New(apperr.CodeInvalid, "the body is not valid JSON: %v", err))
		return false
	}
	return true
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	if apperr.HTTPStatus(apperr.CodeOf(err)) >= 500 && !errors.Is(err, context.Canceled) {
		s.Log.Error("agent api: "+what, "agent", agentOf(r).Name, "error", err)
	}
	problem(w, err)
}

func (s *Server) sync(w http.ResponseWriter, r *http.Request) {
	var req SyncRequest
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	a := agentOf(r)
	if err := s.Agents.Seen(ctx, a.ID, req.Host, req.Version); err != nil {
		s.fail(w, r, "record the agent", err)
		return
	}
	var wake <-chan struct{} // nil: answer at once
	if req.Wait {
		sub := s.Runs.Wake.Subscribe(1, "")
		defer sub.Close()
		wake = sub.C()
	}
	deadline := time.Now().Add(longPoll)
	for {
		as, err := s.Runs.Sync(ctx, a.Scheduling(), req.Attempts, s.Creds)
		if err != nil {
			s.fail(w, r, "sync", err)
			return
		}
		if wake == nil || changed(req.Attempts, as) || !time.Now().Before(deadline) {
			cc := claudecode.Default
			if s.ClaudeCode != nil {
				if cc, err = s.ClaudeCode(ctx); err != nil {
					s.fail(w, r, "read the Claude Code setting", err)
					return
				}
			}
			reply(w, http.StatusOK, SyncResponse{Attempts: as, LeaseSeconds: int(s.Runs.Lease.Seconds()), ClaudeCode: cc})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(time.Until(deadline)):
		case <-httpserver.Draining(ctx):
			wake = nil // shutting down: answer now
		}
		// The agent may have been disabled or drained meanwhile.
		if a, err = s.Agents.Get(ctx, a.ID); err != nil {
			s.fail(w, r, "read the agent", err)
			return
		}
	}
}

// changed reports whether the answer differs from what the agent has: a new
// attempt, a stop, or an attempt it should drop.
func changed(have []runs.Report, want []runs.Assignment) bool {
	if len(have) != len(want) {
		return true
	}
	for _, a := range want {
		if a.Stop != nil || !slices.ContainsFunc(have, func(r runs.Report) bool { return r.AttemptID == a.AttemptID }) {
			return true
		}
	}
	return false
}

func (s *Server) progress(w http.ResponseWriter, r *http.Request) {
	var req ProgressRequest
	if !decode(w, r, &req) {
		return
	}
	if err := s.Runs.Progress(r.Context(), agentOf(r).ID, r.PathValue("attempt"), req.State, req.Message, req.Environment); err != nil {
		s.fail(w, r, "progress", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	var req EventsRequest
	if !decode(w, r, &req) {
		return
	}
	last, err := s.Runs.Record(r.Context(), agentOf(r).ID, r.PathValue("attempt"), req.Events)
	if err != nil {
		s.fail(w, r, "record events", err)
		return
	}
	reply(w, http.StatusOK, EventsResponse{LastEvent: last})
}

func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	var req TerminalRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxTerminal)).Decode(&req); err != nil {
		problem(w, apperr.New(apperr.CodeInvalid, "the body is not valid JSON: %v", err))
		return
	}
	stored, err := s.Runs.AddTerminal(r.Context(), agentOf(r).ID, r.PathValue("attempt"), req.Records)
	if err != nil {
		s.fail(w, r, "store terminal records", err)
		return
	}
	reply(w, http.StatusOK, TerminalResponse{Stored: stored})
}

// upload reads what an upload request says about its file.
func upload(r *http.Request) (runs.Upload, error) {
	u := runs.Upload{
		Category: r.PathValue("category"), Name: r.PathValue("name"), Kind: r.Header.Get(HeaderKind),
		MediaType: r.Header.Get("Content-Type"), Description: r.Header.Get(HeaderDescription),
		SHA256: r.Header.Get(HeaderSHA256), Size: r.ContentLength,
	}
	var err error
	if v := r.Header.Get(HeaderSize); v != "" {
		if u.Size, err = strconv.ParseInt(v, 10, 64); err != nil || u.Size < 0 {
			return u, apperr.New(apperr.CodeInvalid, "%s must be the file's size in bytes", HeaderSize)
		}
	}
	if v := r.Header.Get(HeaderOffset); v != "" {
		if u.Offset, err = strconv.ParseInt(v, 10, 64); err != nil || u.Offset < 0 {
			return u, apperr.New(apperr.CodeInvalid, "%s must be a byte offset", HeaderOffset)
		}
	}
	if u.Size > MaxFile {
		return u, apperr.New(apperr.CodeInvalid, "the file is larger than %d bytes", MaxFile)
	}
	return u, nil
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength < 0 {
		problem(w, apperr.New(apperr.CodeInvalid, "send the size of the body as Content-Length"))
		return
	}
	u, err := upload(r)
	if err == nil && r.ContentLength != u.Size-u.Offset {
		err = apperr.New(apperr.CodeInvalid, "the body has %d bytes; from offset %d of a %d-byte file it needs %d", r.ContentLength, u.Offset, u.Size, u.Size-u.Offset)
	}
	if err != nil {
		problem(w, err)
		return
	}
	art, err := s.Runs.Keep(r.Context(), agentOf(r).ID, r.PathValue("attempt"), u, http.MaxBytesReader(w, r.Body, MaxFile))
	var off *runs.ErrOffset
	if errors.As(err, &off) {
		w.Header().Set(HeaderOffset, strconv.FormatInt(off.Have, 10))
		reply(w, http.StatusConflict, Problem{Code: "offset", Message: off.Error()})
		return
	}
	if err != nil {
		s.fail(w, r, "store a file", err)
		return
	}
	reply(w, http.StatusCreated, art)
}

// received answers how much of a file the server holds, in HeaderOffset.
func (s *Server) received(w http.ResponseWriter, r *http.Request) {
	u, err := upload(r)
	if err != nil {
		problem(w, err)
		return
	}
	have, err := s.Runs.Received(r.Context(), agentOf(r).ID, r.PathValue("attempt"), u)
	if err != nil {
		s.fail(w, r, "read a file's upload", err)
		return
	}
	w.Header().Set(HeaderOffset, strconv.FormatInt(have, 10))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request) {
	var req FinishRequest
	if !decode(w, r, &req) {
		return
	}
	run, err := s.Runs.Finish(r.Context(), agentOf(r).ID, r.PathValue("attempt"), req.Outcome, req.StateProblems)
	if err != nil {
		s.fail(w, r, "finish", err)
		return
	}
	reply(w, http.StatusOK, run)
}

// HeaderStateVersion names the version a state download is.
const HeaderStateVersion = "X-Foreman-State-Version"

// state serves the version of a kind of kept state the attempt starts from.
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	v, f, err := s.Runs.OpenBase(r.Context(), agentOf(r).ID, r.PathValue("attempt"), r.PathValue("kind"))
	if err != nil {
		s.fail(w, r, "open kept state", err)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/zstd")
	w.Header().Set(HeaderSHA256, v.SHA256)
	w.Header().Set(HeaderStateVersion, strconv.FormatInt(v.Version, 10))
	http.ServeContent(w, r, "", v.CreatedAt, f)
}

func (s *Server) llm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxModel)
	s.Broker.Serve(w, r, agentOf(r).ID, r.PathValue("attempt"), "/"+r.PathValue("path"))
}

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxMCP)
	s.MCP.Serve(w, r, agentOf(r).ID, r.PathValue("attempt"), r.PathValue("server"))
}

// Retry says how long to wait after a failed call.
func Retry(attempt int) time.Duration {
	d := time.Duration(1<<min(attempt, 5)) * time.Second
	return min(d, 30*time.Second)
}
