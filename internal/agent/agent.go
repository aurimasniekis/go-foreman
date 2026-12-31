// Package agent is foreman-agent's work: it polls the server for the attempts
// it should run, keeps one container per attempt, relays the runner's events
// and files, and forwards model requests to the server's broker. The server
// decides; the agent reconciles its containers with that decision.
package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/egress"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

// Agent runs attempts.
type Agent struct {
	Server  *agentapi.Client
	Docker  *sandbox.Docker
	Host    sandbox.Host
	Version string
	Log     *slog.Logger
	// TmpDir holds logs while they are measured for upload.
	TmpDir string
	// CgroupParent is the cgroup every run container is created under; empty:
	// the engine's default.
	CgroupParent string
	// Net adds exceptions to the egress policy, for tests.
	Net netpolicy.Policy
	// ClaudeCode keeps the Claude Code the agent lends runs. Without it, and
	// without a ClaudeCodeProblem, runs use the image's.
	ClaudeCode *claudecode.Keeper
	// ClaudeCodeProblem is why the agent has no ClaudeCode: runs that
	// should get it from the agent fail with it.
	ClaudeCodeProblem error

	claudeTarget atomic.Value // string: the server's setting

	mu      sync.Mutex
	workers map[string]*worker
	orphans map[string]string // attempt → container found at start
}

// Run polls until ctx ends. Containers it finds from an earlier start are
// kept when the server still wants their attempts.
func (a *Agent) Run(ctx context.Context) error {
	a.workers, a.orphans = map[string]*worker{}, map[string]string{}
	found, err := a.Docker.List(ctx)
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	for _, c := range found {
		a.orphans[c.AttemptID] = c.ID
	}
	host, _ := json.Marshal(a.Host)
	if a.ClaudeCode != nil {
		go a.ClaudeCode.Run(ctx)
	}
	fails := 0
	for ctx.Err() == nil {
		res, err := a.Server.Sync(ctx, agentapi.SyncRequest{Version: a.Version, Host: host, Attempts: a.reports(), Wait: true})
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if agentapi.Permanent(err) && !agentapi.Superseded(err) {
				return fmt.Errorf("the server refuses this agent: %w", err)
			}
			fails++
			a.Log.Warn("sync failed", "error", err, "retry_in", agentapi.Retry(fails))
			sleep(ctx, agentapi.Retry(fails))
			continue
		}
		fails = 0
		if res.ClaudeCode != "" {
			a.claudeTarget.Store(res.ClaudeCode)
			if a.ClaudeCode != nil {
				a.ClaudeCode.Want(res.ClaudeCode)
			}
		}
		a.reconcile(ctx, res.Attempts)
	}
	// The containers stay: the next start finds them, and the server still
	// wants their attempts while their leases last.
	a.mu.Lock()
	for _, w := range a.workers {
		w.keep.Store(true)
		w.cancel()
	}
	a.mu.Unlock()
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (a *Agent) reports() []runs.Report {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []runs.Report{}
	for id, w := range a.workers {
		if !w.ended.Load() {
			out = append(out, runs.Report{AttemptID: id, LastEvent: w.lastEvent.Load()})
		}
	}
	for id := range a.orphans {
		out = append(out, runs.Report{AttemptID: id})
	}
	return out
}

