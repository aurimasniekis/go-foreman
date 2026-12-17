// Package demo fills a new installation with example data, through the same
// services the API uses, so that the data is always valid.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"

	"github.com/aurimasniekis/go-foreman/internal/app"
	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/images"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// Password is the password of every demo user.
const Password = "foreman-demo-password"

// Users are the demo accounts besides the administrator.
//
//nolint:gochecknoglobals // read-only table
var Users = []struct {
	Username, Name string
	Role           rbac.Role
}{
	{"olivia", "Olivia Operator", identity.RoleOperator},
	{"eddie", "Eddie Editor", identity.RoleEditor},
	{"vera", "Vera Viewer", identity.RoleViewer},
}

// Seed adds the example data once. It reports whether it did.
func Seed(ctx context.Context, a *app.App) (bool, error) {
	ctx = app.System(ctx, "demo")
	if list, err := a.Images.List(ctx); err != nil || len(list) > 0 {
		return false, err
	}
	for _, u := range Users {
		_, err := a.Users.Create(ctx, identity.UserInput{Username: u.Username, DisplayName: u.Name, Roles: []rbac.Role{u.Role}, Password: Password})
		if err != nil && apperr.CodeOf(err) != apperr.CodeAlreadyExists {
			return false, fmt.Errorf("user %s: %w", u.Username, err)
		}
	}
	for _, in := range []images.Input{
		{Ref: "foreman-claude:dev", Name: "Claude Code", Description: "Reference image built with make image-claude: Claude Code, Git, curl, jq and ripgrep.", Default: true},
		{Ref: "registry.example.com/platform/foreman-claude-python:1", Name: "Claude Code with Python tools", Description: "A team image built FROM foreman-claude, kept in a private registry."},
	} {
		if _, err := a.Images.Create(ctx, in); err != nil {
			return false, fmt.Errorf("image %s: %w", in.Ref, err)
		}
	}
	// The demo's agent runs in the demo process and uses the image's Claude
	// Code: the demo downloads nothing.
	containers := settings.Default[settings.Containers]()
	containers.ClaudeCode = "image"
	if _, err := settings.Put(ctx, a.Store, containers, nil); err != nil {
		return false, err
	}
	if _, err := settings.Put(ctx, a.Store, settings.General{
		DefaultModel: "claude-opus-5-5",
		Instructions: "Write in plain English. Prefer small, verifiable steps.",
	}, nil); err != nil {
		return false, err
	}
	for _, t := range Tasks() {
		if _, err := a.Tasks.Create(ctx, t); err != nil {
			return false, fmt.Errorf("task %s: %w", t.Slug, errors.Join(err, fieldErrors(err)))
		}
	}
	return true, nil
}

func fieldErrors(err error) error {
	var e *apperr.Error
	if !errors.As(err, &e) {
		return nil
	}
	var all []error
	for _, f := range e.Fields {
		all = append(all, fmt.Errorf("%s: %s", f.Field, f.Message))
	}
	return errors.Join(all...)
}

func schema(s string) json.RawMessage { return json.RawMessage(s) }

