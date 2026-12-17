package claude

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/claude/hooks"
	"github.com/aurimasniekis/go-x/claude/interactive"
	"github.com/aurimasniekis/go-x/claude/settings"
	"github.com/aurimasniekis/go-x/claude/transcript"
	"github.com/aurimasniekis/go-x/herdr/core"
	"github.com/aurimasniekis/go-x/mcpbridge"
	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runtime"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Names of what a run leaves in its state directory.
const (
	TranscriptFile = "transcript.jsonl"
	RecordingDir   = runtime.TerminalDir
)

// ChildCommand is the runner's subcommand that Claude Code calls for hooks,
// the status line and the result tools.
const ChildCommand = "child"

// Runtime is the interactive Claude Code in a herdr-core terminal.
type Runtime struct {
	// Zero values use the defaults below.
	StartTimeout, StallTimeout, PollEvery time.Duration
	Log                                   *slog.Logger
	// Binary is the Claude Code the agent lent the run; empty: the image's
	// claude on PATH.
	Binary string
}

// tokenVariable holds the run's token for the MCP gateway.
const tokenVariable = "FOREMAN_RUN_TOKEN" //nolint:gosec // a name, not a token

const (
	defaultStartTimeout = 90 * time.Second
	defaultStallTimeout = 20 * time.Minute
	defaultPoll         = 150 * time.Millisecond
	maxReminders        = 3
	exitGrace           = 5 * time.Second
	cols, rows          = 140, 45
)

// Name implements runtime.Runtime.
func (*Runtime) Name() string { return spec.RuntimeClaudeCode }

// forbidden tools would wait for a person.
//
//nolint:gochecknoglobals // read-only table
var forbidden = []string{"AskUserQuestion", "EnterPlanMode", "ExitPlanMode"}

// Validate implements runtime.Runtime.
func (*Runtime) Validate(run spec.Run) error {
	var errs []error
	for _, t := range run.Tools.Builtin {
		rule, err := settings.ParsePermissionRule(t)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("tool %q: %w", t, err))
		case slices.Contains(forbidden, rule.Tool()):
			errs = append(errs, fmt.Errorf("the tool %s needs a person and cannot be allowed", rule.Tool()))
		case strings.HasPrefix(rule.Tool(), "mcp__"):
			errs = append(errs, fmt.Errorf("%s: MCP tools are allowed per server", rule.Tool()))
		}
	}
	return errors.Join(errs...)
}

// Child runs the side of a hook, status line or MCP relay that Claude Code
// starts.
func Child(ctx context.Context, args []string) error {
	env, err := hooks.EnvFromOS()
	if err != nil {
		return err
	}
	switch {
	case len(args) == 1 && args[0] == "hook":
		return hooks.RunHook(ctx, env, os.Stdin, os.Stdout)
	case len(args) == 1 && args[0] == "statusline":
		return hooks.RunStatusLine(ctx, env, os.Stdin, os.Stdout, "")
	case len(args) == 2 && args[0] == "mcp":
		return hooks.RelayMCP(ctx, env, args[1], os.Stdin, os.Stdout)
	}
	return fmt.Errorf("unknown child command %q", args)
}

// session is one execution.
type session struct {
	runtime.Env
	rt   *Runtime
	norm Normalizer

	claude *interactive.Session
	states chan interactive.Event
	// path is the transcript; file and scan follow it.
	path string
	file *os.File
	scan *transcript.Scanner

	mu      sync.Mutex
	version string
	context float64
	failure string // of the last API call, from the StopFailure hook

	lastAPIError event.Failure
	submitting   string // the last call of a result tool
	lastSign     time.Time
	began        bool
	idle         bool // it takes input
}

// Execute implements runtime.Runtime.
func (rt *Runtime) Execute(ctx context.Context, env runtime.Env) spec.Outcome {
	if rt.Log == nil {
		rt.Log = slog.New(slog.DiscardHandler)
	}
	s := &session{Env: env, rt: rt, states: make(chan interactive.Event, 64), lastSign: time.Now()}
	// Everything the session starts ends with run, after the session stopped.
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	out := spec.Outcome{State: spec.StateFailed, Code: spec.CodeInternal}
	stop, err := s.start(run, &wg)
	if err != nil {
		out.Message, out.Retryable = spec.StartFailed+err.Error(), true
	} else {
		out = s.follow(ctx)
	}
	if s.claude != nil {
		s.end(run)
	}
	s.read()
	s.submissions()
	s.keepTranscript()
	if stop != nil {
		stop()
	}
	out.Turns = s.norm.Turns()
	return out
}

