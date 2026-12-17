package app_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

type user struct {
	ID       string   `json:"id"`
	Username string   `json:"username"`
	Roles    []string `json:"roles"`
}

func newUser(name string, roles ...string) map[string]any {
	return map[string]any{"username": name, "roles": roles, "password": apptest.AdminPassword}
}

func TestAccessRules(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	s.Anonymous().Want(http.StatusUnauthorized, "GET", "/api/v1/users", nil, nil)
	s.Anonymous().Want(http.StatusUnauthorized, "GET", "/api/v1/changes", nil, nil)
	s.Anonymous().Want(http.StatusUnauthorized, "GET", "/metrics", nil, nil)
	s.Anonymous().Want(http.StatusOK, "GET", "/healthz", nil, nil)
	admin.WithoutCSRF().Want(http.StatusForbidden, "POST", "/api/v1/users", newUser("mallory", "admin"), nil)

	var v user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("Vera", "viewer"), &v)
	if v.Username != "vera" {
		t.Errorf("username stored as %q", v.Username)
	}
	viewer := s.SignIn("vera", apptest.AdminPassword)
	viewer.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	viewer.Want(http.StatusForbidden, "GET", "/api/v1/users", nil, nil)
	viewer.Want(http.StatusForbidden, "GET", "/api/v1/audit-events", nil, nil)
	viewer.Want(http.StatusForbidden, "GET", "/metrics", nil, nil)
}

func TestUpdateNeedsCurrentVersion(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var u user
	etag := admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &u).Get("ETag")
	path, change := "/api/v1/users/"+u.ID, map[string]any{"username": "bob", "roles": []string{"operator"}}
	admin.Want(http.StatusPreconditionRequired, "PUT", path, change, nil)
	admin.Want(http.StatusOK, "PUT", path, change, &u, http.Header{"If-Match": {etag}})
	if len(u.Roles) != 1 || u.Roles[0] != "operator" {
		t.Errorf("roles after the update: %v", u.Roles)
	}
	admin.Want(http.StatusPreconditionFailed, "PUT", path, change, nil, http.Header{"If-Match": {etag}})
}

func TestAPIToken(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var issued struct {
		Token string `json:"token"`
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/auth/tokens", map[string]any{
		"name": "ci", "permissions": []map[string]string{{"object": "tasks", "action": "read"}},
	}, &issued)
	c := s.WithToken(issued.Token)
	c.Want(http.StatusOK, "GET", "/api/v1/version", nil, nil)
	c.Want(http.StatusForbidden, "GET", "/api/v1/users", nil, nil) // the owner may, the token may not
	s.WithToken(issued.Token+"x").Want(http.StatusUnauthorized, "GET", "/api/v1/version", nil, nil)
}

func TestAuditPagesCoverEveryEventOnce(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	for i := range 7 {
		admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser(fmt.Sprintf("user%d", i), "viewer"), nil)
	}
	type page struct {
		Items []struct {
			Seq    int64  `json:"seq"`
			Action string `json:"action"`
			Actor  struct {
				Name string `json:"name"`
			} `json:"actor"`
		} `json:"items"`
		Next string `json:"next_cursor"`
	}
	var all page
	admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=200", nil, &all)
	if n := len(all.Items); n < 8 || all.Items[0].Action != "user.create" || all.Items[0].Actor.Name != apptest.AdminName {
		t.Fatalf("unexpected audit log: %+v", all.Items)
	}
	var got []int64
	for cursor := ""; ; {
		var p page
		admin.Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=2&cursor="+cursor, nil, &p)
		for _, e := range p.Items {
			got = append(got, e.Seq)
		}
		if cursor = p.Next; cursor == "" {
			break
		}
	}
	if len(got) != len(all.Items) {
		t.Fatalf("paging gave %v, the whole log has %d events", got, len(all.Items))
	}
	for i, e := range all.Items {
		if got[i] != e.Seq {
			t.Fatalf("paging gave %v, want %+v", got, all.Items)
		}
	}
	var res struct {
		OK bool `json:"ok"`
	}
	if admin.Want(http.StatusOK, "POST", "/api/v1/audit-events/verify", nil, &res); !res.OK {
		t.Error("the audit log does not verify")
	}
}

// readEvents sends the event names of a stream until it closes.
func readEvents(t *testing.T, c *apptest.Client) <-chan string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	res := c.Do(ctx, "GET", "/api/v1/changes?live=1", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("change stream: %s", res.Status)
	}
	out := make(chan string, 100)
	go func() {
		defer close(out)
		defer func() { _ = res.Body.Close() }()
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				out <- name
			}
		}
	}()
	return out
}

func TestChangeStream(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), nil)
	viewer := s.SignIn("vera", apptest.AdminPassword)
	seen, hidden := readEvents(t, admin), readEvents(t, viewer)
	for name, ch := range map[string]<-chan string{"admin": seen, "viewer": hidden} {
		if e := <-ch; e != "position" {
			t.Fatalf("%s: first event is %q", name, e)
		}
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), nil)
	if e := <-seen; e != "change" {
		t.Fatalf("got %q, want the change", e)
	}
	viewer.Want(http.StatusNoContent, "POST", "/api/v1/auth/logout", nil, nil)
	for e := range hidden { // a viewer may not see users, only the end
		if e != "end" {
			t.Errorf("the viewer received %q", e)
		}
	}
}
