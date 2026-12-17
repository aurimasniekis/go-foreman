// Command oidcidp runs an OpenID Connect provider for the web end-to-end
// tests (web/e2e). It is the go-x oidctest IDP on a loopback port: its
// authorization endpoint signs the configured user in at once, with no
// page. It prints one JSON line to stdout,
//
//	{"issuer":"http://127.0.0.1:PORT","client_id":"...","client_secret":"..."}
//
// and serves until it is stopped. Every ID token carries the claims given
// by the flags (or the OIDCIDP_* variables named in their help).
//
// It is for tests only: no release builds it.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
)

// tb is the part of testing.TB that oidctest needs: a failure ends the
// program, and cleanups run when it stops.
type tb struct {
	mu       sync.Mutex
	cleanups []func()
}

func (t *tb) Fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "oidcidp: "+format+"\n", args...)
	t.cleanup()
	os.Exit(1)
}

func (t *tb) Cleanup(fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cleanups = append(t.cleanups, fn)
}

func (t *tb) cleanup() {
	t.mu.Lock()
	fns := t.cleanups
	t.cleanups = nil
	t.mu.Unlock()
	for i := len(fns) - 1; i >= 0; i-- {
		fns[i]()
	}
}

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

func main() {
	sub := flag.String("sub", env("OIDCIDP_SUB", "user-1"), "subject of the signed-in user (OIDCIDP_SUB)")
	email := flag.String("email", env("OIDCIDP_EMAIL", "user@example.com"), "e-mail address (OIDCIDP_EMAIL)")
	verified := flag.String("email-verified", env("OIDCIDP_EMAIL_VERIFIED", "true"), "whether the address is verified (OIDCIDP_EMAIL_VERIFIED)")
	username := flag.String("preferred-username", env("OIDCIDP_PREFERRED_USERNAME", ""), "preferred_username, left out when empty (OIDCIDP_PREFERRED_USERNAME)")
	name := flag.String("name", env("OIDCIDP_NAME", "Test User"), "display name (OIDCIDP_NAME)")
	clientID := flag.String("client-id", env("OIDCIDP_CLIENT_ID", "test-client"), "client ID the provider accepts (OIDCIDP_CLIENT_ID)")
	secret := flag.String("client-secret", env("OIDCIDP_CLIENT_SECRET", "test-secret"), "client secret the provider accepts (OIDCIDP_CLIENT_SECRET)")
	flag.Parse()
	ev, err := strconv.ParseBool(*verified)
	if err != nil {
		fmt.Fprintf(os.Stderr, "oidcidp: -email-verified: %v\n", err)
		os.Exit(2)
	}

	t := &tb{}
	idp := oidctest.New(t, oidctest.WithClient(*clientID, *secret))
	idp.ModifyClaims(func(c map[string]any) {
		c["sub"], c["email"], c["email_verified"], c["name"] = *sub, *email, ev, *name
		if *username != "" {
			c["preferred_username"] = *username
		}
	})

	line, err := json.Marshal(map[string]string{"issuer": idp.Issuer(), "client_id": idp.ClientID(), "client_secret": idp.ClientSecret()})
	if err != nil {
		t.Fatalf("%v", err)
	}
	fmt.Println(string(line))

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	t.cleanup()
}
