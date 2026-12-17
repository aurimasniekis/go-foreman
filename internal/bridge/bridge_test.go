package bridge_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
)

// Many requests share one stream, streamed answers are not held back, and a
// new stream takes over after the old one broke.
func TestHTTPOverStreams(t *testing.T) {
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first\n")
		_ = http.NewResponseController(w).Flush()
		<-release
		_, _ = io.WriteString(w, "second\n")
	})
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(w, r.Body) })

	var latest bridge.Latest
	connect := func() (server net.Conn) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		closeAll := func() error {
			_, _, _, _ = clientR.Close(), clientW.Close(), serverR.Close(), serverW.Close()
			return nil
		}
		server = bridge.Stream(serverR, serverW, closeAll)
		go func() { _ = bridge.ServeConn(t.Context(), server, mux) }()
		latest.Put(bridge.Stream(clientR, clientW, closeAll))
		return server
	}
	first := connect()
	client := &http.Client{Transport: bridge.Transport(latest.Get)}

	slow, err := client.Get("http://peer/slow")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(slow.Body, buf); err != nil || string(buf) != "first\n" {
		t.Fatalf("streamed start: %q, %v", buf, err)
	}
	echo := func(body string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://peer/echo", strings.NewReader(body))
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		if b, err := io.ReadAll(res.Body); err != nil || string(b) != body {
			return fmt.Errorf("echo gave %d bytes, %w", len(b), err)
		}
		return nil
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := echo(strings.Repeat("x", i*50_000)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(release)
	if rest, err := io.ReadAll(slow.Body); err != nil || string(rest) != "second\n" {
		t.Fatalf("streamed end: %q, %v", rest, err)
	}

	_ = first.Close()
	connect()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err = echo("again"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no recovery after a broken stream: %v", err)
		}
	}
}
