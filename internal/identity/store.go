package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/auth/oidc"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Store keeps users in SQLite. It implements webapi.UserStore and
// rbac.GrantLoader. A disabled user is invisible to both, so sessions and API
// tokens of that user stop working at once.
type Store struct {
	db *store.Store
	// JITRole is the role of accounts created by a first SSO sign-in.
	JITRole rbac.Role
	// roles is the engine that loads its grants from this store, set by
	// NewUsers. It is reloaded when the store gives a new account its role.
	roles *rbac.Engine
}

// NewStore returns the user store kept in db.
func NewStore(db *store.Store) *Store { return &Store{db: db, JITRole: RoleViewer} }

var (
	_ webapi.UserStore = (*Store)(nil)
	_ rbac.GrantLoader = (*Store)(nil)
)

const signInColumns = `id, username, display_name, password_hash, totp_secret, totp_enabled, totp_last_step`

func (st *Store) signIn(ctx context.Context, where string, args ...any) (webapi.User, error) {
	return signInUser(ctx, st.db.Read(), where, args...)
}

func signInUser(ctx context.Context, q store.RowReader, where string, args ...any) (webapi.User, error) {
	var u webapi.User
	err := q.QueryRowContext(ctx, `SELECT `+signInColumns+` FROM users WHERE disabled = 0 AND `+where, args...).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.TOTPSecret, &u.TOTPEnabled, &u.TOTPLastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return webapi.User{}, fmt.Errorf("%w: user", webapi.ErrNotFound)
	}
	return u, err
}

// UserByUsername implements webapi.UserStore.
func (st *Store) UserByUsername(ctx context.Context, username string) (webapi.User, error) {
	return st.signIn(ctx, "username = ?", username)
}

// UserByID implements webapi.UserStore.
func (st *Store) UserByID(ctx context.Context, id string) (webapi.User, error) {
	return st.signIn(ctx, "id = ?", id)
}

// UserByIdentity implements webapi.UserStore. Identities are matched by issuer
// and subject, never by e-mail address.
func (st *Store) UserByIdentity(ctx context.Context, issuer, subject string) (webapi.User, error) {
	return st.signIn(ctx, "id = (SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?)", issuer, subject)
}

// changeAccount runs one write of the account userID in a transaction. Every
// write of webapi.UserStore and webapi.IdentityLinker goes through it, and so do
// Tokens.Insert and Tokens.Revoke. A change
// that a signed-in user asks for is stored only while their session is live and
// the account is as their request relied on, which the transaction confirms
// before it compares or writes anything.
//
// It is the database's own transaction, not store.Store.Tx: an own account needs
// no permission, and a sign-in has no signed-in caller yet.
func (st *Store) changeAccount(ctx context.Context, name, userID string, write func(*sqlitedb.Tx) error) error {
	return st.db.DB.Tx(ctx, name, func(tx *sqlitedb.Tx) error {
		if check, ok := webapi.ChangeCheckFrom(ctx); ok {
			// A missing or disabled account is the zero User.
			now, err := signInUser(ctx, tx, "id = ?", userID)
			if err != nil && !errors.Is(err, webapi.ErrNotFound) {
				return err
			}
			if err := check(ctx, tx, now); err != nil {
				return err
			}
		}
		return write(tx)
	})
}

