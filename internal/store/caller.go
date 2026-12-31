package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
)

// RowReader reads one row: a transaction, or the read pool.
type RowReader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type (
	requireKey  struct{}
	followUpKey struct{}
)

// Require returns ctx with permissions its caller needs, all of them, for the
// changes made under it. Whoever checks a request's permissions calls it. The
// permissions ctx already names are still needed: a later call only tightens.
func Require(ctx context.Context, perms ...rbac.Permission) context.Context {
	have, _ := ctx.Value(requireKey{}).([]rbac.Permission)
	return context.WithValue(ctx, requireKey{}, append(slices.Clone(have), perms...))
}

// FollowUp returns ctx for what Foreman itself records about a change that is
// already stored, such as the first event of a run that was started. It is
// recorded whatever becomes of the caller meanwhile.
func FollowUp(ctx context.Context) context.Context {
	return context.WithValue(ctx, followUpKey{}, true)
}

// Tx runs one change in a transaction. It hides the database's own Tx, so that
// a change a signed-in caller asks for is stored only while they may make it:
// their session or token works, their account is enabled and its stored roles
// give the permissions named with [Require]. All of it is read in the
// transaction of the change. A refused change is audited as denied.
//
// Work without a signed-in caller is Foreman's own, an agent's or a webhook's,
// and runs as it is. So does a [FollowUp].
func (s *Store) Tx(ctx context.Context, name string, fn func(*sqlitedb.Tx) error) error {
	caller, signedIn := webapi.PrincipalFrom(ctx)
	if followUp, _ := ctx.Value(followUpKey{}).(bool); !signedIn || followUp {
		return s.DB.Tx(ctx, name, fn)
	}
	need, _ := ctx.Value(requireKey{}).([]rbac.Permission)
	check, ok := webapi.CallerCheckFrom(ctx)
	if len(need) == 0 || !ok || s.Permissions == nil {
		return fmt.Errorf("store: %s: a signed-in caller's change must name its permission and be checked", name)
	}
	var refused string
	var missing rbac.Permission
	err := s.DB.Tx(ctx, name, func(tx *sqlitedb.Tx) error {
		refused, missing = "", need[0]
		err := check(ctx, tx)
		if err != nil && !errors.Is(err, webapi.ErrSessionEnded) {
			return err
		}
		var have []rbac.Permission
		enabled := false
		if err == nil {
			if have, enabled, err = s.Permissions(ctx, tx, caller.UserID); err != nil {
				return err
			}
		}
		if !enabled {
			refused = "access_ended"
			return apperr.New(apperr.CodeUnauthenticated, "your session or API token no longer works; sign in again")
		}
		for _, p := range need {
			if !rbac.Covers(have, []rbac.Permission{p}) {
				refused, missing = "permission_missing", p
				return apperr.New(apperr.CodeForbidden, "this needs the permission %s", p)
			}
		}
		return fn(tx)
	})
	if err != nil && refused != "" {
		// Recorded even when the request has ended.
		s.Audit.Emit(context.WithoutCancel(ctx), audit.Event{
			Action: name, Outcome: audit.OutcomeDenied, Reason: refused, Details: map[string]any{"permission": missing.String()},
		})
	}
	return err
}
