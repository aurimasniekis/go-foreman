package app_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
)

type apiTask struct {
	ID       string `json:"id"`
	Slug     string `json:"slug"`
	Enabled  bool   `json:"enabled"`
	Revision int64  `json:"revision"`
	Spec     struct {
		Name   string `json:"name"`
		Prompt string `json:"prompt"`
	} `json:"spec"`
}

func taskBody(slug, prompt string) map[string]any {
	return map[string]any{"slug": slug, "enabled": true, "spec": map[string]any{
		"name": "Parse feed", "prompt": prompt,
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{"feed_url": map[string]any{"type": "string"}}, "required": []string{"feed_url"}},
	}}
}

func TestTasks(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/images", map[string]any{"ref": "foreman-claude:dev", "name": "Claude"}, nil)

	var a apiTask
	etag := admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", taskBody("parse-feed", "Read {{ input.feed_url }}."), &a).Get("ETag")
	if a.Revision != 1 || a.Slug != "parse-feed" {
		t.Fatalf("%+v", a)
	}
	// Problems are reported per field.
	var problem struct {
		Errors []struct{ Field string } `json:"errors"`
	}
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks", taskBody("other", "Read {{ input.nope }}."), &problem)
	if len(problem.Errors) == 0 || !strings.Contains(problem.Errors[0].Field, "spec.prompt") {
		t.Errorf("problem: %+v", problem)
	}
	admin.Want(http.StatusConflict, "POST", "/api/v1/tasks", taskBody("parse-feed", "Again."), nil)

	admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed", nil, &a)
	admin.Want(http.StatusPreconditionRequired, "PUT", "/api/v1/tasks/parse-feed", taskBody("parse-feed", "Fetch {{ input.feed_url }}."), nil)
	etag = admin.Want(http.StatusOK, "PUT", "/api/v1/tasks/"+a.ID, taskBody("parse-feed", "Fetch {{ input.feed_url }}."), &a, http.Header{"If-Match": {etag}}).Get("ETag")
	if a.Revision != 2 {
		t.Errorf("revision %d after a change", a.Revision)
	}
	var revs struct{ Items []struct{ Revision int64 } }
	admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/revisions", nil, &revs)
	if len(revs.Items) != 2 || revs.Items[0].Revision != 2 {
		t.Errorf("%+v", revs)
	}
	admin.Want(http.StatusOK, "POST", "/api/v1/tasks/parse-feed/revisions/1/restore", nil, &a, http.Header{"If-Match": {etag}})
	if a.Revision != 3 || a.Spec.Prompt != "Read {{ input.feed_url }}." {
		t.Errorf("after restoring: %+v", a)
	}

	var preview struct {
		Prompt  string `json:"prompt"`
		Harness string `json:"harness"`
	}
	admin.Want(http.StatusOK, "POST", "/api/v1/tasks/preview", map[string]any{"slug": "parse-feed", "spec": taskBody("", "Read {{ input.feed_url }}.")["spec"], "input": map[string]any{"feed_url": "https://x.test/feed"}}, &preview)
	if preview.Prompt != "Read https://x.test/feed." || !strings.Contains(preview.Harness, "parse-feed/1") {
		t.Errorf("%+v", preview)
	}
	admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks/preview", map[string]any{"spec": taskBody("", "Read {{ input.feed_url }}.")["spec"], "input": map[string]any{}}, nil)

	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("vera", "viewer"), nil)
	viewer := s.SignIn("vera", apptest.AdminPassword)
	viewer.Want(http.StatusOK, "GET", "/api/v1/tasks", nil, nil)
	viewer.Want(http.StatusForbidden, "POST", "/api/v1/tasks", taskBody("mine", "x"), nil)
	viewer.Want(http.StatusForbidden, "PUT", "/api/v1/settings/general", map[string]any{}, nil)

	admin.Want(http.StatusNoContent, "DELETE", "/api/v1/tasks/parse-feed", nil, nil)
	admin.Want(http.StatusNotFound, "GET", "/api/v1/tasks/parse-feed", nil, nil)
}

func TestSettings(t *testing.T) {
	s := apptest.New(t)
	admin := s.Admin()
	var g struct {
		DefaultModel string `json:"default_model"`
	}
	etag := admin.Want(http.StatusOK, "GET", "/api/v1/settings/general", nil, &g).Get("ETag")
	admin.Want(http.StatusOK, "PUT", "/api/v1/settings/general", map[string]any{"default_model": "claude-opus-5-5", "max_runs": 4, "instructions": ""}, &g, http.Header{"If-Match": {etag}})
	if g.DefaultModel != "claude-opus-5-5" {
		t.Errorf("%+v", g)
	}
	admin.Want(http.StatusPreconditionFailed, "PUT", "/api/v1/settings/general", map[string]any{"default_model": "x", "max_runs": 0, "instructions": ""}, nil, http.Header{"If-Match": {etag}})
}
