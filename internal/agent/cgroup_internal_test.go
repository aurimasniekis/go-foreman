package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// A fake Docker engine behind DOCKER_HOST: it records what the agent asks
// it to create and refuses the create, so the run ends before any container
// runs. No Docker is needed.
type fakeEngine struct {
	mu      sync.Mutex
	creates []map[string]any
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/info"):
		_, _ = io.WriteString(w, `{"OSType":"linux","OperatingSystem":"fake","Architecture":"amd64","NCPU":1,"MemTotal":1073741824,"Driver":"overlay2","ServerVersion":"fake"}`)
	case strings.Contains(r.URL.Path, "/images/") && strings.HasSuffix(r.URL.Path, "/json"):
		_, _ = io.WriteString(w, `{"Id":"sha256:0000000000000000000000000000000000000000000000000000000000000000","Architecture":"amd64"}`)
	case strings.HasSuffix(r.URL.Path, "/containers/create"):
		var body struct {
			HostConfig struct{ CgroupParent string }
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.creates = append(f.creates, map[string]any{"CgroupParent": body.HostConfig.CgroupParent})
		f.mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message":"refused by the fake engine"}`)
	default:
		_, _ = io.WriteString(w, "{}")
	}
}

// The cgroup parent the agent is configured with reaches the container the
// agent asks the engine to create.
func TestCgroupParentReachesContainer(t *testing.T) {
	eng := &fakeEngine{}
	engine := httptest.NewServer(eng)
	defer engine.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(engine.URL, "http://"))
	t.Setenv("DOCKER_CERT_PATH", "")

	log := slog.New(slog.DiscardHandler)
	docker, _, err := sandbox.Open(context.Background(), "agent-test", log)
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()

	const parent = "foremanruns.slice"
	a := &Agent{
		Server:       &agentapi.Client{Base: server.URL, Token: "test", HTTP: server.Client()},
		Docker:       docker,
		Log:          log,
		CgroupParent: parent,
	}
	w := &worker{agent: a, log: log, as: runs.Assignment{
		AttemptID: "att_cgroup", RunID: "run_cgroup",
		Run: spec.Run{TaskSlug: "cgroup", Number: 1, Container: spec.Container{
			Image: "example.test/run:1", CPUMillis: 1000, MemoryMB: 512, DiskMB: 1024, TmpMB: 64, PIDs: 256,
			Network: spec.Network{Policy: spec.NetworkGateway},
		}},
	}}

	out, err := w.execute(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(eng.creates) != 1 {
		t.Fatalf("container creates = %d, want 1 (outcome %+v)", len(eng.creates), out)
	}
	if got := eng.creates[0]["CgroupParent"]; got != parent {
		t.Errorf("container cgroup parent %q, want %q", got, parent)
	}
	if !strings.Contains(out.Message, "cgroup parent \""+parent+"\"") {
		t.Errorf("outcome %q does not name the cgroup parent", out.Message)
	}
}
