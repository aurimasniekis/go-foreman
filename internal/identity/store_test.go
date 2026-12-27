package identity_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/auth/webapi/webapitest"
	"github.com/aurimasniekis/go-x/changefeed"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/storetest"
)

type seeder struct {
	*identity.Store
	db *store.Store
	t  *testing.T
}

func (s seeder) Add(u webapi.User) {
	err := s.db.Tx(context.Background(), "seed", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO users
			(id, username, display_name, password_hash, totp_secret, totp_enabled, totp_last_step, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1)`,
			u.ID, u.Username, u.DisplayName, u.PasswordHash, u.TOTPSecret, u.TOTPEnabled, u.TOTPLastStep)
		return err
	})
	if err != nil {
		s.t.Error(err)
	}
}

// The store must keep every promise go-x's sign-in API relies on.
func TestUserStoreContract(t *testing.T) {
	webapitest.Run(t, func(t *testing.T) webapitest.Seeder {
		db := storetest.Open(t)
		return seeder{identity.NewStore(db), db, t}
	})
}

// The store confirms a change in the transaction that makes it.
func TestUserStoreChangeCheck(t *testing.T) {
	webapitest.RunChangeCheck(t, func(t *testing.T) webapitest.Seeder {
		db := storetest.Open(t)
		return seeder{identity.NewStore(db), db, t}
	})
}

type fixture struct {
	users    *identity.Users
	store    *identity.Store
	engine   *rbac.Engine
	sessions *session.Manager
	tokens   *token.Manager[webapi.TokenScope]
	hasher   *password.Hasher
	db       *store.Store
	log      *auditchain.Store
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := storetest.Open(t)
	st := identity.NewStore(db)
	engine, err := rbac.New(t.Context(), identity.Policy(), st)
	if err != nil {
		t.Fatal(err)
	}
	hasher, err := password.New(password.WithParams(password.OWASPMinimumParams()))
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := session.NewManager(sqlstore.Sessions(db.DB))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := token.NewManager[webapi.TokenScope](token.MustFormat("foreman", "at"), sqlstore.Tokens[webapi.TokenScope](db.DB))
	if err != nil {
		t.Fatal(err)
	}
	return fixture{identity.NewUsers(st, hasher, sessions, tokens, engine), st, engine, sessions, tokens, hasher, db, db.Chain}
}

const goodPassword = "a long enough password"

func anyVersion(identity.User) error { return nil }

func TestLastAdministratorIsKept(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	admin, err := f.users.Create(ctx, identity.UserInput{Username: " Admin ", Roles: []rbac.Role{identity.RoleAdmin}, Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	if admin.Username != "admin" || !f.engine.Allowed(admin.ID, identity.Domain, identity.UsersManage) {
		t.Fatalf("unexpected administrator: %+v", admin)
	}
	for name, change := range map[string]func() error{
		"delete": func() error { return f.users.Delete(ctx, admin.ID) },
		"disable": func() error {
			_, err := f.users.Update(ctx, admin.ID, identity.UserInput{Username: "admin", Roles: admin.Roles, Disabled: true}, anyVersion)
			return err
		},
		"demote": func() error {
			_, err := f.users.Update(ctx, admin.ID, identity.UserInput{Username: "admin", Roles: []rbac.Role{identity.RoleViewer}}, anyVersion)
			return err
		},
	} {
		if err := change(); !errors.Is(err, apperr.ErrConflict) {
			t.Errorf("%s: got %v, want a conflict", name, err)
		}
	}
	if u, err := f.users.Get(ctx, admin.ID); err != nil || u.Disabled || len(u.Roles) != 1 || u.Roles[0] != identity.RoleAdmin {
		t.Fatalf("a refused change was applied: %+v, %v", u, err)
	}
}

func TestDisabledUserLosesAccess(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	for _, in := range []identity.UserInput{
		{Username: "root", Roles: []rbac.Role{identity.RoleAdmin}, Password: goodPassword},
		{Username: "eve", Roles: []rbac.Role{identity.RoleEditor}, Password: goodPassword},
	} {
		if _, err := f.users.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	eve, err := f.store.UserByUsername(ctx, "eve")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.users.Update(ctx, eve.ID, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleEditor}, Disabled: true}, anyVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UserByID(ctx, eve.ID); !errors.Is(err, webapi.ErrNotFound) {
		t.Errorf("a disabled user can still sign in: %v", err)
	}
	if f.engine.Allowed(eve.ID, identity.Domain, identity.TasksRead) {
		t.Error("a disabled user keeps permissions")
	}
	events, err := f.log.Query(ctx, auditchain.Filter{TargetID: eve.ID, Newest: true})
	if err != nil || len(events) != 2 || events[0].Event.Action != "user.update" {
		t.Errorf("audit log: %+v, %v", events, err)
	}
}

func TestRolesOnlyGrow(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	ids := map[rbac.Role]string{}
	for _, r := range identity.Policy().Order {
		u, err := f.users.Create(ctx, identity.UserInput{Username: string(r), Roles: []rbac.Role{r}})
		if err != nil {
			t.Fatal(err)
		}
		ids[r] = u.ID
	}
	order := identity.Policy().Order
	for i, r := range order[:len(order)-1] {
		for _, p := range f.engine.RolePermissions(r) {
			if !f.engine.Allowed(ids[order[i+1]], identity.Domain, p) {
				t.Errorf("%s may %s but %s may not", r, p, order[i+1])
			}
		}
	}
	if f.engine.Allowed(ids[identity.RoleEditor], identity.Domain, identity.CredentialsManage) {
		t.Error("an editor may manage credentials")
	}
}

func TestDeletedUserLosesTokens(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	var ids []string
	for _, name := range []string{"root", "other"} {
		u, err := f.users.Create(ctx, identity.UserInput{Username: name, Roles: []rbac.Role{identity.RoleAdmin}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, u.ID)
	}
	raw, _, err := f.tokens.Issue(ctx, token.IssueInput[webapi.TokenScope]{OwnerID: ids[1], Name: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.users.Delete(ctx, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tokens.Authenticate(ctx, raw, netip.Addr{}); err == nil {
		t.Error("the token of a deleted user still works")
	}
}

// endsOnChange is a context that ends once a change has been committed, as
// that of a request does whose client leaves right after saving.
type endsOnChange struct {
	context.Context
	cancel  context.CancelFunc
	changes <-chan changefeed.Change
}

func (c endsOnChange) check() {
	select {
	case <-c.changes:
		c.cancel()
	default:
	}
}

func (c endsOnChange) Done() <-chan struct{} { c.check(); return c.Context.Done() }
func (c endsOnChange) Err() error            { c.check(); return c.Context.Err() }

func TestRolesApplyWhenTheContextHasEnded(t *testing.T) {
	f := newFixture(t)
	leaving := func(change func(context.Context) error) {
		t.Helper()
		inner, cancel := context.WithCancel(t.Context())
		defer cancel()
		sub := f.db.Changes.Subscribe(1)
		defer sub.Close()
		ctx := endsOnChange{inner, cancel, sub.C()}
		if err := change(ctx); err != nil {
			t.Error(err)
		}
		if ctx.Err() == nil {
			t.Fatal("the context did not end")
		}
	}
	manages := func(id string) bool { return f.engine.Allowed(id, identity.Domain, identity.UsersManage) }

	if _, err := f.users.Create(t.Context(), identity.UserInput{Username: "root", Roles: []rbac.Role{identity.RoleAdmin}}); err != nil {
		t.Fatal(err)
	}
	var eve identity.User
	leaving(func(ctx context.Context) (err error) {
		eve, err = f.users.Create(ctx, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleAdmin}})
		return err
	})
	if !manages(eve.ID) {
		t.Error("the roles of a new account are not in force")
	}
	leaving(func(ctx context.Context) error {
		_, err := f.users.Update(ctx, eve.ID, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleViewer}}, anyVersion)
		return err
	})
	if manages(eve.ID) {
		t.Error("a removed role is still in force")
	}
	if _, err := f.users.Update(t.Context(), eve.ID, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleAdmin}}, anyVersion); err != nil {
		t.Fatal(err)
	}
	leaving(func(ctx context.Context) error { return f.users.Delete(ctx, eve.ID) })
	if manages(eve.ID) {
		t.Error("the roles of a deleted account are still in force")
	}
}

// endsOnceStored is a context that ends as soon as another connection sees a
// linked identity, so as soon as a new account is stored.
type endsOnceStored struct {
	context.Context
	cancel context.CancelFunc
	db     *sql.DB
}

func (c endsOnceStored) check() {
	var n int
	if err := c.db.QueryRowContext(context.Background(), `SELECT count(*) FROM user_identities`).Scan(&n); err == nil && n > 0 {
		c.cancel()
	}
}

func (c endsOnceStored) Done() <-chan struct{} { c.check(); return c.Context.Done() }
func (c endsOnceStored) Err() error            { c.check(); return c.Context.Err() }

// The role of an account made by a first single sign-on is in force even when
// the browser left as soon as the account was stored.
func TestFederatedRoleAppliesWhenTheContextHasEnded(t *testing.T) {
	f := newFixture(t)
	f.store.JITRole = identity.RoleAdmin
	other, err := sql.Open("sqlite", "file:"+f.db.Path()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	inner, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := endsOnceStored{inner, cancel, other}
	claims := oidc.Claims{Issuer: "https://idp.example", Subject: "u-ana", PreferredUsername: "ana"}

	// The sign-in of a browser that left may fail; the account is stored.
	_, _ = f.store.CreateFederated(ctx, claims)
	if inner.Err() == nil {
		t.Fatal("the context did not end")
	}
	u, err := f.store.UserByIdentity(t.Context(), claims.Issuer, claims.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if !f.engine.Allowed(u.ID, identity.Domain, identity.UsersManage) {
		t.Error("the stored role of a new account is not in force")
	}
}

// The change check and the write share one transaction: what the check writes
// is rolled back with a write that is refused.
func TestChangeCheckSharesTheTransactionOfTheWrite(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	claims := oidc.Claims{Issuer: "https://idp.example", Subject: "u-ana", PreferredUsername: "ana", Name: "Ana"}
	u, err := f.store.CreateFederated(ctx, claims)
	if err != nil {
		t.Fatal(err)
	}
	checked := webapi.ContextWithChangeCheck(ctx, func(ctx context.Context, q session.Querier, now webapi.User) error {
		tx, ok := q.(*sqlitedb.Tx)
		if !ok {
			return fmt.Errorf("the check was given %T", q)
		}
		_, err := tx.ExecContext(ctx, `UPDATE users SET display_name = 'marker' WHERE id = ?`, now.ID)
		return err
	})
	if err := f.store.UnlinkIdentity(checked, u.ID, claims.Issuer, claims.Subject); !errors.Is(err, webapi.ErrLastSignInMethod) {
		t.Fatalf("unlink: %v", err)
	}
	got, err := f.store.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Ana" {
		t.Errorf("display name %q: the check's write outlived the refused change", got.DisplayName)
	}
}

// Turning the second factor off, removing the recovery codes, ending the
// sessions and recording it are one change.
func TestTwoFactorResetIsOneTransaction(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	u, err := f.users.Create(ctx, identity.UserInput{Username: "eve", Roles: []rbac.Role{identity.RoleEditor}, Password: goodPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.BeginTOTP(ctx, u.ID, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.store.EnableTOTP(ctx, u.ID, []byte("secret"), 1, [][]byte{[]byte("code")}); err != nil || !ok {
		t.Fatalf("enable: %v, %v", ok, err)
	}
	if _, _, err := f.sessions.Create(ctx, session.CreateInput{UserID: u.ID}); err != nil {
		t.Fatal(err)
	}
	check := func(enabled bool, codes, sessions, entries int) {
		t.Helper()
		got, err := f.store.UserByID(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		unused, err := f.store.UnusedRecoveryCodes(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		live, err := f.sessions.List(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		events, err := f.log.Query(ctx, auditchain.Filter{TargetID: u.ID, Newest: true})
		if err != nil {
			t.Fatal(err)
		}
		recorded := 0
		for _, e := range events {
			if e.Event.Action == "user.reset_two_factor" {
				recorded++
			}
		}
		if got.TOTPEnabled != enabled || (len(got.TOTPSecret) > 0) != enabled || len(unused) != codes || len(live) != sessions || recorded != entries {
			t.Errorf("enabled %t, secret of %d bytes, %d codes, %d sessions, %d audit entries; want %t, %d, %d, %d",
				got.TOTPEnabled, len(got.TOTPSecret), len(unused), len(live), recorded, enabled, codes, sessions, entries)
		}
	}

	// Sessions that cannot be ended keep the whole change from being stored.
	exec := func(query string) {
		t.Helper()
		if _, err := f.db.Write().ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	table := sqlstore.DefaultTables().Sessions
	exec(`CREATE TRIGGER keep_updates BEFORE UPDATE ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	exec(`CREATE TRIGGER keep_deletes BEFORE DELETE ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	if err := f.users.ResetTwoFactor(ctx, u.ID); err == nil {
		t.Fatal("the reset succeeded")
	}
	check(true, 1, 1, 0)

	exec(`DROP TRIGGER keep_updates`)
	exec(`DROP TRIGGER keep_deletes`)
	if err := f.users.ResetTwoFactor(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	check(false, 0, 0, 1)

	if err := f.users.ResetTwoFactor(ctx, "usr_nobody"); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}
}
