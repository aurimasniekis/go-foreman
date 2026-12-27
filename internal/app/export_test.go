package app

import (
	"net/http"
	"time"

	"github.com/aurimasniekis/go-x/auth/rbac"
)

// SetStreamRecheck makes streams opened from now on check their session or
// token every d.
func (a *App) SetStreamRecheck(d time.Duration) { a.streamRecheck = d }

// ServeWithPermissions serves next to the holder of an API token as
// endWithPermissions does a live stream.
func (a *App) ServeWithPermissions(next http.Handler, need ...rbac.Permission) http.Handler {
	return a.auth.Bearer()(a.endWithPermissions(next, need))
}
