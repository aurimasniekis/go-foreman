// Package identity holds users, their roles and what each role may do.
package identity

import "github.com/aurimasniekis/go-x/auth/rbac"

// Domain is the only RBAC domain: Foreman has no tenants.
const Domain = "foreman"

// Permissions. Every API operation names one; starting a one-off run names two.
//
//nolint:gochecknoglobals // read-only definitions
var (
	TasksRead         = rbac.Permission{Object: "tasks", Action: "read"}
	TasksWrite        = rbac.Permission{Object: "tasks", Action: "write"}
	TasksRun          = rbac.Permission{Object: "tasks", Action: "run"}
	RunsRead          = rbac.Permission{Object: "runs", Action: "read"}
	RunsCancel        = rbac.Permission{Object: "runs", Action: "cancel"}
	RunsSensitive     = rbac.Permission{Object: "runs", Action: "sensitive"}
	ArtifactsRead     = rbac.Permission{Object: "artifacts", Action: "read"}
	AgentsRead        = rbac.Permission{Object: "agents", Action: "read"}
	AgentsManage      = rbac.Permission{Object: "agents", Action: "manage"}
	CredentialsRead   = rbac.Permission{Object: "credentials", Action: "read"}
	CredentialsManage = rbac.Permission{Object: "credentials", Action: "manage"}
	MCPRead           = rbac.Permission{Object: "mcp", Action: "read"}
	MCPManage         = rbac.Permission{Object: "mcp", Action: "manage"}
	SettingsRead      = rbac.Permission{Object: "settings", Action: "read"}
	SettingsManage    = rbac.Permission{Object: "settings", Action: "manage"}
	UsersManage       = rbac.Permission{Object: "users", Action: "manage"}
	AuditRead         = rbac.Permission{Object: "audit", Action: "read"}
)

// Roles, from weakest to strongest.
const (
	RoleViewer   rbac.Role = "viewer"
	RoleOperator rbac.Role = "operator"
	RoleEditor   rbac.Role = "editor"
	RoleAdmin    rbac.Role = "admin"
)

// Policy returns the permissions of every role.
func Policy() rbac.Policy {
	viewer := []rbac.Permission{TasksRead, RunsRead, ArtifactsRead, AgentsRead}
	operator := append([]rbac.Permission{TasksRun, RunsCancel, RunsSensitive}, viewer...)
	editor := append([]rbac.Permission{TasksWrite, CredentialsRead, MCPRead, SettingsRead}, operator...)
	return rbac.Policy{
		Roles: map[rbac.Role][]rbac.Permission{
			RoleViewer:   viewer,
			RoleOperator: operator,
			RoleEditor:   editor,
			RoleAdmin:    {{Object: "*", Action: "*"}},
		},
		Order: []rbac.Role{RoleViewer, RoleOperator, RoleEditor, RoleAdmin},
	}
}

// ValidRole reports whether r is a role of the policy.
func ValidRole(r rbac.Role) bool {
	_, ok := Policy().Roles[r]
	return ok
}