// CreateFederated implements webapi.UserStore.
func (st *Store) CreateFederated(ctx context.Context, c oidc.Claims) (webapi.User, error) {
	var id string
	// The account does not exist yet, so there is none to name.
	err := st.changeAccount(ctx, "user.create_federated", "", func(tx *sqlitedb.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`, c.Issuer, c.Subject).Scan(&id)
		if !errors.Is(err, sql.ErrNoRows) {
			return err // nil: another first sign-in linked it already
		}
		name := NormalizeUsername(c.PreferredUsername)
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE username = ?`, name).Scan(&taken); err != nil {
			return err
		}
		if ValidUsername(name) != nil || taken > 0 {
			name = "sso-" + strings.ToLower(ulid.New().String())
		}
		u := User{Username: name, DisplayName: c.Name, Roles: []rbac.Role{st.JITRole}}
		if err := insertUser(ctx, tx, &u, ""); err != nil {
			return err
		}
		id = u.ID
		_, err = tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at) VALUES (?, ?, ?, ?)`,
			c.Issuer, c.Subject, id, tx.NowMillis())
		return err
	})
	if err != nil {
		return webapi.User{}, err
	}
	// The role is stored, so it is put in force whatever becomes of the request.
	if st.roles != nil {
		if err := st.roles.Reload(context.WithoutCancel(ctx)); err != nil {
			return webapi.User{}, err
		}
	}
	return st.UserByID(ctx, id)
}

func (st *Store) swap(ctx context.Context, name, userID, query string, args ...any) (bool, error) {
	var ok bool
	err := st.changeAccount(ctx, name, userID, func(tx *sqlitedb.Tx) (err error) {
		ok, err = store.Changed(ctx, tx, query, args...)
		return err
	})
	return ok && err == nil, err
}

// ReplacePasswordHash implements webapi.UserStore.
func (st *Store) ReplacePasswordHash(ctx context.Context, userID, oldHash, newHash string) (bool, error) {
	return st.swap(ctx, "user.password", userID, `UPDATE users SET password_hash = ? WHERE id = ? AND password_hash = ?`, newHash, userID, oldHash)
}

// AdvanceTOTPStep implements webapi.UserStore.
func (st *Store) AdvanceTOTPStep(ctx context.Context, userID string, prev, next int64) (bool, error) {
	return st.swap(ctx, "totp.advance", userID, `UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_last_step = ?`, next, userID, prev)
}

// UseRecoveryCode implements webapi.UserStore.
func (st *Store) UseRecoveryCode(ctx context.Context, userID, codeID string, digest []byte) (bool, error) {
	id, err := strconv.ParseInt(codeID, 10, 64)
	if err != nil {
		return false, nil //nolint:nilerr // not an ID of ours, so not a usable code
	}
	return st.swap(ctx, "recovery.use", userID, `UPDATE user_recovery_codes SET used_at = ?
		WHERE id = ? AND user_id = ? AND digest = ? AND used_at = 0`, time.Now().UnixMilli(), id, userID, digest)
}

// BeginTOTP implements webapi.UserStore.
func (st *Store) BeginTOTP(ctx context.Context, userID string, secret []byte) error {
	ok, err := st.swap(ctx, "totp.begin", userID, `UPDATE users SET totp_secret = ?, totp_last_step = 0 WHERE id = ? AND totp_enabled = 0`, secret, userID)
	if err != nil || ok {
		return err
	}
	u, err := st.UserByID(ctx, userID)
	if err == nil && u.TOTPEnabled {
		return webapi.ErrTOTPEnabled
	}
	return err
}

// EnableTOTP implements webapi.UserStore.
func (st *Store) EnableTOTP(ctx context.Context, userID string, secret []byte, step int64, recovery [][]byte) (bool, error) {
	var enabled bool
	err := st.changeAccount(ctx, "totp.enable", userID, func(tx *sqlitedb.Tx) error {
		ok, err := store.Changed(ctx, tx, `UPDATE users SET totp_enabled = 1, totp_last_step = ?
			WHERE id = ? AND totp_enabled = 0 AND totp_secret = ?`, step, userID, secret)
		if enabled = ok; err != nil || !ok {
			return err
		}
		return replaceCodes(ctx, tx, userID, recovery)
	})
	return enabled && err == nil, err
}

// DisableTOTP implements webapi.UserStore.
func (st *Store) DisableTOTP(ctx context.Context, userID string) error {
	return st.changeAccount(ctx, "totp.disable", userID, func(tx *sqlitedb.Tx) error { return disableTOTP(ctx, tx, userID) })
}

func disableTOTP(ctx context.Context, tx *sqlitedb.Tx, userID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE users SET totp_enabled = 0, totp_secret = NULL, totp_last_step = 0 WHERE id = ?`, userID); err != nil {
		return err
	}
	return replaceCodes(ctx, tx, userID, nil)
}

