// Package bridge carries HTTP over connections that are not sockets, such as
// the standard streams of a command in a container.
package bridge

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

func h2c() *http.Protocols {
	p := &http.Protocols{}
	p.SetUnencryptedHTTP2(true)
	return p
}

// Transport sends every request over the connections dial returns, many at a
// time over one.
func Transport(dial func(ctx context.Context) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		Protocols:   h2c(),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		HTTP2:       &http.HTTP2Config{SendPingTimeout: 15 * time.Second, PingTimeout: 15 * time.Second},
	}
}

// Server answers the requests Transport sends.
func Server(h http.Handler) *http.Server {
	p := h2c()
	p.SetHTTP1(true)
	return &http.Server{Handler: h, Protocols: p, ReadHeaderTimeout: 30 * time.Second}
}

// ServeConn serves one connection until it closes or ctx ends.
func ServeConn(ctx context.Context, conn net.Conn, h http.Handler) error {
	srv := Server(h)
	l := &oneConn{conn: make(chan net.Conn, 1), closed: make(chan struct{}), addr: conn.LocalAddr()}
	l.conn <- &notifying{Conn: conn, done: l.close}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close(); _ = conn.Close() })
	defer stop()
	if err := srv.Serve(l); !errors.Is(err, net.ErrClosed) && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

// oneConn is a listener that yields one connection and ends with it.
type oneConn struct {
	conn   chan net.Conn
	closed chan struct{}
	once   sync.Once
	addr   net.Addr
}

func (l *oneConn) close() { l.once.Do(func() { close(l.closed) }) }

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *oneConn) Close() error   { l.close(); return nil }
func (l *oneConn) Addr() net.Addr { return l.addr }

type notifying struct {
	net.Conn
	done func()
}

func (c *notifying) Close() error { defer c.done(); return c.Conn.Close() }

// Stream makes a connection of a reader and a writer. Deadlines are ignored:
// the HTTP/2 pings of Transport notice a dead peer. Closing calls stop.
func Stream(r io.Reader, w io.Writer, stop func() error) net.Conn {
	return &stream{Reader: r, Writer: w, stop: sync.OnceValue(stop)}
}

type stream struct {
	io.Reader
	io.Writer
	stop func() error
}

type streamAddr struct{}

func (streamAddr) Network() string { return "stream" }
func (streamAddr) String() string  { return "stream" }

func (s *stream) Close() error                     { return s.stop() }
func (s *stream) LocalAddr() net.Addr              { return streamAddr{} }
func (s *stream) RemoteAddr() net.Addr             { return streamAddr{} }
func (s *stream) SetDeadline(time.Time) error      { return nil }
func (s *stream) SetReadDeadline(time.Time) error  { return nil }
func (s *stream) SetWriteDeadline(time.Time) error { return nil }

// Join copies both ways until either side ends.
func Join(a, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	for _, p := range [][2]io.ReadWriteCloser{{a, b}, {b, a}} {
		go func() { _, _ = io.Copy(p[0], p[1]); done <- struct{}{} }()
	}
	<-done
	_, _ = a.Close(), b.Close()
}

// Latest hands out the newest connection it was given, waiting for one when
// there is none. Connections are used once.
type Latest struct {
	mu   sync.Mutex
	conn net.Conn
	wake chan struct{}
}

// Put replaces the waiting connection.
func (l *Latest) Put(c net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn != nil {
		_ = l.conn.Close()
	}
	l.conn = c
	if l.wake != nil {
		close(l.wake)
		l.wake = nil
	}
}

// Get takes the connection.
func (l *Latest) Get(ctx context.Context) (net.Conn, error) {
	for {
		l.mu.Lock()
		if c := l.conn; c != nil {
			l.conn = nil
			l.mu.Unlock()
			return c, nil
		}
		if l.wake == nil {
			l.wake = make(chan struct{})
		}
		wake := l.wake
		l.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