func (s *session) log(level, format string, args ...any) {
	s.Emit(event.Draft{Type: event.TypeLog, Source: event.SourceRunner, Payload: event.Log{Level: level, Message: fmt.Sprintf(format, args...)}})
}

func (s *session) start(ctx context.Context, wg *sync.WaitGroup) (stop func(), err error) {
	home := core.Home{Dir: filepath.Join(s.Private, "hc"), Session: "foreman"}
	if err := os.MkdirAll(home.Dir, 0o700); err != nil {
		return nil, err
	}
	size := &core.Size{Cols: cols, Rows: rows}
	if err := home.Write(ctx, nil, core.Config{Notes: new(false), Headless: size}); err != nil {
		return nil, fmt.Errorf("configure the terminal: %w", err)
	}
	cli, err := home.CLI(nil)
	if err != nil {
		return nil, err
	}
	if _, err := cli.StartServer(ctx); err != nil {
		return nil, fmt.Errorf("start the terminal: %w", err)
	}
	stop = func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), exitGrace)
		defer cancel()
		_, _ = cli.StopServer(ctx)
	}
	terminals, err := home.Dial(ctx)
	if err != nil {
		return stop, fmt.Errorf("connect to the terminal: %w", err)
	}
	reg, err := s.serveHooks(ctx, wg)
	if err != nil {
		return stop, err
	}
	bundle, config, err := s.render(ctx, reg)
	if err != nil {
		return stop, fmt.Errorf("configure Claude Code: %w", err)
	}
	opts := []interactive.Option{interactive.WithSecretsDir(s.Private), interactive.WithLogger(s.rt.Log)}
	if b := s.rt.Binary; b != "" {
		opts = append(opts, interactive.WithBinary(b))
	} else if _, err := exec.LookPath("claude"); err != nil {
		return stop, errors.New("the image has no Claude Code: build it from foreman-claude with Claude Code, " +
			"or let the agents provide Claude Code (Settings → Container Policies)")
	}
	client := interactive.New(terminals, opts...)
	s.claude, err = client.Start(ctx, interactive.Spec{
		Name: "run", Cwd: s.Work, Launch: bundle.Launch, Prompt: s.Run.Prompt, NoParent: true, Size: size,
	})
	if err != nil {
		return stop, err
	}
	s.path = s.claude.Transcript(config)

	rec, err := recording.Open(filepath.Join(s.State, RecordingDir), recording.WithSegmentLimits(runtime.TerminalSegmentBytes, 0))
	if err != nil {
		return stop, fmt.Errorf("record the terminal: %w", err)
	}
	// The live view reads what reached the disk: flush often.
	wg.Go(func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = rec.Flush()
			}
		}
	})
	wg.Go(func() {
		defer func() { _ = rec.Close() }()
		if err := s.claude.Record(ctx, rec); err != nil && ctx.Err() == nil {
			s.rt.Log.Warn("terminal recording ended", "error", err)
		}
	})
	wg.Go(func() {
		for ev, err := range s.claude.Events(ctx) {
			if err != nil {
				break
			}
			select {
			case s.states <- ev:
			case <-ctx.Done():
				return
			}
		}
	})
	return stop, nil
}

func (s *session) serveHooks(ctx context.Context, wg *sync.WaitGroup) (hooks.Registration, error) {
	srv := &hooks.Server{Logger: s.rt.Log}
	// Nobody is there to ask. Claude Code refuses by itself; this is for what
	// would still ask.
	srv.OnHook(hooks.HookPermissionRequest, func(_ context.Context, _ string, in hooks.HookInput) (hooks.HookOutput, error) {
		s.log("warn", "refused %s: not permitted for this task", in.ToolName)
		return hooks.DenyPermission("Foreman: not permitted for this task. Nobody can approve it."), nil
	})
	srv.OnHook(hooks.HookStopFailure, func(_ context.Context, _ string, in hooks.HookInput) (hooks.HookOutput, error) {
		if f, ok := hooks.SanitizeStopFailure(in.Raw); ok {
			s.mu.Lock()
			s.failure = f.Error
			s.mu.Unlock()
		}
		return hooks.HookOutput{}, nil
	})
	srv.OnStatusLine(func(_ context.Context, _ string, st hooks.StatusSnapshot) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.version, s.context = st.Version, st.ContextUsedPercent
		return "foreman " + s.Run.Name()
	})
	srv.OnMCP(ResultServer, mcpbridge.New(s.Tools))
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", filepath.Join(s.Private, "hooks.sock"))
	if err != nil {
		return hooks.Registration{}, err
	}
	srv.Network, srv.Address = "unix", l.Addr().String()
	wg.Go(func() { _ = srv.Serve(ctx, l) })
	return srv.Register("run")
}

