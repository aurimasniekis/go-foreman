package app_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/identity"
)

const accountPassword = "a-long-password-1"

func newAccount(t *testing.T, admin *apptest.Client, name, role string) (u identity.User) {
	t.Helper()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": name, "roles": []string{role}, "password": accountPassword}, &u)
	return u
}

type apiToken struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

func issueToken(t *testing.T, browser *apptest.Client, name string) (tok apiToken) {
	t.Helper()
	browser.Want(http.StatusCreated, "POST", "/api/v1/auth/tokens", map[string]any{"name": name}, &tok)
	return tok
}

// answers requires the status a request with the token gets.
func answers(t *testing.T, s *apptest.Server, tok apiToken, status int) {
	t.Helper()
	s.WithToken(tok.Token).Want(status, "GET", "/api/v1/tasks", nil, nil)
}

// updateUser changes what an administrator controls on an account.
func updateUser(t *testing.T, as *apptest.Client, id string, status int, change map[string]any) {
	t.Helper()
	var u identity.User
	h := as.Want(http.StatusOK, "GET", "/api/v1/users/"+id, nil, &u)
	body := map[string]any{"username": u.Username, "display_name": u.DisplayName, "roles": u.Roles, "disabled": u.Disabled}
	for k, v := range change {
		body[k] = v
	}
	as.Want(status, "PUT", "/api/v1/users/"+id, body, nil, http.Header{"If-Match": {h.Get("ETag")}})
}

func resetTwoFactor(t *testing.T, as *apptest.Client, id string, status int) {
	t.Helper()
	as.Want(status, "POST", "/api/v1/users/"+id+"/reset-two-factor", nil, nil)
}

// tokensEnded requires one audit entry of the action after seq, with the number
// of tokens it ended.
func tokensEnded(t *testing.T, s *apptest.Server, seq int64, action string, want int) {
	t.Helper()
	var got []string
	for _, r := range newest(t, s, seq) {
		if r.Event.Action == action {
			got = append(got, fmt.Sprint(r.Event.Details["tokens_revoked"]))
		}
	}
	if len(got) != 1 || got[0] != fmt.Sprint(want) {
		t.Errorf("%s entries with tokens_revoked: %v, want one with %d", action, got, want)
	}
}

// accountChanges are what an administrator does to an account that ends its
// API tokens.
var accountChanges = map[string]struct {
	action string
	apply  func(t *testing.T, as *apptest.Client, id string)
}{
	"disabled": {"user.update", func(t *testing.T, as *apptest.Client, id string) {
		updateUser(t, as, id, http.StatusOK, map[string]any{"disabled": true})
	}},
	"a new password": {"user.update", func(t *testing.T, as *apptest.Client, id string) {
		updateUser(t, as, id, http.StatusOK, map[string]any{"password": "another-long-password-2"})
	}},
	"two-factor reset": {"user.reset_two_factor", func(t *testing.T, as *apptest.Client, id string) {
		resetTwoFactor(t, as, id, http.StatusNoContent)
	}},
}

func TestAccountChangeEndsAPITokens(t *testing.T) {
	for name, c := range accountChanges {
		t.Run(name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			eve := newAccount(t, admin, "eve", "editor")
			browser := s.SignIn("eve", accountPassword)
			first, second, revoked := issueToken(t, browser, "first"), issueToken(t, browser, "second"), issueToken(t, browser, "revoked before")
			browser.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+revoked.ID, nil, nil)
			other := issueToken(t, admin, "of another account")
			answers(t, s, first, http.StatusOK)

			seq := lastSeq(t, s)
			c.apply(t, admin, eve.ID)
			tokensEnded(t, s, seq, c.action, 2)
			answers(t, s, first, http.StatusUnauthorized)
			answers(t, s, second, http.StatusUnauthorized)
			answers(t, s, other, http.StatusOK)

			updateUser(t, admin, eve.ID, http.StatusOK, map[string]any{"disabled": false})
			answers(t, s, first, http.StatusUnauthorized)
			answers(t, s, second, http.StatusUnauthorized)
		})
	}
}

