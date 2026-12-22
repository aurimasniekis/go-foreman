package app

import (
	"net/http"

	"github.com/aurimasniekis/go-foreman/internal/drain"
)

// drained ends a stream when the server begins to shut down, which otherwise
// waits for it until its deadline: a stream has no end of its own, and the
// client reconnects and resumes. It is for event streams only, as ordinary
// requests are left to finish.
func drained(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := drain.Context(r.Context())
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