func (s *session) render(ctx context.Context, reg hooks.Registration) (*settings.Bundle, string, error) {
	env, err := reg.Env()
	if err != nil {
		return nil, "", err
	}
	callbacks, servers, err := reg.Settings(s.Self, ChildCommand)
	if err != nil {
		return nil, "", err
	}
	p := settings.Unattended([]string{s.Work}, settings.DenyTerminalPrompts())
	perm := p.Session.Permissions
	for _, t := range s.Run.Tools.Builtin {
		perm.Allow = append(perm.Allow, settings.PermissionRule(t))
	}
	perm.Allow = append(perm.Allow, settings.PermissionRule("mcp__"+ResultServer))
	for _, t := range forbidden {
		perm.Deny = append(perm.Deny, settings.PermissionRule(t))
	}
	perm.AdditionalDirectories = append(perm.AdditionalDirectories, s.Output, "/foreman")
	// Kept directories are the runtime's own to read and write, whatever
	// tools the task allows otherwise.
	keep := s.Run.Persistence
	for _, dir := range []struct {
		on   bool
		path string
	}{{keep.Memory, s.Memory}, {keep.Storage, s.Storage}} {
		if !dir.on || dir.path == "" {
			continue
		}
		perm.AdditionalDirectories = append(perm.AdditionalDirectories, dir.path)
		for _, tool := range []string{"Read", "Write", "Edit"} {
			perm.Allow = append(perm.Allow, settings.NewPermissionRule(tool, "/"+dir.path+"/**"))
		}
	}
	// Claude Code's auto memory lives in the kept /memory, or nowhere: a
	// memory in the disposable container would only mislead the run.
	p.Session.AutoMemoryEnabled = new(keep.Memory && s.Memory != "")
	if keep.Memory && s.Memory != "" {
		p.Session.AutoMemoryDirectory = s.Memory
	}
	perm.DefaultMode = settings.ModeDontAsk
	perm.DisableBypassPermissionsMode = "disable"
	p.Session.Hooks, p.Session.StatusLine = callbacks.Hooks, callbacks.StatusLine
	p.Session.Model = s.Run.Runtime.Model
	// The server checks every call again; these rules only spare the model
	// calls that would be refused.
	results := servers.Servers[ResultServer]
	results.AlwaysLoad = true
	servers.Servers[ResultServer] = results
	for _, g := range s.Run.Tools.MCP {
		servers.Servers[g.Server] = settings.MCPServer{
			Type: settings.TransportHTTP, URL: s.Gateway + "/mcp/" + g.Server,
			Headers:    map[string]string{"Authorization": "Bearer ${" + tokenVariable + "}"},
			AlwaysLoad: true,
		}
		for _, t := range g.Tools {
			perm.Allow = append(perm.Allow, settings.PermissionRule("mcp__"+g.Server+"__"+t))
		}
	}
	p.MCP, p.StrictMCP = servers, true
	p.SystemPrompt = s.Run.Harness
	p.SecretEnv = settings.Secrets(env)
	p.SecretEnv[tokenVariable] = s.Secrets.Token
	if p.Env == nil {
		p.Env = map[string]string{}
	}
	p.Env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	if e := s.Run.Runtime.Effort; e != "" {
		p.Env["CLAUDE_CODE_EFFORT_LEVEL"] = e
	}
	if t := s.Secrets.OAuthToken; t != "" {
		p.Auth = settings.Auth{OAuthToken: t}
		maps.Copy(p.Env, map[string]string{"HTTPS_PROXY": s.Gateway, "HTTP_PROXY": s.Gateway, "NO_PROXY": "127.0.0.1,localhost"})
	} else {
		p.Auth = settings.Auth{BaseURL: s.Gateway + "/llm", AuthToken: s.Secrets.Token, GatewayOnly: true}
	}
	config := filepath.Join(s.Private, "claude")
	if err := os.MkdirAll(config, 0o700); err != nil {
		return nil, "", err
	}
	b, err := p.Render(settings.Layout{ConfigDir: config, WorkDir: s.Work})
	if err != nil {
		return nil, "", err
	}
	return b, config, errors.Join(settings.Apply(ctx, nil, config, b.Config), settings.Apply(ctx, nil, s.Work, b.Project))
}

