package identity_test

import (
	"errors"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-foreman/internal/httpapi"
	"github.com/aurimasniekis/go-foreman/internal/identity"
)

// A rule of httpapi that names nothing lets nobody in, also not who may do
// everything.
func TestRuleWithoutPermissions(t *testing.T) {
	f := newFixture(t)
	root, err := f.users.Create(t.Context(), identity.UserInput{Username: "root", Roles: []rbac.Role{identity.RoleAdmin}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := tokenContext(t, f, root)
	if err := httpapi.Can(identity.UsersManage).Check(ctx); err != nil {
		t.Fatalf("the administrator of this test: %v", err)
	}
	for name, rule := range map[string]httpapi.Rule{"the zero rule": {}, "Can()": httpapi.Can()} {
		if err := rule.Check(ctx); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v, want forbidden", name, err)
		}
		if _, err := rule.Enforce(ctx); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s, enforced: %v, want forbidden", name, err)
		}
	}
}
