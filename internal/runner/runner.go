package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/redact"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/egress"
	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runtime"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Names of the sockets in the private directory. The agent reaches them with
// "foreman-runner connect <name>".
const (
	ControlSocket = "control"
	UplinkSocket  = "uplink"
)

// GatewayAddr is where the runner offers Foreman's gateways and the egress
// proxy to the programs in its container.
const GatewayAddr = "127.0.0.1:8377"

// Home is the home directory of the programs in the container. The image's own
// is read-only.
const Home = "/tmp/home"

// Dirs are the places the image provides.
type Dirs struct {
	Work, Output string
	Task         string // what the runtime may read about its task
	State        string // kept until the agent fetched it
	Private      string // memory-backed
	// Memory and Storage are kept between a task's runs, when it asks.
	Memory, Storage string
}

// DefaultDirs are the paths of the container contract.
func DefaultDirs() Dirs {
	return Dirs{Work: "/workspace", Output: "/output", Task: "/foreman", State: "/var/lib/foreman", Private: "/run/foreman", Memory: "/memory", Storage: "/storage"}
}

// Phases of a runner.
const (
	PhaseWaiting  = "waiting"
	PhaseRunning  = "running"
	PhaseFinished = "finished"
)

// Status answers GET /v1/status.
type Status struct {
	Phase     string        `json:"phase"`
	RunID     string        `json:"run_id,omitempty"`
	LastEvent int64         `json:"last_event"`
	Outcome   *spec.Outcome `json:"outcome,omitempty"`
	// Logs are the names GET /v1/logs/{name} serves once finished.
	Logs []string `json:"logs,omitempty"`
}

// StartRequest is the body of POST /v1/start.
type StartRequest struct {
	Run     spec.Run     `json:"run"`
	Secrets spec.Secrets `json:"secrets"`
}

// Runner runs one attempt and then waits to be read and removed.
type Runner struct {
	Dirs     Dirs
	Runtimes []runtime.Runtime
	Self     string
	Log      *slog.Logger

	uplink  bridge.Latest
	journal *Journal

	mu      sync.Mutex
	status  Status
	results *Results
	archive archiver
	kept    kept
	run     spec.Run
	stop    context.CancelCauseFunc
	stopped *spec.Outcome // asked to stop before the start
}

// Serve listens until ctx ends.
func (r *Runner) Serve(ctx context.Context) error {
	if err := errors.Join(os.MkdirAll(r.Dirs.State, 0o700), os.MkdirAll(Home, 0o700)); err != nil {
		return err
	}
	redactor := redact.New(redact.WithoutDefaults())
	var err error
	if r.journal, err = OpenJournal(filepath.Join(r.Dirs.State, "events.jsonl"), redactor.Text); err != nil {
		return err
	}
	r.status.Phase = PhaseWaiting

	lc := &net.ListenConfig{}
	control, err := lc.Listen(ctx, "unix", filepath.Join(r.Dirs.Private, ControlSocket))
	if err != nil {
		return err
	}
	uplink, err := lc.Listen(ctx, "unix", filepath.Join(r.Dirs.Private, UplinkSocket))
	if err != nil {
		return err
	}
	gateway, err := lc.Listen(ctx, "tcp", GatewayAddr)
	if err != nil {
		return err
	}
	go func() {
		for {
			c, err := uplink.Accept()
			if err != nil {
				return
			}
			r.uplink.Put(c)
		}
	}()
	servers := []*http.Server{bridge.Server(r.control(ctx, redactor)), {Handler: r.forward(), ReadHeaderTimeout: 10 * time.Second}}
	errs := make(chan error, len(servers))
	for i, l := range []net.Listener{control, gateway} {
		go func() { errs <- servers[i].Serve(l) }()
	}
	select {
	case err = <-errs:
	case <-ctx.Done():
	}
	_ = uplink.Close()
	for _, s := range servers {
		_ = s.Close()
	}
	return err
}

// forward sends what the runtime asks of Foreman's gateways to the agent, and
// is the proxy for everything else.
func (r *Runner) forward() http.Handler {
	uplink := bridge.Transport(r.uplink.Get)
	proxy := egress.Proxy(uplink)
	gateways := &httputil.ReverseProxy{
		Transport:     uplink,
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL = &url.URL{Scheme: "http", Host: "agent", Path: p.In.URL.Path, RawPath: p.In.URL.RawPath, RawQuery: p.In.URL.RawQuery}
			p.Out.Host = "agent"
		},
		ErrorHandler: func(w http.ResponseWriter, q *http.Request, err error) {
			if q.Context().Err() == nil {
				r.Log.Warn("gateway request failed", "path", q.URL.Path, "error", err)
			}
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method == http.MethodConnect || q.URL.IsAbs() {
			proxy.ServeHTTP(w, q)
			return
		}
		gateways.ServeHTTP(w, q)
	})
}

