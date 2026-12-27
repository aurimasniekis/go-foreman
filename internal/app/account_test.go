package app_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/otp"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

// send expects one status from a browser and decodes the answer into out.
func send(b *browser, status int, method, path string, body, out any) {
	b.t.Helper()
	res, raw := b.do(method, path, body)
	if res.StatusCode != status {
		b.t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, status, raw)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			b.t.Fatalf("%s %s: %v in %s", method, path, err, raw)
		}
	}
}

// A password, a code and a recovery code sign in, and an administrator's
// two-factor reset signs the user out everywhere.
func TestTwoFactorSignInAndReset(t *testing.T) {
	const password = "a-long-password-1"
	s := apptest.New(t)
	admin := s.Admin()
	var user struct {
		ID string `json:"id"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "eve", "roles": []string{"editor"}, "password": password}, &user)

	login := func() *browser {
		b := newBrowser(t, s.URL)
		b.me()
		send(b, http.StatusOK, "POST", "/api/v1/auth/login", map[string]string{"username": "eve", "password": password}, nil)
		b.me() // the CSRF token of the new session
		return b
	}
	reads := func(b *browser, status int) {
		t.Helper()
		send(b, status, "GET", "/api/v1/tasks", nil, nil)
	}

	first := login()
	reads(first, http.StatusOK)
	var enrollment struct {
		Secret string `json:"secret"`
	}
	send(first, http.StatusOK, "POST", "/api/v1/auth/2fa/enroll", nil, &enrollment)
	secret, err := otp.DecodeSecret(enrollment.Secret)
	if err != nil {
		t.Fatal(err)
	}
	var totp otp.TOTP
	step := totp.Step(time.Now())
	var confirmed struct {
		Codes []string `json:"recovery_codes"`
	}
	send(first, http.StatusOK, "POST", "/api/v1/auth/2fa/confirm", map[string]string{"code": totp.Code(secret, step)}, &confirmed)
	if len(confirmed.Codes) == 0 || !must(s.Users.Get(t.Context(), user.ID)).TwoFactorEnabled {
		t.Fatalf("two-factor is not on: %d recovery codes", len(confirmed.Codes))
	}
	first.me()

	// A code is used once, so this one is of the next time step.
	withCode := login()
	reads(withCode, http.StatusUnauthorized) // until the second factor
	send(withCode, http.StatusOK, "POST", "/api/v1/auth/login/2fa", map[string]string{"code": totp.Code(secret, step+1)}, nil)
	reads(withCode, http.StatusOK)

	withRecovery := login()
	send(withRecovery, http.StatusOK, "POST", "/api/v1/auth/login/2fa", map[string]string{"recovery_code": confirmed.Codes[0]}, nil)
	reads(withRecovery, http.StatusOK)

	admin.Want(http.StatusNoContent, "POST", "/api/v1/users/"+user.ID+"/reset-two-factor", nil, nil)
	for _, b := range []*browser{first, withCode, withRecovery} {
		reads(b, http.StatusUnauthorized)
	}
	if must(s.Users.Get(t.Context(), user.ID)).TwoFactorEnabled {
		t.Error("two-factor is still on")
	}
	var entries struct {
		Items []json.RawMessage `json:"items"`
	}
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?action=user.reset_two_factor", nil, &entries)
	if len(entries.Items) != 1 {
		t.Errorf("%d audit entries of the reset", len(entries.Items))
	}
	reads(login(), http.StatusOK)
}