// Tasks are the example tasks.
func Tasks() []task.Input {
	return []task.Input{
		{
			Slug: "parse-feed", Enabled: true, Note: "Example from the documentation",
			Spec: spec.Task{
				Name: "Parse feed", Icon: "rss", Labels: map[string]string{"team": "content"},
				Description: "Reads an RSS or Atom feed and writes a short report of the newest articles.",
				Prompt: "Read the feed at {{ input.feed_url }}.\n\nWrite `report.md` with the newest {{ input.limit }} articles: " +
					"title, link, date and a one-sentence summary each, newest first. Note articles that could not be read.",
				InputSchema: schema(`{"type":"object","required":["feed_url"],"additionalProperties":false,"properties":{
					"feed_url":{"type":"string","format":"uri","title":"Feed URL","description":"RSS or Atom feed"},
					"limit":{"type":"integer","title":"Articles","minimum":1,"maximum":100,"default":20}}}`),
				Container: spec.Container{CPUMillis: 2000, MemoryMB: 4096, DiskMB: 5120,
					Network: spec.Network{Policy: spec.NetworkAllowlist, Hosts: []string{"hnrss.org", "*.githubusercontent.com"}}},
				Tools:       spec.Tools{Builtin: []string{"Read", "Write", "Edit", "WebFetch", "Bash(curl *)", "Bash(python3 *)"}},
				Result:      spec.Result{Type: spec.ResultReport, Required: []string{"report.md"}, Description: "report.md with one section per article"},
				Limits:      spec.Limits{TimeoutSeconds: 900, TotalTokens: 100_000, CostUSD: "2"},
				Concurrency: spec.Concurrency{MaxRuns: 1, Overlap: spec.OverlapQueue},
				Retention:   spec.Retention{LogsDays: 30, ArtifactsDays: 90, WorkspaceDays: 7},
				// It remembers what it reported, so a later run can skip it.
				Persistence: spec.Persistence{Memory: true, Storage: true, StorageMB: 64},
			},
		},
		{
			Slug: "dependency-audit", Enabled: true,
			Spec: spec.Task{
				Name: "Dependency audit", Icon: "shield-check", Labels: map[string]string{"team": "platform"},
				Description: "Clones a repository and lists outdated or vulnerable dependencies as JSON.",
				Prompt: "Clone {{ input.repository }} (branch {{ input.branch }}) into /workspace.\n\n" +
					"Find every dependency manifest, list outdated packages and known vulnerabilities, and submit them as the JSON result.",
				InputSchema: schema(`{"type":"object","required":["repository"],"additionalProperties":false,"properties":{
					"repository":{"type":"string","format":"uri","title":"Repository","description":"HTTPS clone URL"},
					"branch":{"type":"string","title":"Branch","default":"main"}}}`),
				Container: spec.Container{Network: spec.Network{Policy: spec.NetworkAllowlist,
					Hosts: []string{"github.com", "*.github.com", "proxy.golang.org", "registry.npmjs.org", "pypi.org"}}},
				Tools: spec.Tools{Builtin: []string{"Read", "Glob", "Grep", "Bash(git *)", "Bash(go *)", "Bash(npm *)"}},
				Result: spec.Result{Type: spec.ResultJSON, Schema: schema(`{"type":"object","required":["findings"],"properties":{
					"findings":{"type":"array","items":{"type":"object","required":["package","severity"],"properties":{
						"package":{"type":"string"},"current":{"type":"string"},"latest":{"type":"string"},
						"severity":{"enum":["info","low","medium","high","critical"]},"advisory":{"type":"string"}}}}}}`)},
				Limits:      spec.Limits{TimeoutSeconds: 1800, TotalTokens: 400_000, CostUSD: "5"},
				Concurrency: spec.Concurrency{MaxRuns: 2, Overlap: spec.OverlapParallel},
			},
		},
		{
			Slug: "changelog", Enabled: true,
			Spec: spec.Task{
				Name: "Release notes", Icon: "file-text", Labels: map[string]string{"team": "platform"},
				Description: "Writes release notes from the commits between two tags.",
				Prompt: "Clone {{ input.repository }} and write release notes for the commits between {{ input.from }} and {{ input.to }}.\n\n" +
					"Group them under Features, Fixes and Other. Submit the notes as the Markdown result.",
				InputSchema: schema(`{"type":"object","required":["repository","from","to"],"additionalProperties":false,"properties":{
					"repository":{"type":"string","format":"uri"},"from":{"type":"string","title":"From tag"},"to":{"type":"string","title":"To tag"}}}`),
				Container: spec.Container{Network: spec.Network{Policy: spec.NetworkAllowlist, Hosts: []string{"github.com"}}},
				Tools:     spec.Tools{Builtin: []string{"Read", "Bash(git *)"}},
				Result:    spec.Result{Type: spec.ResultMarkdown},
				Limits:    spec.Limits{TimeoutSeconds: 600, TotalTokens: 150_000},
			},
		},
		{
			Slug: "nightly-cleanup", Enabled: false,
			Spec: spec.Task{
				Name: "Nightly cleanup", Icon: "broom",
				Description: "Disabled example: a task without input or result that only reports failures.",
				Prompt:      "List the files in /workspace older than seven days and explain what would be removed. Do not remove anything.",
				Tools:       spec.Tools{Builtin: []string{"Bash(find *)", "Bash(ls *)"}},
				Result:      spec.Result{Type: spec.ResultNone},
				Limits:      spec.Limits{TimeoutSeconds: 300, MaxTurns: 10},
				Concurrency: spec.Concurrency{Overlap: spec.OverlapSkip},
			},
		},
	}
}
