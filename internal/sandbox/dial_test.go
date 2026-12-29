package sandbox_test

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/sandbox"
)

// echoEngine is the part of the Docker API Dial needs. Its exec sends back on
// standard output what it gets.
func echoEngine(w http.ResponseWriter, r *http.Request) {
	switch p := regexp.MustCompile(`^/v[0-9.]+`).ReplaceAllString(r.URL.Path, ""); p {
	case "/_ping":
		w.Header().Set("Api-Version", "1.51")
	case "/info":
		_, _ = io.WriteString(w, `{"OSType":"linux"}`)
	case "/containers/box/exec":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"echo"}`)
	case "/exec/echo/start":
		_, _ = io.Copy(io.Discard, r.Body)
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		echo(conn, rw.Reader)
	default:
		http.Error(w, `{"message":"not faked"}`, http.StatusNotImplemented)
	}
}

func echo(w io.Writer, r *bufio.Reader) {
	buf := make([]byte, 1024)
	for {
		n, err := r.Read(buf)
		if err != nil {
			return
		}
		h := []byte{1, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(h[4:], uint32(n)) //nolint:gosec // at most len(buf)
		if _, err := w.Write(append(h, buf[:n]...)); err != nil {
			return
		}
	}
}

// The context of Dial bounds the dialling, not the connection.
func TestConnectionOutlivesDialContext(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(echoEngine))
	t.Cleanup(engine.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+engine.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_API_VERSION", "")
	d, _, err := sandbox.Open(t.Context(), "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	conn, err := d.Dial(ctx, "box", "socket")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cancel()

	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []string{"ping", "pong"} {
		if _, err := io.WriteString(conn, msg); err != nil {
			t.Fatalf("write after the cancel: %v", err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != msg {
			t.Fatalf("read after the cancel: %q, %v", got, err)
		}
	}
}