func TestAPITokensStay(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	eve := newAccount(t, admin, "eve", "editor")
	browser := s.SignIn("eve", accountPassword)
	tok := issueToken(t, browser, "ci")

	t.Run("name and roles", func(t *testing.T) {
		seq := lastSeq(t, s)
		updateUser(t, admin, eve.ID, http.StatusOK, map[string]any{"username": "eva", "display_name": "Eva", "roles": []string{"viewer"}})
		tokensEnded(t, s, seq, "user.update", 0)
		answers(t, s, tok, http.StatusOK)
	})
	t.Run("own password", func(t *testing.T) {
		browser.Want(http.StatusOK, "POST", "/api/v1/auth/password",
			map[string]any{"current_password": accountPassword, "new_password": "another-long-password-2"}, nil)
		answers(t, s, tok, http.StatusOK)
	})
	t.Run("refused", func(t *testing.T) {
		admin.Want(http.StatusPreconditionFailed, "PUT", "/api/v1/users/"+eve.ID,
			map[string]any{"username": "eva", "roles": []string{"viewer"}, "disabled": true}, nil, http.Header{"If-Match": {`"old"`}})
		var me struct {
			User struct{ ID string }
		}
		admin.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me)
		own := issueToken(t, admin, "own")
		// The last enabled administrator stays one.
		updateUser(t, admin, me.User.ID, http.StatusConflict, map[string]any{"disabled": true})
		answers(t, s, own, http.StatusOK)
		answers(t, s, tok, http.StatusOK)
	})
	t.Run("rolled back", func(t *testing.T) {
		exec := func(query string) {
			t.Helper()
			if err := s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
				_, err := tx.ExecContext(t.Context(), query)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		// The audit entry is the last write of a change.
		exec(`CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no'); END`)
		defer exec(`DROP TRIGGER no_audit`)
		updateUser(t, admin, eve.ID, http.StatusInternalServerError, map[string]any{"disabled": true})
		updateUser(t, admin, eve.ID, http.StatusInternalServerError, map[string]any{"password": "a-third-long-password-3"})
		resetTwoFactor(t, admin, eve.ID, http.StatusInternalServerError)
		answers(t, s, tok, http.StatusOK)
	})
}

// Enabling an account revokes every API token it has.
func TestEnablingEndsAPITokens(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	eve := newAccount(t, admin, "eve", "editor")
	tok := issueToken(t, s.SignIn("eve", accountPassword), "ci")
	if err := s.Store.DB.Tx(t.Context(), "test", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE users SET disabled = 1 WHERE id = ?`, eve.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	answers(t, s, tok, http.StatusUnauthorized)

	seq := lastSeq(t, s)
	updateUser(t, admin, eve.ID, http.StatusOK, map[string]any{"disabled": false})
	tokensEnded(t, s, seq, "user.update", 1)
	answers(t, s, tok, http.StatusUnauthorized)
}

// An administrator may use an API token of their own to change their own
// account: the change is stored and answered, and ends that token.
func TestAccountChangeWithAnOwnToken(t *testing.T) {
	for name, c := range accountChanges {
		t.Run(name, func(t *testing.T) {
			s := apptest.New(t)
			admin := s.Admin()
			newAccount(t, admin, "second", "admin") // one stays enabled
			var me struct {
				User struct{ ID string }
			}
			admin.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &me)
			own := issueToken(t, admin, "own")

			seq := lastSeq(t, s)
			c.apply(t, s.WithToken(own.Token), me.User.ID)
			tokensEnded(t, s, seq, c.action, 1)
			answers(t, s, own, http.StatusUnauthorized)
			if u := must(s.Users.Get(t.Context(), me.User.ID)); u.Disabled != (name == "disabled") {
				t.Errorf("disabled is %t", u.Disabled)
			}
		})
	}
}