// follow watches the session until the outcome is known.
func (s *session) follow(ctx context.Context) spec.Outcome {
	poll := time.NewTicker(orDefaultDuration(s.rt.PollEvery, defaultPoll))
	defer poll.Stop()
	startBy := time.Now().Add(orDefaultDuration(s.rt.StartTimeout, defaultStartTimeout))
	stall := orDefaultDuration(s.rt.StallTimeout, defaultStallTimeout)
	var turn uint64
	reminders := 0
	for {
		select {
		case <-ctx.Done():
			var stop *runtime.Stop
			if errors.As(context.Cause(ctx), &stop) {
				return stop.Outcome
			}
			return failed(spec.CodeInternal, "the runner was stopped", true)
		case <-poll.C:
			s.read()
			if out, over := s.overBudget(); over {
				return out
			}
			switch now := time.Now(); {
			case !s.began && now.After(startBy):
				return failed(spec.CodeStartTimeout, "Claude Code did not start working. Its screen shows:\n"+s.screen(ctx), true)
			case s.began && now.Sub(s.lastSign) > stall:
				return failed(spec.CodeStalled, fmt.Sprintf("Claude Code showed no activity for %s. Its screen shows:\n%s", stall, s.screen(ctx)), true)
			}
		case ev := <-s.states:
			s.lastSign = time.Now()
			switch ev.Kind {
			case interactive.EventFinished:
				s.read()
				return failed(spec.CodeRuntimeExited, "Claude Code ended unexpectedly.", true)
			case interactive.EventState, interactive.EventTurn:
			default:
				continue
			}
			s.idle = ev.State.Phase == interactive.PhaseIdle || ev.State.Phase == interactive.PhaseDone
			switch st := ev.State; st.Phase {
			case interactive.PhaseWorking, interactive.PhaseBackground:
				s.begin()
			case interactive.PhaseBlocked:
				return failed(spec.CodeInteractionRequired, fmt.Sprintf("Claude Code waited for a person (%s). Its screen shows:\n%s", st.Kind, s.screen(ctx)), false)
			case interactive.PhaseIdle, interactive.PhaseDone, interactive.PhaseError:
				if st.Turn <= turn {
					continue
				}
				turn = st.Turn
				s.begin()
				s.settle()
				if out, done := s.turnEnded(); done {
					return out
				}
				if reminders++; reminders > maxReminders {
					return failed(spec.CodeResultMissing, "Claude Code stopped without "+strings.Join(s.Results.Missing(), ", ")+".", false)
				}
				if err := s.remind(ctx); err != nil && ctx.Err() == nil {
					return failed(spec.CodeInternal, "the reminder could not be sent: "+err.Error(), true)
				}
			}
		}
	}
}

func failed(code, message string, retryable bool) spec.Outcome {
	return spec.Outcome{State: spec.StateFailed, Code: code, Message: message, Retryable: retryable}
}

// begin notes the first sign of work.
func (s *session) begin() {
	if s.began {
		return
	}
	s.began = true
	s.mu.Lock()
	version := s.version
	s.mu.Unlock()
	s.Emit(event.Draft{Type: event.TypeSession, Source: event.SourceRuntime, Payload: event.Session{
		Runtime: spec.RuntimeClaudeCode, Version: version, Model: s.Run.Runtime.Model,
	}})
}

// turnEnded decides whether the end of a turn is the end of the run.
func (s *session) turnEnded() (spec.Outcome, bool) {
	s.mu.Lock()
	failure := s.failure
	s.failure = ""
	s.mu.Unlock()
	if reason := s.Results.Failure(); reason != "" {
		return failed(spec.CodeTaskFailed, reason, false), true
	}
	if failure != "" {
		code, retryable := classify(failure, s.lastAPIError.Status)
		return failed(code, orDefault(s.lastAPIError.Message, "Claude Code reported "+failure), retryable), true
	}
	if len(s.Results.Missing()) == 0 {
		return spec.Outcome{State: spec.StateSucceeded}, true
	}
	return spec.Outcome{}, false
}

// classify says what a failed API request means for the run. kind is Claude
// Code's word for it, status the HTTP status, if known.
func classify(kind string, status int) (code string, retryable bool) {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden || kind == "authentication_failed" || kind == "billing_error":
		return spec.CodeCredentialRejected, true // with another credential
	case status == http.StatusTooManyRequests || kind == "rate_limit":
		return spec.CodeProviderLimited, true
	case status >= http.StatusBadRequest && status < http.StatusInternalServerError || kind == "invalid_request":
		return spec.CodeProviderError, false
	}
	return spec.CodeProviderError, true
}

