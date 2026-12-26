package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

// A proxy or CDN that compresses an answer may turn its ETag "x" into W/"x",
// which the browser then sends back as If-Match.
func TestUpdateAcceptsWeakenedETag(t *testing.T) {
	admin := apptest.New(t).Admin()
	var u user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &u)

	for _, tc := range []struct {
		path            string
		change, restore map[string]any
	}{
		{
			path:    "/api/v1/users/" + u.ID,
			change:  map[string]any{"username": "bob", "roles": []string{"operator"}},
			restore: map[string]any{"username": "bob", "roles": []string{"viewer"}},
		},
		{
			path:    "/api/v1/settings/general",
			change:  map[string]any{"default_model": "claude-opus-5-5", "max_runs": 4, "instructions": "a"},
			restore: map[string]any{"default_model": "claude-opus-5-5", "max_runs": 4, "instructions": "b"},
		},
	} {
		etag := func() string { return admin.Want(http.StatusOK, "GET", tc.path, nil, nil).Get("ETag") }
		put := func(code int, body map[string]any, ifMatch string) {
			admin.Want(code, "PUT", tc.path, body, nil, http.Header{"If-Match": {ifMatch}})
		}

		first := etag()
		put(http.StatusOK, tc.change, "W/"+first)
		put(http.StatusPreconditionFailed, tc.restore, "W/"+first)
		put(http.StatusPreconditionFailed, tc.restore, `W/"other", `+first)
		admin.Want(http.StatusPreconditionRequired, "PUT", tc.path, tc.restore, nil)
		put(http.StatusOK, tc.restore, "W/"+first+", W/"+etag())
		put(http.StatusOK, tc.change, `"other",W/`+etag())
	}
}
