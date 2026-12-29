package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// fakeDocker is the part of the Docker API one attempt needs. Its one
// container's control socket leads to a runner that has finished already.
type fakeDocker struct {
	// asked, when set, makes the uplink's attach one Docker never answers:
	// the channel is closed once it is asked for, and the handler waits for
	// the client to give up or for release.
	asked, release chan struct{}

	mu      sync.Mutex
	removed bool
	conns   []net.Conn
	late    int // execs asked for after the container was removed
}

var apiVersion = regexp.MustCompile(`^/v[0-9.]+`)

func (d *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch p := apiVersion.ReplaceAllString(r.URL.Path, ""); {
	case p == "/_ping":
		w.Header().Set("Api-Version", "1.51")
	case p == "/info":
		_, _ = io.WriteString(w, `{"OSType":"linux"}`)
	case p == "/containers/json":
		_, _ = io.WriteString(w, `[]`)
	case strings.HasPrefix(p, "/images/"):
		_, _ = io.WriteString(w, `{"Id":"sha256:image"}`)
	case p == "/containers/create":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"box"}`)
	case p == "/containers/box/start":
		w.WriteHeader(http.StatusNoContent)
	case p == "/containers/box/exec":
		var req struct{ Cmd []string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.removed {
			d.late++
			http.Error(w, `{"message":"No such container: box"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
		id := "uplink"
		if len(req.Cmd) > 0 && req.Cmd[len(req.Cmd)-1] == runner.ControlSocket {
			id = "control"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"Id": id})
	case strings.HasPrefix(p, "/exec/"):
		d.attach(w, r, p == "/exec/control/start")
	case p == "/containers/box" && r.Method == http.MethodDelete:
		d.mu.Lock()
		defer d.mu.Unlock()
		d.removed = true
		for _, c := range d.conns {
			_ = c.Close()
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, `{"message":"not faked"}`, http.StatusNotImplemented)
	}
}

func (d *fakeDocker) attach(w http.ResponseWriter, r *http.Request, control bool) {
	_, _ = io.Copy(io.Discard, r.Body)
	if !control && d.asked != nil {
		close(d.asked)
		select {
		case <-r.Context().Done():
		case <-d.release:
		}
		http.Error(w, `{"message":"given up"}`, http.StatusInternalServerError)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	d.mu.Lock()
	d.conns = append(d.conns, conn)
	d.mu.Unlock()
	// An uplink stays open and silent until the container goes.
	if control {
		h := finishedRunner()
		if d.asked != nil {
			h = after(d.asked, h) // the run must not end before the uplink is stuck
		}
		go func() { _ = bridge.ServeConn(context.Background(), &framed{conn, rw.Reader}, h) }()
	}
}

// framed writes as the standard output of an exec arrives from Docker.
type framed struct {
	net.Conn
	r *bufio.Reader
}

func (f *framed) Read(p []byte) (int, error) { return f.r.Read(p) }

func (f *framed) Write(p []byte) (int, error) {
	h := make([]byte, 8, 8+len(p))
	h[0] = 1
	binary.BigEndian.PutUint32(h[4:], uint32(len(p))) //nolint:gosec // a test's few bytes
	if _, err := f.Conn.Write(append(h, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func finishedRunner() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/events":
		case "/v1/terminal":
			_, _ = io.WriteString(w, `{}`)
		default:
			_ = json.NewEncoder(w).Encode(runner.Status{Outcome: &spec.Outcome{State: spec.StateSucceeded}})
		}
	})
}

// after answers once c is closed.
func after(c <-chan struct{}, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-c:
			h.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
}

// workerGoroutines returns the stacks of goroutines a worker has left.
func workerGoroutines() string {
	buf := make([]byte, 1<<20)
	var left []string
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "internal/agent.(*worker)") {
			left = append(left, g)
		}
	}
	return strings.Join(left, "\n\n")
}

// Everything a worker started ends with its run, before the container goes.
func TestEndedRunLeavesNothingRunning(t *testing.T) {
	for name, tc := range map[string]struct{ superseded, mute bool }{
		"finished":                   {},
		"superseded once running":    {superseded: true},
		"uplink attach not answered": {mute: true},
	} {
		t.Run(name, func(t *testing.T) {
			docker := &fakeDocker{}
			if tc.mute {
				docker.asked, docker.release = make(chan struct{}), make(chan struct{})
			}
			engine := httptest.NewServer(docker)
			t.Cleanup(engine.Close)
			t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
			t.Setenv("DOCKER_TLS_VERIFY", "")
			t.Setenv("DOCKER_CERT_PATH", "")
			t.Setenv("DOCKER_API_VERSION", "")

			var syncs sync.Once
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/sync"):
					first := false
					syncs.Do(func() { first = true })
					if !first {
						// No later answer may be what stops the worker.
						_, _ = io.Copy(io.Discard, r.Body)
						<-r.Context().Done()
						return
					}
					as := runs.Assignment{AttemptID: "attempt", RunID: "run"}
					as.Run.Container = spec.Container{Image: "image", CPUMillis: 1000, MemoryMB: 64, PIDs: 64, TmpMB: 64}
					_ = json.NewEncoder(w).Encode(agentapi.SyncResponse{Attempts: []runs.Assignment{as}})
				case strings.HasSuffix(r.URL.Path, "/progress"):
					var req agentapi.ProgressRequest
					_ = json.NewDecoder(r.Body).Decode(&req)
					if tc.superseded && req.State == runs.StateRunning {
						w.WriteHeader(http.StatusConflict)
						_, _ = io.WriteString(w, `{"code":"superseded"}`)
					}
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			t.Cleanup(server.Close)

			log := slog.New(slog.DiscardHandler)
			d, host, err := sandbox.Open(t.Context(), "test", log)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = d.Close() })
			a := &Agent{Server: &agentapi.Client{Base: server.URL, HTTP: server.Client()}, Docker: d, Host: host, Log: log}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx) }()
			t.Cleanup(func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			if tc.mute {
				// First of the cleanups: a failed test must not wait for the attach.
				t.Cleanup(func() { close(docker.release) })
			}

			deadline := time.Now().Add(5 * time.Second)
			for {
				docker.mu.Lock()
				removed, late := docker.removed, docker.late
				docker.mu.Unlock()
				left := workerGoroutines()
				if removed && left == "" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("container removed: %v; execs after that: %d; still running:\n%s", removed, late, left)
				}
				time.Sleep(10 * time.Millisecond)
			}
			docker.mu.Lock()
			defer docker.mu.Unlock()
			if docker.late != 0 {
				t.Errorf("%d execs in the removed container", docker.late)
			}
		})
	}
}
