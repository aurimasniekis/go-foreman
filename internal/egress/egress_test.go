package egress_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/egress"
)

func TestAllows(t *testing.T) {
	p := egress.Policy{Hosts: []string{"example.com", "*.feeds.test", "db.test:5432"}}
	for target, want := range map[string]bool{
		"example.com:443": true, "EXAMPLE.com.:80": true, "example.com:22": false, "www.example.com:443": false,
		"a.feeds.test:443": true, "feeds.test:443": false, "evilfeeds.test:443": false,
		"db.test:5432": true, "db.test:443": false, "example.com": false, "example.com.evil.test:443": false,
	} {
		if p.Allows(target) != want {
			t.Errorf("%s: got %v", target, !want)
		}
	}
	for entry, ok := range map[string]bool{"a.b": true, "*.a.b:8443": true, "*": false, "": false, "a/b": false, "https://a": false, "*.": false} {
		if (egress.CheckHost(entry) == nil) != ok {
			t.Errorf("CheckHost(%q) = %v", entry, egress.CheckHost(entry))
		}
	}
}

// A client that only knows the proxy reaches listed hosts, over TLS and in
// the clear, and nothing else; private addresses stay out of reach even when
// a listed name points to them.
func TestProxy(t *testing.T) {
	// It reads the whole body before answering: an HTTP/1.1 server may stop
	// reading a request once its answer has started.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write(b)
	})
	secure, open := httptest.NewTLSServer(h), httptest.NewServer(h)
	defer secure.Close()
	defer open.Close()
	host := func(s *httptest.Server) string { return strings.SplitN(s.URL, "//", 2)[1] }

	start := func(p egress.Policy) *http.Client {
		mux := http.NewServeMux()
		mux.Handle(egress.Path, p.Handler(slog.New(slog.DiscardHandler)))
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		agent := bridge.Server(mux)
		go func() { _ = agent.Serve(l) }()
		t.Cleanup(func() { _ = agent.Close() })
		proxy := httptest.NewServer(egress.Proxy(bridge.Transport((&dialer{l.Addr().String()}).dial)))
		t.Cleanup(proxy.Close)
		u, _ := url.Parse(proxy.URL)
		c := secure.Client()
		tr := c.Transport.(*http.Transport).Clone()
		tr.Proxy = http.ProxyURL(u)
		return &http.Client{Transport: tr}
	}
	post := func(c *http.Client, u string) (int, string) {
		res, err := c.Post(u, "text/plain", strings.NewReader(strings.Repeat("data ", 100_000)))
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	c := start(egress.Policy{Hosts: []string{host(secure), host(open)}, Net: netpolicy.Policy{AllowPrivate: true}})
	for _, u := range []string{secure.URL, open.URL} {
		if status, body := post(c, u); status != http.StatusOK || len(body) != 500_000 {
			t.Errorf("%s: %d, %d bytes", u, status, len(body))
		}
	}
	if status, _ := post(c, "http://other.test/"); status != http.StatusForbidden {
		t.Errorf("a host that is not listed: %d", status)
	}
	if _, msg := post(c, "https://other.test/"); !strings.Contains(msg, "Forbidden") {
		t.Errorf("a host that is not listed, over TLS: %s", msg)
	}
	c = start(egress.Policy{Hosts: []string{host(open)}})
	if status, _ := post(c, open.URL); status != http.StatusBadGateway {
		t.Errorf("a listed private address: %d", status)
	}
}

type dialer struct{ addr string }

func (d *dialer) dial(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.addr)
}