// reconcile starts what the server wants, stops what it asked to stop, and
// drops what it no longer wants.
func (a *Agent) reconcile(ctx context.Context, want []runs.Assignment) {
	a.mu.Lock()
	defer a.mu.Unlock()
	wanted := map[string]bool{}
	for _, as := range want {
		wanted[as.AttemptID] = true
		if w, ok := a.workers[as.AttemptID]; ok {
			if as.Stop != nil {
				w.requestStop(*as.Stop)
			}
			continue
		}
		container := a.orphans[as.AttemptID]
		delete(a.orphans, as.AttemptID)
		wctx, cancel := context.WithCancel(ctx)
		w := &worker{agent: a, agentCtx: ctx, as: as, cancel: cancel, container: container, stop: make(chan spec.Outcome, 1),
			log: a.Log.With("run", as.Run.Name(), "attempt", as.AttemptID)}
		w.lastEvent.Store(as.LastEvent)
		if as.Stop != nil {
			w.requestStop(*as.Stop)
		}
		a.workers[as.AttemptID] = w
		go func() {
			defer cancel()
			w.run(wctx)
			a.mu.Lock()
			delete(a.workers, as.AttemptID)
			a.mu.Unlock()
		}()
	}
	for id, w := range a.workers {
		if !wanted[id] && !w.ended.Swap(true) {
			w.log.Info("the server no longer wants this attempt")
			w.cancel()
		}
	}
	for id, container := range a.orphans {
		if !wanted[id] {
			a.Log.Info("removing a container the server does not want", "attempt", id)
			if err := a.Docker.Remove(context.WithoutCancel(ctx), container); err != nil {
				a.Log.Warn("remove container", "attempt", id, "error", err)
			}
			delete(a.orphans, id)
		}
	}
}

type worker struct {
	agent     *Agent
	agentCtx  context.Context // the agent's own: ended when the agent stops
	as        runs.Assignment
	cancel    context.CancelFunc
	container string
	stop      chan spec.Outcome
	stopOnce  sync.Once
	lastEvent atomic.Int64
	// ended is set once the attempt is over for the server; the worker may
	// still be cleaning up.
	ended atomic.Bool
	// keep is set when the agent itself stops: the container is left for the
	// agent's next start.
	keep atomic.Bool
	log  *slog.Logger
	// shipMu serializes shipping the terminal; shipped is the last record
	// the server stored.
	shipMu  sync.Mutex
	shipped uint64
	// stateProblems say why kept state was not sent, by kind.
	stateProblems map[string]string
	// began is set when the runtime reported its session: Claude Code started.
	began atomic.Bool
	// lentVersion is the agent's Claude Code the container got.
	lentVersion string
}

func (w *worker) requestStop(o spec.Outcome) {
	w.stopOnce.Do(func() { w.stop <- o })
}

// call repeats a call to the server until it works, the attempt is gone, or
// the server refuses for good.
func (w *worker) call(ctx context.Context, what string, f func() error) error {
	for i := 0; ; i++ {
		err := f()
		if err == nil || agentapi.Superseded(err) || agentapi.Permanent(err) || ctx.Err() != nil {
			if err != nil && !agentapi.Superseded(err) && ctx.Err() == nil {
				w.log.Error(what, "error", err)
			}
			return err
		}
		w.log.Warn(what+" failed; trying again", "error", err)
		sleep(ctx, agentapi.Retry(i))
	}
}

func (w *worker) progress(ctx context.Context, state, message string, env any) error {
	req := agentapi.ProgressRequest{State: state, Message: message}
	if env != nil {
		req.Environment, _ = json.Marshal(env)
	}
	return w.call(ctx, "report progress", func() error { return w.agent.Server.Progress(ctx, w.as.AttemptID, req) })
}

