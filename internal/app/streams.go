package app

import (
	"context"
	"fmt"
	"net/http"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/changefeed"
)

// A live stream is open only while its caller's access is what it was when the
// stream started. It ends when the session or API token ends, and when what the
// stored roles of the account allow changes or the account can no longer be
// used. The client then connects again and is checked like any request.

// noticesKept is how many changes may wait for a stream to look at them. When
// more arrive the stream reads the account again, as one of them may be its.
const noticesKept = 16

type storedKey struct{}

// storedPermissions returns what the stored roles of the caller of a live
// stream allowed when it started.
func storedPermissions(ctx context.Context) []rbac.Permission {
	have, _ := ctx.Value(storedKey{}).([]rbac.Permission)
	return have
}

// liveStream serves next as a live stream to callers who may do need.
func (a *App) liveStream(next http.Handler, need ...rbac.Permission) http.Handler {
	checked := a.endWithPermissions(drained(next), need)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Zero keeps the module's default. The sign-in module follows the
		// session or token, checked the permissions.
		a.auth.EndWithSession(webapi.WithRecheck(a.streamRecheck))(checked).ServeHTTP(w, r)
	})
}

func (a *App) endWithPermissions(next http.Handler, need []rbac.Permission) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := webapi.PrincipalFrom(r.Context())
		if !ok {
			_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeUnauthenticated, "sign in or send an API token"))
			return
		}
		// Subscribe before reading, so no change falls between the two.
		notices := a.Store.Changes.Subscribe(noticesKept, changefeed.Topic)
		defer notices.Close()
		// The stored roles count from the start: the principal's may be older.
		have, enabled, err := a.Store.Permissions(r.Context(), a.Store.Read(), p.UserID)
		switch {
		case err != nil:
			// A client that left during the read is nothing to report.
			if r.Context().Err() == nil {
				a.log.Error("start stream", "user", p.UserID, "error", err)
			}
			err = fmt.Errorf("read permissions: %w", err)
		case !enabled:
			err = apperr.New(apperr.CodeUnauthenticated, "your session or API token no longer works; sign in again")
		case !rbac.Covers(have, need):
			err = apperr.New(apperr.CodeForbidden, "you no longer have the permission for this")
		}
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}

		ctx, end := context.WithCancel(r.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			var missed uint64
			for {
				select {
				case <-ctx.Done():
					return
				case c := <-notices.C():
					dropped := notices.Dropped()
					if dropped == missed && (c.Type != "user" || c.ID != p.UserID) {
						continue
					}
					missed = dropped
					now, enabled, err := a.Store.Permissions(ctx, a.Store.Read(), p.UserID)
					if err == nil && enabled && rbac.Covers(now, have) && rbac.Covers(have, now) {
						continue
					}
					if err != nil && ctx.Err() == nil {
						a.log.Warn("ending stream: cannot read permissions", "user", p.UserID, "error", err)
					}
					end()
					return
				}
			}
		}()
		// Also on a panic of the handler: no goroutine outlives the request.
		defer func() {
			end()
			<-done
		}()
		next.ServeHTTP(endingWriter{w, ctx}, r.WithContext(context.WithValue(ctx, storedKey{}, have)))
	})
}

// endingWriter writes nothing once its stream has ended, also not what the
// handler had already read.
type endingWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w endingWriter) Write(b []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, context.Cause(w.ctx)
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets [http.ResponseController] flush.
func (w endingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
