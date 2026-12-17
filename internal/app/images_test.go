package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

// An image change names the version it is based on, so two editors do not
// overwrite each other.
func TestImageVersion(t *testing.T) {
	admin := apptest.New(t).Admin()
	var img struct{ ID string }
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code"}, &img)
	change := map[string]any{"ref": "foreman-claude:dev", "name": "Claude Code 2"}
	admin.Want(http.StatusPreconditionRequired, "PUT", "/api/v1/images/"+img.ID, change, nil)
	etag := admin.Want(http.StatusOK, "GET", "/api/v1/images/"+img.ID, nil, nil).Get("ETag")
	admin.Want(http.StatusOK, "PUT", "/api/v1/images/"+img.ID, change, nil, http.Header{"If-Match": {etag}})
	admin.Want(http.StatusPreconditionFailed, "PUT", "/api/v1/images/"+img.ID, change, nil, http.Header{"If-Match": {etag}})
}