func (r *Runner) control(ctx context.Context, redactor *redact.Redactor) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, r.Status()) })
	mux.HandleFunc("POST /v1/start", func(w http.ResponseWriter, q *http.Request) {
		var in StartRequest
		if err := json.NewDecoder(q.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, s := range []string{in.Secrets.Token, in.Secrets.OAuthToken} {
			if s != "" {
				redactor.Add(s)
			}
		}
		if err := r.start(ctx, in); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusAccepted, r.Status())
	})
	mux.HandleFunc("POST /v1/stop", func(w http.ResponseWriter, q *http.Request) {
		var out spec.Outcome
		if err := json.NewDecoder(q.Body).Decode(&out); err != nil || out.State == "" {
			http.Error(w, "an outcome is required", http.StatusBadRequest)
			return
		}
		r.Stop(out)
		writeJSON(w, http.StatusAccepted, r.Status())
	})
	mux.HandleFunc("GET /v1/events", r.events)
	mux.HandleFunc("GET /v1/terminal", r.terminalHandler())
	r.archiveHandlers(mux)
	r.stateHandlers(mux)
	mux.HandleFunc("GET /v1/files/{name...}", func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		results := r.results
		r.mu.Unlock()
		if results == nil {
			http.NotFound(w, q)
			return
		}
		f, err := results.Open(q.PathValue("name"))
		serveFile(w, q, f, err)
	})
	mux.HandleFunc("GET /v1/logs/{name...}", func(w http.ResponseWriter, q *http.Request) {
		if !slices.Contains(r.Status().Logs, q.PathValue("name")) {
			http.NotFound(w, q)
			return
		}
		f, err := os.OpenInRoot(r.Dirs.State, q.PathValue("name"))
		serveFile(w, q, f, err)
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func serveFile(w http.ResponseWriter, q *http.Request, f *os.File, err error) {
	if err != nil {
		http.NotFound(w, q)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, q, "", time.Time{}, f) // supports Range, for resuming
}

// events streams journal lines after ?after=N until the attempt has finished.
func (r *Runner) events(w http.ResponseWriter, q *http.Request) {
	after, err := strconv.ParseInt(q.URL.Query().Get("after"), 10, 64)
	if err != nil {
		http.Error(w, "after must be a number", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	for {
		lines, next, err := r.journal.Next(q.Context(), after)
		if err != nil {
			if !errors.Is(err, io.EOF) && q.Context().Err() == nil {
				r.Log.Error("read journal", "error", err)
			}
			return
		}
		if _, err := w.Write(lines); err != nil {
			return
		}
		_ = rc.Flush()
		after = next
	}
}

// Status says how far the attempt is.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.status
	s.LastEvent = r.journal.Last()
	return s
}

// Stop ends the attempt with an outcome. The first one counts.
func (r *Runner) Stop(out spec.Outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.stop != nil:
		r.stop(&runtime.Stop{Outcome: out})
	case r.stopped == nil:
		r.stopped = &out
	}
}

func (r *Runner) emit(d event.Draft) {
	if err := r.journal.Add(d); err != nil {
		r.Log.Error("event lost", "type", d.Type, "error", err)
	}
}

// start begins the attempt. Starting the same run again changes nothing.
func (r *Runner) start(ctx context.Context, in StartRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status.Phase != PhaseWaiting {
		if r.status.RunID == in.Run.RunID {
			return nil
		}
		return fmt.Errorf("this container already runs %s", r.status.RunID)
	}
	var rt runtime.Runtime
	for _, c := range r.Runtimes {
		if c.Name() == in.Run.Runtime.Name {
			rt = c
		}
	}
	if rt == nil {
		return fmt.Errorf("unknown AI runtime %q", in.Run.Runtime.Name)
	}
	r.status.Phase, r.status.RunID, r.run = PhaseRunning, in.Run.RunID, in.Run
	ctx, r.stop = context.WithCancelCause(ctx)
	if r.stopped != nil {
		r.stop(&runtime.Stop{Outcome: *r.stopped})
	}
	go func() {
		out := r.execute(ctx, rt, in)
		r.mu.Lock()
		defer r.mu.Unlock()
		if out.Files = []spec.File{}; r.results != nil {
			out.Files = r.results.Files()
		}
		r.status.Logs = listLogs(r.Dirs.State)
		r.status.Phase, r.status.Outcome = PhaseFinished, &out
		r.stop(nil)
		r.journal.Close()
		r.Log.Info("finished", "state", out.State, "code", out.Code)
	}()
	return nil
}

// listLogs names what is kept besides events and results.
func listLogs(dir string) []string {
	out := []string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(p, dir+string(filepath.Separator))
		switch {
		case err != nil: // what cannot be read is not offered
		case d.IsDir() && rel == "results":
			return fs.SkipDir
		case d.Type().IsRegular() && rel != "events.jsonl":
			out = append(out, filepath.ToSlash(rel))
		}
		return nil //nolint:nilerr // see above
	})
	return out
}