// run carries one attempt from the image to its outcome, then removes the
// container.
func (w *worker) run(ctx context.Context) {
	a := w.agent
	defer func() {
		if w.container == "" {
			return
		}
		// The worker's context ends with the agent's, so the agent's own stop
		// may reach here before it marks the worker kept.
		if w.keep.Load() || w.agentCtx.Err() != nil {
			w.log.Info("the agent is stopping; the container stays for its next start", "container", w.container)
			return
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := a.Docker.Remove(rctx, w.container); err != nil {
			w.log.Warn("remove container", "error", err)
		}
	}()
	out, err := w.execute(ctx)
	if err != nil {
		if agentapi.Superseded(err) || ctx.Err() != nil {
			return
		}
		out = spec.Outcome{State: spec.StateFailed, Code: spec.CodeInternal, Message: "The agent failed: " + err.Error(), Retryable: true}
	}
	w.judgeClaudeCode(out)
	_ = w.call(ctx, "finish", func() error {
		_, err := a.Server.End(ctx, w.as.AttemptID, agentapi.FinishRequest{Outcome: out, StateProblems: w.stateProblems})
		return err
	})
	w.ended.Store(true)
}

// execute prepares the container, starts the runner, relays it until it
// ends, and uploads what it produced.
func (w *worker) execute(ctx context.Context) (spec.Outcome, error) {
	a, run := w.agent, w.as.Run
	if w.container == "" {
		if err := w.progress(ctx, runs.StatePreparing, "Preparing the image "+run.Container.Image+".", nil); err != nil {
			return spec.Outcome{}, err
		}
		pull := run.Container.Pull
		if pull == "" {
			pull = "missing"
		}
		img, err := a.Docker.Pull(ctx, run.Container.Image, pull, nil, func(msg string) { w.log.Info(msg) })
		if err != nil {
			return spec.Outcome{State: spec.StateFailed, Code: "image_unavailable", Message: err.Error(), Retryable: true}, nil
		}
		lent, release, failed := w.lend(ctx)
		if failed != nil {
			return *failed, nil
		}
		defer release()
		id, err := a.Docker.Start(ctx, sandbox.Request{RunID: w.as.RunID, AttemptID: w.as.AttemptID, Name: run.Name(), Image: img, Spec: run.Container, ClaudeCode: lent, CgroupParent: a.CgroupParent})
		if err != nil {
			return spec.Outcome{State: spec.StateFailed, Code: "container_failed", Message: err.Error(), Retryable: true}, nil
		}
		w.container = id
		env := map[string]any{"image": img, "container": id, "host": a.Host, "agent_version": a.Version}
		if lent != nil {
			env["claude_code"] = lent
			w.lentVersion = lent.Version
		}
		if err := w.progress(ctx, runs.StateStarting, "Starting the container.", env); err != nil {
			return spec.Outcome{}, err
		}
	}
	// Everything started from here ends with this function, before the caller
	// removes the container: nothing may go on calling into it.
	ctx, cancel := context.WithCancel(ctx)
	c := runner.NewClient(func(ctx context.Context) (net.Conn, error) {
		return a.Docker.Dial(ctx, w.container, runner.ControlSocket)
	})
	defer c.Close()
	var background sync.WaitGroup
	defer func() {
		cancel()
		background.Wait()
	}()
	background.Go(func() { w.uplink(ctx) })
	if failed, err := w.restoreState(ctx, c); err != nil {
		return w.died(ctx, err), nil
	} else if failed != nil {
		return *failed, nil
	}
	if err := w.start(ctx, c); err != nil {
		return w.died(ctx, err), nil
	}
	if err := w.progress(ctx, runs.StateRunning, "", nil); err != nil {
		return spec.Outcome{}, err
	}

	rctx, stopRelay := context.WithCancel(ctx)
	defer stopRelay()
	background.Go(func() { w.watch(rctx, c) })
	background.Go(func() { w.shipTerminal(rctx, c) })
	if err := w.relay(rctx, c); err != nil {
		if agentapi.Superseded(err) || ctx.Err() != nil {
			return spec.Outcome{}, errors.Join(err, ctx.Err())
		}
		return w.died(ctx, err), nil
	}
	stopRelay()
	// The end of the screen, before the attempt finishes.
	if err := w.sendTerminal(ctx, c); err != nil {
		w.log.Warn("ship the end of the terminal", "error", err)
	}
	status, err := c.Status(ctx)
	if err != nil || status.Outcome == nil {
		return w.died(ctx, errors.Join(err, errors.New("the runner ended without an outcome"))), nil
	}
	out := *status.Outcome
	if err := w.progress(ctx, runs.StateFinalizing, "Collecting the result.", nil); err != nil {
		return spec.Outcome{}, err
	}
	// Each upload resumes from what the server holds when a call is cut off.
	for _, f := range out.Files {
		err := w.call(ctx, "upload "+f.Name, func() error {
			return a.Server.Resume(ctx, w.as.AttemptID, runs.CategoryResult, f, func(off int64) (io.ReadCloser, error) { return c.File(ctx, f.Name, off) })
		})
		if err != nil {
			return spec.Outcome{}, err
		}
	}
	for _, name := range status.Logs {
		if err := w.uploadLog(ctx, c, name); err != nil {
			w.log.Warn("upload a log", "name", name, "error", err)
		}
	}
	if w.as.KeepWorkspace {
		if err := w.uploadWorkspace(ctx, c); err != nil {
			w.log.Warn("keep the workspace", "error", err)
			_ = w.progress(ctx, runs.StateFinalizing, "The workspace could not be kept: "+err.Error(), nil)
		}
	}
	if p := run.Persistence; p.Saves(out.State) {
		for _, kind := range p.Kinds() {
			if err := w.uploadState(ctx, c, kind); err != nil {
				if agentapi.Superseded(err) || ctx.Err() != nil {
					return spec.Outcome{}, errors.Join(err, ctx.Err())
				}
				w.log.Warn("keep the "+kind, "error", err)
				if w.stateProblems == nil {
					w.stateProblems = map[string]string{}
				}
				w.stateProblems[kind] = err.Error()
			}
		}
	}
	return out, nil
}

// judgeClaudeCode tells the keeper whether the lent Claude Code started, so
// that a release that does not is passed over.
func (w *worker) judgeClaudeCode(out spec.Outcome) {
	k := w.agent.ClaudeCode
	if k == nil || w.lentVersion == "" {
		return
	}
	switch {
	case w.began.Load():
		k.Started(w.lentVersion, true)
	case out.Code == spec.CodeStartTimeout || out.Code == spec.CodeRuntimeExited || strings.HasPrefix(out.Message, spec.StartFailed):
		k.Started(w.lentVersion, false)
	}
}

// lend finds the agent's Claude Code for a new container: nil when the run
// uses the image's. failed is set when the run cannot get it.
func (w *worker) lend(ctx context.Context) (lent *claudecode.Lent, release func(), failed *spec.Outcome) {
	a := w.agent
	target, _ := a.claudeTarget.Load().(string)
	if target == "" || target == claudecode.Image || (a.ClaudeCode == nil && a.ClaudeCodeProblem == nil) {
		return nil, func() {}, nil
	}
	unavailable := func(err error) *spec.Outcome {
		return &spec.Outcome{State: spec.StateFailed, Code: "claude_code_unavailable", Message: err.Error(), Retryable: true}
	}
	if a.ClaudeCode == nil {
		return nil, nil, unavailable(fmt.Errorf("this agent cannot provide Claude Code: %w", a.ClaudeCodeProblem))
	}
	if err := w.progress(ctx, runs.StatePreparing, "Preparing Claude Code ("+target+").", nil); err != nil {
		return nil, nil, unavailable(err)
	}
	l, release, err := a.ClaudeCode.Lend(ctx, target)
	if err != nil {
		return nil, nil, unavailable(err)
	}
	w.log.Info("Claude Code for the run", "version", l.Version, "requested", target, "note", l.Note)
	if l.Note != "" {
		_ = w.progress(ctx, runs.StatePreparing, l.Note, nil)
	}
	return &l, release, nil
}

// restoreState gives the runner, before the start, the memory and storage
// the attempt starts from. A runner that has started already (the agent was
// restarted) has them. An outcome means the run cannot start.
func (w *worker) restoreState(ctx context.Context, c *runner.Client) (*spec.Outcome, error) {
	p := w.as.Run.Persistence
	if !p.Enabled() {
		return nil, nil
	}
	var st runner.Status
	var err error
	for deadline := time.Now().Add(2 * time.Minute); ; {
		if st, err = c.Status(ctx); err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		sleep(ctx, 200*time.Millisecond)
	}
	if err != nil || st.Phase != runner.PhaseWaiting {
		return nil, err
	}
	for _, kind := range p.Kinds() {
		if w.as.State[kind] == 0 {
			continue
		}
		bytes, entries := p.Limit(kind)
		for try := 0; ; try++ {
			err = w.restoreKind(ctx, c, kind, tarball.Limits{Bytes: bytes, Entries: entries})
			var refused *runner.Error
			var missing *agentapi.Error
			switch {
			case err == nil:
			case errors.As(err, &refused) && refused.Status == http.StatusUnprocessableEntity:
				return &spec.Outcome{State: spec.StateFailed, Code: spec.CodeImageIncompatible, Message: refused.Message}, nil
			case errors.As(err, &missing) && missing.Status == http.StatusNotFound:
				// Cleared since the assignment: the run starts without it, and
				// what it leaves is not kept, as a newer state exists.
				w.log.Warn("the "+kind+" the attempt starts from is gone", "error", err)
			case agentapi.Superseded(err) || agentapi.Permanent(err) || ctx.Err() != nil || try == 4:
				return nil, err
			default:
				w.log.Warn("restore the "+kind+" failed; trying again", "error", err)
				sleep(ctx, agentapi.Retry(try))
				continue
			}
			break
		}
	}
	return nil, nil
}

func (w *worker) restoreKind(ctx context.Context, c *runner.Client, kind string, lim tarball.Limits) error {
	body, err := w.agent.Server.State(ctx, w.as.AttemptID, kind)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	return c.Restore(ctx, kind, lim, body)
}

// uploadState has the runner archive a kept directory and sends the archive.
func (w *worker) uploadState(ctx context.Context, c *runner.Client, kind string) error {
	f, err := c.ArchiveState(ctx, kind)
	var refused *runner.Error
	if errors.As(err, &refused) {
		return errors.New(refused.Message)
	}
	if err != nil {
		return err
	}
	return w.call(ctx, "upload the "+kind, func() error {
		return w.agent.Server.Resume(ctx, w.as.AttemptID, kind, f, func(off int64) (io.ReadCloser, error) { return c.StateFile(ctx, kind, off) })
	})
}

// uploadWorkspace has the runner archive /workspace and sends the archive.
func (w *worker) uploadWorkspace(ctx context.Context, c *runner.Client) error {
	if err := w.progress(ctx, runs.StateFinalizing, "Archiving the workspace.", nil); err != nil {
		return err
	}
	f, err := c.Archive(ctx)
	if err != nil {
		return err
	}
	return w.call(ctx, "upload the workspace", func() error {
		return w.agent.Server.Resume(ctx, w.as.AttemptID, runs.CategoryWorkspace, f, func(off int64) (io.ReadCloser, error) { return c.ArchiveFile(ctx, off) })
	})
}

// start hands the run to the runner, which may still be starting.
func (w *worker) start(ctx context.Context, c *runner.Client) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		_, err := c.Start(ctx, runner.StartRequest{Run: w.as.Run, Secrets: w.as.Secrets})
		if err == nil {
			return nil
		}
		var refused *runner.Error
		if errors.As(err, &refused) || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		sleep(ctx, 200*time.Millisecond)
	}
}