func (s *session) remind(ctx context.Context) error {
	missing := strings.Join(s.Results.Missing(), ", ")
	s.log("info", "the turn ended without %s; reminding the runtime", missing)
	_, err := s.claude.Send(ctx, "Foreman: the run is not complete. Still missing: "+missing+
		". Finish the work and submit it with the foreman tools, or call report_failure with the reason if it cannot be done. Nobody will answer questions.", interactive.GateIdle)
	return err
}

func (s *session) overBudget() (spec.Outcome, bool) {
	used, l := s.norm.Tokens(), s.Run.Limits
	for _, c := range []struct {
		what        string
		used, limit int64
	}{
		{"input tokens", used.Input + used.CacheWrite, l.InputTokens},
		{"output tokens", used.Output, l.OutputTokens},
		{"tokens", used.Counted(), l.TotalTokens},
		{"turns", int64(s.norm.Turns()), int64(l.MaxTurns)},
	} {
		// The last allowed turn may still finish; the one after it may not.
		if c.limit > 0 && (c.used > c.limit || c.what != "turns" && c.used == c.limit) {
			return spec.Outcome{State: spec.StateBudgetExceeded, Code: strings.ReplaceAll(c.what, " ", "_"),
				Message: fmt.Sprintf("The run used %d %s; its limit is %d.", c.used, c.what, c.limit)}, true
		}
	}
	return spec.Outcome{}, false
}

// read translates what was added to the transcript.
func (s *session) read() {
	if s.scan == nil {
		f, err := os.Open(s.path)
		if err != nil {
			return
		}
		s.file, s.scan = f, transcript.NewScanner(f, 0)
	}
	s.mu.Lock()
	s.norm.SetContext(s.context)
	s.mu.Unlock()
	for r, err := range s.scan.All() {
		if err != nil {
			return
		}
		for _, d := range s.norm.Feed(r) {
			s.lastSign = time.Now()
			s.begin()
			s.Emit(d)
			switch p := d.Payload.(type) {
			case event.Failure:
				s.lastAPIError = p
			case event.ToolCall:
				if p.Kind == event.ToolResults {
					s.submitting = d.Correlation
				}
			case event.ToolResult:
				if d.Correlation == s.submitting {
					s.submissions()
				}
			}
		}
	}
}

func (s *session) submissions() {
	for _, d := range s.Results.Events() {
		s.Emit(d)
	}
}

// settle reads until the transcript stops growing: the terminal reports the
// end of a turn before the last records are written.
func (s *session) settle() {
	for quiet := 0; quiet < 3; {
		time.Sleep(50 * time.Millisecond)
		before := int64(0)
		if s.scan != nil {
			before = s.scan.Offset()
		}
		s.read()
		if quiet++; s.scan != nil && s.scan.Offset() != before {
			quiet = 0
		}
	}
}

func (s *session) screen(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	scr, err := s.claude.Screen(ctx, 0)
	if err != nil {
		return "(not readable: " + err.Error() + ")"
	}
	text := strings.TrimSpace(scr.Text)
	if len(text) > 4000 {
		text = text[len(text)-4000:]
	}
	return text
}

// end closes the session. A session that takes input is asked to exit, which
// makes Claude Code write its final usage; any other is interrupted and killed.
func (s *session) end(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 4*exitGrace)
	defer cancel()
	if s.idle {
		if _, err := s.claude.Send(ctx, "/exit", interactive.GateIdle); err == nil {
			wait, cancel := context.WithTimeout(ctx, exitGrace)
			_, err = s.claude.Wait(wait, interactive.PhaseFinished)
			cancel()
			if err == nil {
				return
			}
		}
	}
	if _, err := s.claude.Stop(ctx, time.Second); err != nil && !errors.Is(err, interactive.ErrFinished) {
		s.rt.Log.Warn("Claude Code could not be stopped", "error", err)
	}
}

// keepTranscript copies the transcript to what is kept with the run.
func (s *session) keepTranscript() {
	if s.file == nil {
		return
	}
	defer func() { _ = s.file.Close() }()
	dst, err := os.OpenFile(filepath.Join(s.State, TranscriptFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err == nil {
		_, err = s.file.Seek(0, 0)
		if err == nil {
			_, err = dst.ReadFrom(s.file)
		}
		err = errors.Join(err, dst.Close())
	}
	if err != nil {
		s.log("warn", "the transcript could not be kept: %v", err)
	}
}

func orDefaultDuration(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}