func (r *Runner) execute(ctx context.Context, rt runtime.Runtime, in StartRequest) (out spec.Outcome) {
	internal := func(err error) spec.Outcome {
		return spec.Outcome{State: spec.StateFailed, Code: spec.CodeInternal, Message: err.Error()}
	}
	defer func() {
		if p := recover(); p != nil {
			out = internal(fmt.Errorf("the runner failed: %v", p))
		}
	}()
	if err := rt.Validate(in.Run); err != nil {
		return internal(err)
	}
	results, err := NewResults(in.Run.Result, filepath.Join(r.Dirs.State, "results"), []string{r.Dirs.Output, r.Dirs.Work})
	if err != nil {
		return internal(err)
	}
	r.mu.Lock()
	r.results = results
	r.mu.Unlock()
	if err := r.writeTask(in.Run); err != nil {
		return internal(fmt.Errorf("write the task files: %w", err))
	}
	for _, kind := range in.Run.Persistence.Kinds() {
		if err := writable(r.Dirs.Kept(kind)); err != nil {
			return spec.Outcome{State: spec.StateFailed, Code: spec.CodeImageIncompatible, Message: err.Error()}
		}
	}
	if t := in.Run.Limits.Timeout(); t > 0 {
		timer := time.AfterFunc(t, func() {
			r.Stop(spec.Outcome{State: spec.StateTimedOut, Message: "The run reached its time limit of " + t.String() + "."})
		})
		defer timer.Stop()
	}
	watch, cancel := context.WithCancel(ctx)
	defer cancel()
	go r.watchDisk(watch, in.Run.Container.DiskMB<<20)
	return rt.Execute(ctx, runtime.Env{
		Run: in.Run, Secrets: in.Secrets, Emit: r.emit, Tools: results.Server(), Results: results,
		Gateway: "http://" + GatewayAddr, Self: r.Self, Work: r.Dirs.Work, Output: r.Dirs.Output, State: r.Dirs.State, Private: r.Dirs.Private,
		Memory: r.Dirs.Memory, Storage: r.Dirs.Storage,
	})
}

// writeTask writes what the runtime may read about its task.
func (r *Runner) writeTask(run spec.Run) error {
	input := run.Input
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	task, err := json.MarshalIndent(map[string]any{
		"run": run.Name(), "run_id": run.RunID, "task_id": run.TaskID, "task": run.TaskSlug, "name": run.TaskName,
		"result": run.Result, "limits": run.Limits, "tools": run.Tools, "network": run.Container.Network,
	}, "", "  ")
	if err != nil {
		return err
	}
	for name, body := range map[string][]byte{"input.json": input, "task.json": task, "harness.md": []byte(run.Harness)} {
		if err := os.WriteFile(filepath.Join(r.Dirs.Task, name), body, 0o400); err != nil {
			return err
		}
	}
	return nil
}

// watchDisk stops the attempt when its files take more space than allowed.
// It complements a quota of the storage driver, which not every host has.
func (r *Runner) watchDisk(ctx context.Context, limit int64) {
	if limit <= 0 {
		return
	}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var used int64
		for _, dir := range []string{r.Dirs.Work, r.Dirs.Output, r.Dirs.Memory, r.Dirs.Storage} {
			_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil //nolint:nilerr // files vanish while the runtime works
				}
				if info, err := d.Info(); err == nil && d.Type().IsRegular() {
					used += info.Size()
				}
				return ctx.Err()
			})
		}
		if used > limit {
			r.Stop(spec.Outcome{State: spec.StateFailed, Code: spec.CodeDiskExceeded,
				Message: fmt.Sprintf("The run's files take %d MB; its limit is %d MB.", used>>20, limit>>20)})
			return
		}
	}
}

// Connect joins the standard streams with a socket of the runner.
func Connect(private, name string, in io.ReadCloser, out io.WriteCloser) error {
	if strings.ContainsRune(name, '/') {
		return fmt.Errorf("unknown socket %q", name)
	}
	c, err := net.Dial("unix", filepath.Join(private, name))
	if err != nil {
		return err
	}
	bridge.Join(c, struct {
		io.Reader
		io.Writer
		io.Closer
	}{in, out, closers{in, out}})
	return nil
}

type closers []io.Closer

func (cs closers) Close() error {
	var errs []error
	for _, c := range cs {
		errs = append(errs, c.Close())
	}
	return errors.Join(errs...)
}
