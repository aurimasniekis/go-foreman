package identity

import (
	"context"
	"errors"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// StoredPermissions returns what the stored roles of an account allow, and
// whether the account exists and is enabled. It is [store.Store.Permissions].
func StoredPermissions(ctx context.Context, q store.RowReader, userID string) (have []rbac.Permission, enabled bool, err error) {
	u, err := getUser(ctx, q, userID)
	if errors.Is(err, apperr.ErrNotFound) || err == nil && u.Disabled {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	roles := Policy().Roles
	for _, r := range u.Roles {
		have = append(have, roles[r]...)
	}
	return have, true, nil
}
