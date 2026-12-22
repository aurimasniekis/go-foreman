// Package drain ends what the server would otherwise wait for, until its
// deadline, when it shuts down.
package drain

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/httpserver"
)

// Context returns ctx, canceled also when the server begins to shut down. It is
// for what has no end of its own, such as a stream; ordinary requests are left
// to finish. The caller must call cancel.
func Context(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-httpserver.Draining(ctx):
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// silentGrace is how long a connection that has sent nothing has, once
// shutdown begins, to send its request.
const silentGrace = time.Second

// CloseSilent makes srv's shutdown close the connections that have not sent a
// request, such as the spare ones browsers and HTTP clients open ahead of
// need. [http.Server.Shutdown] waits for one until it is 5 s old. It sets
// srv.ConnState, so call it before serving.
func CloseSilent(srv *http.Server) {
	var mu sync.Mutex
	silent := map[net.Conn]struct{}{}
	srv.ConnState = func(c net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		if state == http.StateNew {
			silent[c] = struct{}{}
		} else {
			delete(silent, c)
		}
	}
	srv.RegisterOnShutdown(func() {
		time.AfterFunc(silentGrace, func() {
			mu.Lock()
			defer mu.Unlock()
			for c := range silent {
				_ = c.Close()
			}
		})
	})
}
