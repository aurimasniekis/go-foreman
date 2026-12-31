package task_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"

	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/storetest"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

func setup(t *testing.T) (context.Context, *store.Store, *task.Service) {
	t.Helper()
	st := storetest.Open(t)
	if _, err := st.Write().Exec(`INSERT INTO images (id, ref, name, is_default, created_at, updated_at) VALUES ('img_1', 'foreman-claude:dev', 'Claude', 1, 1, 1);
		INSERT INTO mcp_servers (id, slug, name, url, tools, created_at, updated_at) VALUES ('mcp_1', 'feeds', 'Feeds', 'https://x', '[{"name":"fetch_feed"}]', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	return store.WithActor(t.Context(), audit.Actor{Kind: audit.KindUser, ID: "usr_1", Name: "ada"}), st, task.New(st)
}

func feed() spec.Task {
	return spec.Task{
		Name: "Parse feed", Prompt: "Read {{ input.feed_url }}, at most {{ input.limit }} articles.",
		InputSchema: json.RawMessage(`{"type":"object","required":["feed_url"],"additionalProperties":false,"properties":{"feed_url":{"type":"string","format":"uri"},"limit":{"type":"integer","default":20}}}`),
		Tools:       spec.Tools{Builtin: []string{"Bash(git *)", "Read"}, MCP: []spec.MCPGrant{{Server: "feeds", Tools: []string{"fetch_feed"}}}},
		Result:      spec.Result{Type: spec.ResultReport, Required: []string{"report.md"}},
		Limits:      spec.Limits{TotalTokens: 100_000, CostUSD: "2", MaxTurns: -1},
		Retention:   spec.Retention{WorkspaceDays: -1},
	}
}

func TestRevisions(t *testing.T) {
	ctx, _, s := setup(t)
	a, err := s.Create(ctx, task.Input{Slug: "parse-feed", Enabled: true, Spec: feed()})
	if err != nil {
		t.Fatal(err)
	}
	if a.Revision != 1 || a.CreatedBy != "ada" || !a.Enabled {
		t.Errorf("%+v", a)
	}
	if _, err := s.Create(ctx, task.Input{Slug: "parse-feed", Spec: feed()}); apperr.CodeOf(err) != apperr.CodeAlreadyExists {
		t.Errorf("second task with the slug: %v", err)
	}
	in := task.Input{Slug: "parse-feed", Enabled: false, Spec: feed()}
	if b, err := s.Update(ctx, "parse-feed", in, nil); err != nil || b.Revision != 1 || b.Enabled {
		t.Errorf("disabling made revision %d, %v", b.Revision, err)
	}
	in.Spec.Prompt, in.Note = "Do nothing.", "simpler"
	if b, err := s.Update(ctx, a.ID, in, nil); err != nil || b.Revision != 2 || b.Spec.Prompt != "Do nothing." {
		t.Errorf("%+v, %v", b, err)
	}
	old, err := s.Revision(ctx, "parse-feed", 1)
	if err != nil || !strings.Contains(old.Spec.Prompt, "feed_url") {
		t.Errorf("%+v, %v", old, err)
	}
	if list, err := s.Revisions(ctx, "parse-feed"); err != nil || len(list) != 2 || list[0].Note != "simpler" {
		t.Errorf("%+v, %v", list, err)
	}
	if err := s.Delete(ctx, "parse-feed"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, task.Input{Slug: "parse-feed", Spec: feed()}); err != nil {
		t.Errorf("the slug is not free after deleting: %v", err)
	}
}

func TestValidation(t *testing.T) {
	ctx, _, s := setup(t)
	for field, change := range map[string]func(*spec.Task){
		"spec.name":                     func(t *spec.Task) { t.Name = " " },
		"spec.prompt":                   func(t *spec.Task) { t.Prompt = "{{ input.other }}" },
		"spec.instructions":             func(t *spec.Task) { t.Instructions = "{{ env.HOME }}" },
		"spec.input_schema":             func(t *spec.Task) { t.InputSchema = json.RawMessage(`{"type":"array"}`) },
		"spec.tools.builtin":            func(t *spec.Task) { t.Tools.Builtin = []string{"AskUserQuestion"} },
		"spec.tools.mcp.0":              func(t *spec.Task) { t.Tools.MCP[0].Tools = []string{"drop_table"} },
		"spec.container.image":          func(t *spec.Task) { t.Container.Image = "evil:latest" },
		"spec.container.env":            func(t *spec.Task) { t.Container.Env = map[string]string{"ANTHROPIC_BASE_URL": "x"} },
		"spec.container.network.policy": func(t *spec.Task) { t.Container.Network.Policy = spec.NetworkFull },
		"spec.container.network.hosts":  func(t *spec.Task) { t.Container.Network.Hosts = []string{"a.b"} },
		"spec.container.memory_mb":      func(t *spec.Task) { t.Container.MemoryMB = 10 },
		"spec.result.required":          func(t *spec.Task) { t.Result.Required = []string{"../x"} },
		"spec.result.schema":            func(t *spec.Task) { t.Result.Schema = json.RawMessage(`{}`) },
		"spec.limits.cost_usd":          func(t *spec.Task) { t.Limits.CostUSD = "lots" },
		"spec.runtime.pool":             func(t *spec.Task) { t.Runtime.Pool = "pol_x" },
		"spec.runtime.model":            func(t *spec.Task) { t.Runtime.Model = strings.Repeat("m", spec.MaxModelName+1) },
		"spec.placement.agents":         func(t *spec.Task) { t.Placement.Agents = []string{"agt_x"} },
	} {
		spc := feed()
		change(&spc)
		_, err := s.Create(ctx, task.Input{Slug: "x", Spec: spc})
		var e *apperr.Error
		if apperr.CodeOf(err) != apperr.CodeInvalid || !asError(err, &e) || !hasField(e, field) {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestResolve(t *testing.T) {
	ctx, st, s := setup(t)
	a, err := s.Create(ctx, task.Input{Slug: "parse-feed", Enabled: true, Spec: feed()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Put(ctx, st, settings.General{DefaultModel: "claude-sonnet-5-5", Instructions: "Write in English."}, nil); err != nil {
		t.Fatal(err)
	}
	meta := task.RunMeta{ID: "run_1", Number: 11, TriggerKind: "manual"}
	run, policy, err := task.Resolve(ctx, st.Read(), a, json.RawMessage(`{"feed_url":"https://example.com/feed"}`), meta)
	if err != nil {
		t.Fatal(err)
	}
	if run.Name() != "parse-feed/11" || run.Prompt != "Read https://example.com/feed, at most 20 articles." ||
		run.Runtime.Model != "claude-sonnet-5-5" || run.Container.Image != "foreman-claude:dev" || run.Container.CPUMillis != 2000 ||
		run.Limits.TimeoutSeconds != 1800 || run.Limits.MaxTurns != 0 || run.Limits.CostUSD != "2" {
		t.Errorf("%+v", run)
	}
	if policy.Retention.WorkspaceDays != -1 || policy.Retention.LogsDays != 30 || policy.Concurrency.Limit() != 1 || policy.Retry.MaxAttempts != 3 {
		t.Errorf("%+v", policy)
	}
	for _, want := range []string{"parse-feed/11", "run_1", "/foreman/input.json", "report.md", "fetch_feed", "Write in English.", "report_failure", "Nobody can answer", "100000 tokens"} {
		if !strings.Contains(run.Harness, want) {
			t.Errorf("the harness does not mention %q", want)
		}
	}
	if _, _, err := task.Resolve(ctx, st.Read(), a, json.RawMessage(`{"limit":"x"}`), meta); apperr.CodeOf(err) != apperr.CodeInvalid {
		t.Errorf("wrong input: %v", err)
	}
}

func asError(err error, e **apperr.Error) bool { return errors.As(err, e) }

func hasField(e *apperr.Error, field string) bool {
	for _, f := range e.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}