// died explains an attempt whose runner could not be reached.
func (w *worker) died(ctx context.Context, cause error) spec.Outcome {
	// The runner's connection often drops a moment before Docker reports why:
	// a container being removed or stopping still shows as running.
	st, err := w.agent.Docker.Inspect(context.WithoutCancel(ctx), w.container)
	for deadline := time.Now().Add(10 * time.Second); err == nil && st.Exists && st.Running && time.Now().Before(deadline) && ctx.Err() == nil; {
		sleep(ctx, 250*time.Millisecond)
		st, err = w.agent.Docker.Inspect(context.WithoutCancel(ctx), w.container)
	}
	switch {
	case err == nil && st.OOMKilled:
		return spec.Outcome{State: spec.StateFailed, Code: "out_of_memory", Message: "The container ran out of memory."}
	case err == nil && !st.Exists:
		return spec.Outcome{State: spec.StateFailed, Code: "container_lost", Message: "The container disappeared.", Retryable: true}
	case err == nil && !st.Running:
		logs, _ := w.agent.Docker.Logs(context.WithoutCancel(ctx), w.container)
		return spec.Outcome{State: spec.StateFailed, Code: spec.CodeRuntimeExited, Message: fmt.Sprintf("The container exited with code %d. %s", st.ExitCode, tail(logs, 600)), Retryable: true}
	}
	return spec.Outcome{State: spec.StateFailed, Code: spec.CodeInternal, Message: "The agent lost the runner: " + cause.Error(), Retryable: true}
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// watch passes stops from the server to the runner, and stops a run that
// outlives its time limit in case the runner's own clock failed.
func (w *worker) watch(ctx context.Context, c *runner.Client) {
	var late <-chan time.Time
	if t := w.as.Run.Limits.Timeout(); t > 0 {
		timer := time.NewTimer(t + 90*time.Second)
		defer timer.Stop()
		late = timer.C
	}
	var out spec.Outcome
	select {
	case <-ctx.Done():
		return
	case out = <-w.stop:
	case <-late:
		out = spec.Outcome{State: spec.StateTimedOut, Code: "timeout", Message: "The run took longer than its time limit."}
	}
	w.log.Info("stopping the run", "state", out.State, "reason", out.Code)
	for i := 0; ctx.Err() == nil; i++ {
		if err := c.Stop(ctx, out); err == nil {
			return
		}
		sleep(ctx, agentapi.Retry(i))
	}
}

// relay sends the runner's events to the server in batches, until the
// attempt has finished.
func (w *worker) relay(ctx context.Context, c *runner.Client) error {
	var mu sync.Mutex
	var batch []event.Event
	flush := func() error {
		mu.Lock()
		send := batch
		batch = nil
		mu.Unlock()
		if len(send) == 0 {
			return nil
		}
		return w.call(ctx, "send events", func() error {
			last, err := w.agent.Server.Events(ctx, w.as.AttemptID, send)
			if err == nil {
				w.lastEvent.Store(last)
			}
			return err
		})
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	// The reader of the events ends with relay, also when sending them fails.
	ctx, cancel := context.WithCancel(ctx)
	var reader sync.WaitGroup
	defer func() {
		cancel()
		reader.Wait()
	}()
	errc := make(chan error, 1)
	reader.Go(func() {
		errc <- c.Events(ctx, w.lastEvent.Load(), func(line []byte) error {
			es, err := runner.Decode(line)
			if err != nil {
				return err
			}
			for _, e := range es {
				if e.Type == event.TypeSession {
					w.began.Store(true)
				}
			}
			mu.Lock()
			batch = append(batch, es...)
			n := len(batch)
			mu.Unlock()
			if n >= 200 {
				return flush()
			}
			return nil
		})
	})
	for {
		select {
		case err := <-errc:
			return errors.Join(err, flush())
		case <-tick.C:
			if err := flush(); err != nil {
				return err
			}
		}
	}
}

// uploadLog spools a log to measure it, then sends it.
func (w *worker) uploadLog(ctx context.Context, c *runner.Client, name string) error {
	body, err := c.Log(ctx, name, 0)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	f, err := os.CreateTemp(w.agent.TmpDir, "log-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), body)
	if err != nil {
		return err
	}
	file := spec.File{Name: name, Kind: "log", Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), MediaType: logType(name)}
	return w.call(ctx, "upload "+name, func() error {
		return w.agent.Server.Resume(ctx, w.as.AttemptID, runs.CategoryLog, file, func(off int64) (io.ReadCloser, error) {
			return io.NopCloser(io.NewSectionReader(f, off, n-off)), nil
		})
	})
}

func logType(name string) string {
	switch {
	case strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".ndjson"):
		return "application/x-ndjson"
	case strings.HasSuffix(name, ".json"):
		return "application/json"
	case strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".txt"):
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// shipTerminal sends the terminal's new records to the server twice a
// second, for the live view, until ctx ends.
func (w *worker) shipTerminal(ctx context.Context, c *runner.Client) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		if err := w.sendTerminal(ctx, c); err != nil && ctx.Err() == nil {
			w.log.Debug("ship the terminal", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sendTerminal sends what the server does not have yet.
func (w *worker) sendTerminal(ctx context.Context, c *runner.Client) error {
	w.shipMu.Lock()
	defer w.shipMu.Unlock()
	for range 64 {
		batch, err := c.Terminal(ctx, w.shipped)
		if err != nil || len(batch.Records) == 0 {
			return err
		}
		stored, err := w.agent.Server.Terminal(ctx, w.as.AttemptID, batch.Records)
		if err != nil {
			return err
		}
		if stored <= w.shipped {
			return nil // nothing more was stored; try again later
		}
		w.shipped = stored
		if !batch.More {
			return nil
		}
	}
	return nil
}

// slugRE is the form of an MCP server's slug.
var slugRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// relay copies the server's answer to the runtime as it arrives.
func relay(rw http.ResponseWriter, res *http.Response, err error) {
	if err != nil {
		http.Error(rw, "Foreman did not answer", http.StatusBadGateway)
		return
	}
	defer func() { _ = res.Body.Close() }()
	for k, v := range res.Header {
		rw.Header()[k] = v
	}
	rw.WriteHeader(res.StatusCode)
	flush := http.NewResponseController(rw)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := rw.Write(buf[:n]); werr != nil {
				return
			}
			_ = flush.Flush()
		}
		if err != nil {
			return
		}
	}
}

// uplink serves the runner's calls out of the container: model requests,
// which go on to the server's broker, MCP requests for the server's gateway,
// and the egress proxy.
func (w *worker) uplink(ctx context.Context) {
	a := w.agent
	mux := http.NewServeMux()
	mux.Handle("/llm/", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !w.authorized(r) {
			http.Error(rw, "unknown run token", http.StatusUnauthorized)
			return
		}
		// The container chooses the path: only a plain provider path may
		// travel on with the agent's token.
		p := strings.TrimPrefix(r.URL.Path, "/llm")
		if !providerPath(p) {
			http.Error(rw, "not a provider path", http.StatusNotFound)
			return
		}
		res, err := a.Server.LLM(r.Context(), w.as.AttemptID, r, p) //nolint:bodyclose // relay closes it
		relay(rw, res, err)
	}))
	mux.Handle("/mcp/", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !w.authorized(r) {
			http.Error(rw, "unknown run token", http.StatusUnauthorized)
			return
		}
		server := strings.TrimPrefix(r.URL.Path, "/mcp/")
		if !slugRE.MatchString(server) {
			http.Error(rw, "not an MCP server name", http.StatusNotFound)
			return
		}
		res, err := a.Server.MCP(r.Context(), w.as.AttemptID, server, r) //nolint:bodyclose // relay closes it
		relay(rw, res, err)
	}))
	mux.Handle(egress.Path, egress.Policy{Hosts: w.as.Egress, Net: a.Net}.Handler(w.log))
	for ctx.Err() == nil {
		conn, err := a.Docker.Dial(ctx, w.container, runner.UplinkSocket)
		if err != nil {
			sleep(ctx, 200*time.Millisecond)
			continue
		}
		_ = bridge.ServeConn(ctx, conn, mux)
	}
}

// providerPath reports whether a path from the container is a plain
// provider path, with nothing that could lead elsewhere on the server.
func providerPath(p string) bool {
	return strings.HasPrefix(p, "/v1/") && path.Clean(p) == p && !strings.ContainsAny(p, "%\\?#")
}

// authorized checks the run token the runtime sends.
func (w *worker) authorized(r *http.Request) bool {
	got := r.Header.Get("X-Api-Key")
	if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		got = v
	}
	return got != "" && hmacEqual(got, w.as.Secrets.Token)
}

func hmacEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
