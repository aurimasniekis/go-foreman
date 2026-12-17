// Package egress carries connections of a container without a network to
// permitted hosts. The container side opens tunnels over the runner's uplink;
// the agent side, outside the container, decides where they may go.
package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/netpolicy"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
)

// Path is where the agent side is served.
const Path = "/egress"

const targetHeader = "Foreman-Target"

// Policy lists the reachable hosts.
type Policy struct {
	// Hosts are host names, "*." prefixed for subdomains, optionally with a
	// port. Without one, 80 and 443 are allowed.
	Hosts []string
	// Net adds exceptions for addresses that are not public.
	Net netpolicy.Policy
}

//nolint:gochecknoglobals // compiled once
var hostPattern = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*(:[1-9][0-9]{0,4})?$`)

// CheckHost says whether an entry for Policy.Hosts is well formed.
func CheckHost(entry string) error {
	if len(entry) > 260 || !hostPattern.MatchString(entry) {
		return fmt.Errorf("%q is not a host name, such as example.com, *.example.com or example.com:8443", entry)
	}
	return nil
}

func split(entry string) (host, port string, err error) {
	if !strings.Contains(entry, ":") {
		return strings.ToLower(entry), "", nil
	}
	host, port, err = net.SplitHostPort(entry)
	return strings.ToLower(host), port, err
}

// Allows reports whether target, a host:port, may be reached.
func (p Policy) Allows(target string) bool {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, entry := range p.Hosts {
		h, allowed, err := split(entry)
		if err != nil || (allowed != port && (allowed != "" || port != "443" && port != "80")) {
			continue
		}
		if sub, ok := strings.CutPrefix(h, "*"); ok && strings.HasSuffix(host, sub) || h == host {
			return true
		}
	}
	return false
}

// Handler is the agent side.
func (p Policy) Handler(log *slog.Logger) http.Handler {
	dialer := &net.Dialer{Timeout: 15 * time.Second, Control: p.Net.DialControl()}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get(targetHeader)
		if !p.Allows(target) {
			log.Info("egress refused", "target", target)
			http.Error(w, "Foreman: this task may not reach "+target, http.StatusForbidden)
			return
		}
		conn, err := dialer.DialContext(r.Context(), "tcp", target)
		if err != nil {
			log.Info("egress failed", "target", target, "error", err)
			http.Error(w, "Foreman: cannot connect to "+target, http.StatusBadGateway)
			return
		}
		rc := http.NewResponseController(w)
		w.WriteHeader(http.StatusOK)
		_ = rc.Flush()
		bridge.Join(conn, struct {
			io.Reader
			io.Writer
			io.Closer
		}{r.Body, flusher{w, rc}, r.Body})
	})
}

type flusher struct {
	io.Writer
	rc *http.ResponseController
}

func (f flusher) Write(b []byte) (int, error) {
	n, err := f.Writer.Write(b)
	return n, errors.Join(err, f.rc.Flush())
}

// hijacked is the proxy's client connection, read through the buffer the
// hijack left, and half-closable like the connection underneath.
type hijacked struct {
	r io.Reader
	net.Conn
}

func (h hijacked) Read(p []byte) (int, error) { return h.r.Read(p) }

func (h hijacked) CloseWrite() error {
	if hc, ok := h.Conn.(interface{ CloseWrite() error }); ok {
		return hc.CloseWrite()
	}
	return errors.ErrUnsupported
}

// refusal is an answer other than a tunnel.
type refusal struct {
	status int
	text   string
}

func (r *refusal) Error() string { return r.text }

// Proxy is the container side: an HTTP proxy that opens its connections
// through uplink.
func Proxy(uplink http.RoundTripper) http.Handler {
	dial := func(ctx context.Context, target string) (net.Conn, error) {
		pr, pw := io.Pipe()
		// The tunnel outlives the request that opened it.
		ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent"+Path, pr)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set(targetHeader, target)
		res, err := uplink.RoundTrip(req)
		if err != nil {
			cancel()
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			text, _ := io.ReadAll(io.LimitReader(res.Body, 1000))
			_ = res.Body.Close()
			cancel()
			return nil, &refusal{res.StatusCode, strings.TrimSpace(string(text))}
		}
		return bridge.Stream(res.Body, pw, func() error {
			defer cancel()
			return errors.Join(pw.Close(), res.Body.Close())
		}), nil
	}
	failed := func(w http.ResponseWriter, err error) {
		var no *refusal
		if errors.As(err, &no) {
			http.Error(w, no.text, no.status)
			return
		}
		http.Error(w, "Foreman: the connection could not be opened", http.StatusBadGateway)
	}
	plain := &httputil.ReverseProxy{
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) }},
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL = &url.URL{Scheme: "http", Host: p.In.URL.Host, Path: p.In.URL.Path, RawPath: p.In.URL.RawPath, RawQuery: p.In.URL.RawQuery}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { failed(w, err) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			plain.ServeHTTP(w, r)
			return
		}
		remote, err := dial(r.Context(), r.Host)
		if err != nil {
			failed(w, err)
			return
		}
		local, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			_ = remote.Close()
			failed(w, err)
			return
		}
		if _, err := io.WriteString(local, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			_, _ = remote.Close(), local.Close()
			return
		}
		bridge.Join(remote, hijacked{buf.Reader, local})
	})
}
