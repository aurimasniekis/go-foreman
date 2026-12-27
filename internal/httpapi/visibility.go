package httpapi

import (
	"context"

	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-foreman/internal/identity"
)

// visibility says which permission shows that a resource of a kind changed.
//
//nolint:gochecknoglobals // read-only definitions
var visibility = map[string]rbac.Permission{
	"user":       identity.UsersManage,
	"task":       identity.TasksRead,
	"image":      identity.SettingsRead,
	"settings":   identity.SettingsRead,
	"run":        identity.RunsRead,
	"agent":      identity.AgentsRead,
	"credential": identity.CredentialsRead,
	"pool":       identity.CredentialsRead,
	"price":      identity.SettingsRead,
	"mcp_server": identity.MCPRead,
	"trigger":    identity.TasksRead,
}

// MaySee reports whether the caller may learn that a resource of this kind
// changed: both the request and the stored permissions of the account must
// allow it. An unknown kind is visible to nobody.
func MaySee(ctx context.Context, stored []rbac.Permission, kind string) bool {
	perm, ok := visibility[kind]
	return ok && Can(perm).Check(ctx) == nil && rbac.Covers(stored, []rbac.Permission{perm})
}
