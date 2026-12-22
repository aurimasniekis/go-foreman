package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// prompt is far below the server's shutdown deadline of 15 s: a shutdown that
// takes longer is waiting for something that does not end by itself.
const prompt = 5 * time.Second

// stopping shuts the server down and reports when it has finished.
func stopping(stop func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- stop() }()
	return done
}

func stopped(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("shutdown: %v", err)
		}
	case <-time.After(prompt):
		t.Errorf("the server was still shutting down after %s", prompt)
		<-done
	}
}

// listen opens an MCP subscriptions/listen stream and waits until the server
// has acknowledged it. The channel gives the rest of the stream once it ends.
func listen(t *testing.T, url, token string) <-chan string {
	t.Helper()
	const version = "2026-07-28"
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "subscriptions/listen", "params": map[string]any{
		"notifications": map[string]any{"toolsListChanged": true},
		"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    version,
			"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		},
	}})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", version)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	var seen []byte
	buf := make([]byte, 4096)
	for !strings.Contains(string(seen), "notifications/subscriptions/acknowledged") {
		n, err := res.Body.Read(buf)
		seen = append(seen, buf[:n]...)
		if err != nil {
			t.Fatalf("%s: %d %s (%v)", url, res.StatusCode, seen, err)
		}
	}
	rest := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(res.Body)
		rest <- string(b)
	}()
	return rest
}

// Shutdown ends what would stay open for as long as the client likes: the web
// interface's event streams, MCP listeners and the agents' long polls.
func TestShutdownEndsListeners(t *testing.T) {
	up, _ := upstream(t)
	s, stop := apptest.Serve(t)
	s.Admin().Want(http.StatusCreated, "POST", "/api/v1/mcp-servers", map[string]any{
		"slug": "docs", "name": "Docs", "url": up.URL, "enabled": true, "allow_private": true,
	}, nil)
	r := newRigOn(t, s, map[string]any{"tools": map[string]any{"mcp": []map[string]any{{"server": "docs", "tools": []string{"search"}}}}})
	run := r.start(t)
	a := r.sync(t)[0]
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := r.agent.Progress(ctx, a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Terminal(ctx, a.AttemptID, []recording.Record{{Seq: 1, T: time.Now().UnixMicro(), Kind: recording.KindOpen, Cols: 100, Rows: 30}}); err != nil {
		t.Fatal(err)
	}

	ended := map[string]<-chan string{
		"the admin MCP listener": listen(t, s.URL+"/mcp", token(t, r.admin, [2]string{"*", "*"})),
		"a run's MCP listener":   listen(t, s.URL+agentapi.Prefix+"/attempts/"+a.AttemptID+"/mcp/docs", r.agent.Token),
	}
	for _, path := range []string{"/api/v1/changes?live=1", "/api/v1/runs/" + run.ID + "/stream", "/api/v1/runs/" + run.ID + "/terminal/stream"} {
		res := r.admin.Do(ctx, "GET", path, nil, nil)
		t.Cleanup(func() { _ = res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		c := make(chan string, 1)
		go func() {
			b, _ := io.ReadAll(res.Body)
			c <- string(b)
		}()
		ended[path] = c
	}
	polled := make(chan error, 1)
	go func() {
		_, err := r.agent.Sync(ctx, agentapi.SyncRequest{Version: "long-poll", Wait: true, Attempts: []runs.Report{{AttemptID: a.AttemptID}}})
		polled <- err
	}()
	// The server records the version a sync reports as soon as it has the
	// request; from then on the long poll is being served.
	for arrived := time.Now().Add(prompt); ; time.Sleep(10 * time.Millisecond) {
		list, err := s.Agents.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(list, func(a agents.Agent) bool { return a.Version == "long-poll" }) {
			break
		}
		if time.Now().After(arrived) {
			t.Fatal("the long poll did not arrive")
		}
	}

	stopped(t, stopping(stop))

	for name, c := range ended {
		select {
		case rest := <-c:
			// A listener is told that its subscription is over.
			if strings.Contains(name, "MCP") && !strings.Contains(rest, `"result"`) {
				t.Errorf("%s ended without its result: %q", name, rest)
			}
		case <-time.After(prompt):
			t.Errorf("%s did not end", name)
		}
	}
	// The agent gets an answer, not a cut connection.
	select {
	case err := <-polled:
		if err != nil {
			t.Errorf("the long poll: %v", err)
		}
	case <-time.After(prompt):
		t.Error("the long poll did not end")
	}
}

// Shutdown does not wait for a connection that has sent no request, such as a
// browser opens ahead of need; net/http alone waits until it is 5 s old.
func TestShutdownClosesSilentConnections(t *testing.T) {
	s, stop := apptest.Serve(t)
	c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	// Connections are accepted in order, so an answer on a later one means
	// that the server has this one.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	res, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()

	begun := time.Now()
	stopped(t, stopping(stop))
	if took := time.Since(begun); took > 4*time.Second {
		t.Errorf("shutdown took %s", took)
	}
}

// A request that is being served when shutdown begins still finishes.
func TestShutdownFinishesRequests(t *testing.T) {
	s, stop := apptest.Serve(t)
	admin := s.Admin()
	body, write := io.Pipe()
	arrived := make(chan struct{})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{Got100Continue: func() { close(arrived) }})
	answered := make(chan int, 1)
	go func() {
		res := admin.Send(ctx, "POST", "/api/v1/tasks", body, http.Header{"Expect": {"100-continue"}, "Content-Type": {"application/json"}})
		_ = res.Body.Close()
		answered <- res.StatusCode
	}()
	// The server asks for the body once the handler reads it.
	select {
	case <-arrived:
	case <-time.After(prompt):
		t.Fatal("the request did not arrive")
	}
	done := stopping(stop)
	// Shutdown has begun once new connections are refused.
	for {
		c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", strings.TrimPrefix(s.URL, "http://"))
		if err != nil {
			break
		}
		_ = c.Close()
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := io.WriteString(write, `{"slug":"late","enabled":true,"spec":{"name":"Late","prompt":"Say hello."}}`); err != nil {
		t.Fatal(err)
	}
	_ = write.Close()
	select {
	case code := <-answered:
		if code != http.StatusCreated {
			t.Errorf("the request answered %d", code)
		}
	case <-time.After(prompt):
		t.Error("the request did not finish")
	}
	stopped(t, done)
}