// UnusedRecoveryCodes implements webapi.UserStore.
func (st *Store) UnusedRecoveryCodes(ctx context.Context, userID string) ([]webapi.RecoveryCode, error) {
	rows, err := st.db.Read().QueryContext(ctx, `SELECT id, digest FROM user_recovery_codes WHERE user_id = ? AND used_at = 0 ORDER BY id`, userID)
	return store.Collect(rows, err, func(r *sql.Rows) (c webapi.RecoveryCode, err error) {
		err = r.Scan(&c.ID, &c.Digest)
		return c, err
	})
}

// ReplaceRecoveryCodes implements webapi.UserStore.
func (st *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, digests [][]byte) error {
	return st.changeAccount(ctx, "recovery.replace", userID, func(tx *sqlitedb.Tx) error { return replaceCodes(ctx, tx, userID, digests) })
}

func replaceCodes(ctx context.Context, tx *sqlitedb.Tx, userID string, digests [][]byte) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, d := range digests {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_recovery_codes (user_id, digest) VALUES (?, ?)`, userID, d); err != nil {
			return err
		}
	}
	return nil
}

// LoadGrants implements rbac.GrantLoader.
func (st *Store) LoadGrants(ctx context.Context) ([]rbac.Grant, error) {
	rows, err := st.db.Read().QueryContext(ctx, `SELECT r.user_id, r.role FROM user_roles r JOIN users u ON u.id = r.user_id WHERE u.disabled = 0`)
	return store.Collect(rows, err, func(r *sql.Rows) (rbac.Grant, error) {
		g := rbac.Grant{Domain: Domain}
		var role string
		err := r.Scan(&g.Subject, &role)
		g.Role = rbac.Role(role)
		return g, err
	})
}

// LinkIdentity implements webapi.IdentityLinker.
func (st *Store) LinkIdentity(ctx context.Context, userID, issuer, subject string) error {
	return st.changeAccount(ctx, "user.link_identity", userID, func(tx *sqlitedb.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("user %s: %w", userID, webapi.ErrNotFound)
		}
		var holder string
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`, issuer, subject).Scan(&holder)
		switch {
		case err == nil && holder == userID:
			return nil
		case err == nil:
			return webapi.ErrIdentityLinked
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id, created_at) VALUES (?, ?, ?, ?)`,
			issuer, subject, userID, tx.NowMillis())
		return err
	})
}

// UnlinkIdentity implements webapi.IdentityLinker. SQLite runs one write
// transaction at a time, so the count and the removal cannot interleave with
// another unlink.
func (st *Store) UnlinkIdentity(ctx context.Context, userID, issuer, subject string) error {
	return st.changeAccount(ctx, "user.unlink_identity", userID, func(tx *sqlitedb.Tx) error {
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM user_identities WHERE issuer = ? AND subject = ? AND user_id = ?`,
			issuer, subject, userID).Scan(&held); err != nil || held == 0 {
			return err
		}
		var hash string
		var others int
		if err := tx.QueryRowContext(ctx, `SELECT password_hash, (SELECT count(*) FROM user_identities WHERE user_id = users.id) - 1
			FROM users WHERE id = ?`, userID).Scan(&hash, &others); err != nil {
			return err
		}
		if hash == "" && others == 0 {
			return webapi.ErrLastSignInMethod
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM user_identities WHERE issuer = ? AND subject = ? AND user_id = ?`, issuer, subject, userID)
		return err
	})
}

// Identities implements webapi.IdentityLinker.
func (st *Store) Identities(ctx context.Context, userID string) ([]webapi.Identity, error) {
	rows, err := st.db.Read().QueryContext(ctx, `SELECT issuer, subject, created_at FROM user_identities WHERE user_id = ? ORDER BY created_at, issuer, subject`, userID)
	out, err := store.Collect(rows, err, func(r *sql.Rows) (webapi.Identity, error) {
		var id webapi.Identity
		var at int64
		err := r.Scan(&id.Issuer, &id.Subject, &at)
		id.LinkedAt = time.UnixMilli(at)
		return id, err
	})
	if out == nil {
		out = []webapi.Identity{}
	}
	return out, err
}
