package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-foreman/internal/claude"
	"github.com/aurimasniekis/go-foreman/internal/egress"
	"github.com/aurimasniekis/go-foreman/internal/money"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/schema"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/template"
)

const maxPrompt = 256 << 10

//nolint:gochecknoglobals // compiled once
var (
	envRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	labelRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._/-]{0,62}[A-Za-z0-9])?$`)
	imageRE = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9._:/@-]{0,254}$`)
	// reserved variables would break or weaken the runtime's configuration.
	reservedEnv = regexp.MustCompile(`(?i)^(FOREMAN_.*|ANTHROPIC_.*|CLAUDE_.*|HOME|PATH|LD_.*|(HTTPS?|ALL|NO)_PROXY|NODE_OPTIONS|NODE_EXTRA_CA_CERTS|DISABLE_AUTOUPDATER)$`)
)

func exists(ctx context.Context, q Querier, query string, args ...any) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT EXISTS (`+query+`)`, args...).Scan(&n)
	return n == 1, err
}

// CheckLabels checks keys and values of labels.
func CheckLabels(v *apperr.Validation, field string, labels map[string]string) {
	v.Check(len(labels) <= 50, field, "at most 50 labels are possible")
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		v.Check(labelRE.MatchString(k), field, "%q is not a label name", k)
		v.Check(len(labels[k]) <= 200, field, "the value of %s is too long", k)
	}
}

// validate collects what is wrong with a specification into v. Its error is
// for failures of Foreman itself.
func validate(ctx context.Context, q Querier, t *spec.Task, v *apperr.Validation) error {
	t.Name = strings.TrimSpace(t.Name)
	v.Check(t.Name != "", "spec.name", "is required")
	v.Check(strings.TrimSpace(t.Prompt) != "", "spec.prompt", "is required")
	v.Check(len(t.Prompt) <= maxPrompt, "spec.prompt", "must be at most 256 KB")
	v.Check(len(t.Instructions) <= maxPrompt, "spec.instructions", "must be at most 256 KB")
	CheckLabels(v, "spec.labels", t.Labels)
	validateInput(t, v)
	validateResult(t.Result, v)
	v.Check(utf8.RuneCountInString(t.Runtime.Model) <= spec.MaxModelName, "spec.runtime.model", "must be at most %d characters", spec.MaxModelName)
	if t.Runtime.Name == "" {
		t.Runtime.Name = spec.RuntimeClaudeCode
	}
	if t.Runtime.Name != spec.RuntimeClaudeCode {
		v.Add("spec.runtime.name", "only %s is available", spec.RuntimeClaudeCode)
	} else if err := (&claude.Runtime{}).Validate(spec.Run{Tools: t.Tools}); err != nil {
		v.Add("spec.tools.builtin", "%s", err.Error())
	}
	if c := t.Limits.CostUSD; c != "" && c != "-1" {
		if _, err := money.Parse(c); err != nil {
			v.Add("spec.limits.cost_usd", "%s", err.Error())
		}
	}
	switch t.Concurrency.Overlap {
	case spec.OverlapSkip, spec.OverlapReplace, spec.OverlapParallel, spec.OverlapQueue, "":
	default:
		v.Add("spec.concurrency.overlap", "unknown policy %q", t.Concurrency.Overlap)
	}
	if err := validateContainer(ctx, q, t.Container, v); err != nil {
		return err
	}
	if err := validatePersistence(ctx, q, t, v); err != nil {
		return err
	}
	return validateReferences(ctx, q, t, v)
}

// validatePersistence checks what a task keeps between runs. Kept state
// has one writer at a time, so such a task runs one run at a time.
func validatePersistence(ctx context.Context, q Querier, t *spec.Task, v *apperr.Validation) error {
	p := t.Persistence
	switch p.Save {
	case "", spec.SaveSuccess, spec.SaveAlways:
	default:
		v.Add("spec.persistence.save", "unknown policy %q; use success or always", p.Save)
	}
	if p.StorageMB != 0 {
		v.Check(p.Storage, "spec.persistence.storage_mb", "only applies with storage")
		v.Check(p.StorageMB >= 1 && p.StorageMB <= spec.StorageMaxMB, "spec.persistence.storage_mb", "must be between 1 and %d", spec.StorageMaxMB)
		policy, err := settings.Get[settings.Containers](ctx, q)
		if err != nil {
			return err
		}
		if m := policy.Maximum.DiskMB; m > 0 {
			v.Check(p.StorageMB <= m, "spec.persistence.storage_mb", "may be at most the containers' disk limit of %d MB", m)
		}
	}
	if !p.Enabled() {
		v.Check(p.Save == "", "spec.persistence.save", "only applies with memory or storage")
		return nil
	}
	v.Check(t.Concurrency.Overlap != spec.OverlapParallel, "spec.concurrency.overlap",
		"a task that keeps memory or storage runs one run at a time; use queue, skip or replace")
	v.Check(t.Concurrency.MaxRuns <= 1, "spec.concurrency.max_runs", "a task that keeps memory or storage runs one run at a time")
	return nil
}

func validateInput(t *spec.Task, v *apperr.Validation) {
	if string(t.InputSchema) == "null" {
		t.InputSchema = nil
	}
	var names []string
	if len(t.InputSchema) > 0 {
		s, err := schema.CompileObject(t.InputSchema)
		if err != nil {
			v.Add("spec.input_schema", "%s", err.Error())
			return
		}
		// Placeholders must name declared fields, even when the schema allows
		// others: a typo would otherwise render as nothing.
		names, _ = s.Properties()
	}
	for field, text := range map[string]string{"spec.prompt": t.Prompt, "spec.instructions": t.Instructions} {
		vars, err := template.Vars(text)
		if err != nil {
			v.Add(field, "%s", err.Error())
			continue
		}
		for _, p := range vars {
			root, rest, _ := strings.Cut(p, ".")
			first, _, _ := strings.Cut(rest, ".")
			switch {
			case root == "input" && (first == "" || slices.Contains(names, first)):
			case root == "input":
				v.Add(field, "{{ %s }} is not declared in the input schema", p)
			case !slices.Contains(knownVars, p):
				v.Add(field, "{{ %s }} is unknown; available are input.* and %s", p, strings.Join(knownVars, ", "))
			}
		}
	}
}

func validateResult(r spec.Result, v *apperr.Validation) {
	switch r.Type {
	case "", spec.ResultNone, spec.ResultText, spec.ResultMarkdown, spec.ResultFile, spec.ResultFiles, spec.ResultReport:
		v.Check(len(r.Schema) == 0 || string(r.Schema) == "null", "spec.result.schema", "only a JSON result has a schema")
	case spec.ResultJSON:
		if len(r.Schema) > 0 && string(r.Schema) != "null" {
			if _, err := schema.Compile(r.Schema); err != nil {
				v.Add("spec.result.schema", "%s", err.Error())
			}
		}
	default:
		v.Add("spec.result.type", "unknown type %q", r.Type)
	}
	for _, name := range r.Required {
		if _, err := runner.CleanName(name); err != nil {
			v.Add("spec.result.required", "%s", err.Error())
		}
	}
	v.Check(len(r.Required) == 0 || r.Type == spec.ResultFile || r.Type == spec.ResultFiles || r.Type == spec.ResultReport,
		"spec.result.required", "only file and report results have required files")
}

func validateContainer(ctx context.Context, q Querier, c spec.Container, v *apperr.Validation) error {
	policy, err := settings.Get[settings.Containers](ctx, q)
	if err != nil {
		return err
	}
	if c.Image != "" {
		if err := checkImage(ctx, q, policy, c.Image); err != nil {
			if apperr.CodeOf(err) != apperr.CodeInvalid {
				return err
			}
			v.Add("spec.container.image", "%s", err.Error())
		}
	}
	for _, k := range slices.Sorted(maps.Keys(c.Env)) {
		switch {
		case !envRE.MatchString(k):
			v.Add("spec.container.env", "%q is not a variable name", k)
		case reservedEnv.MatchString(k):
			v.Add("spec.container.env", "%s is set by Foreman", k)
		}
	}
	for _, f := range []struct {
		name          string
		got, min, max int64
	}{
		{"cpu_millis", c.CPUMillis, 100, policy.Maximum.CPUMillis}, {"memory_mb", c.MemoryMB, 256, policy.Maximum.MemoryMB},
		{"disk_mb", c.DiskMB, 64, policy.Maximum.DiskMB}, {"tmp_mb", c.TmpMB, 16, 0}, {"pids", c.PIDs, 32, 0},
	} {
		v.Check(f.got == 0 || f.got >= f.min, "spec.container."+f.name, "must be at least %d", f.min)
		v.Check(f.max == 0 || f.got <= f.max, "spec.container."+f.name, "may be at most %d", f.max)
	}
	for _, h := range c.Network.Hosts {
		if err := egress.CheckHost(h); err != nil {
			v.Add("spec.container.network.hosts", "%s", err.Error())
		}
	}
	v.Check(len(c.Network.Hosts) == 0 || c.Network.Policy == spec.NetworkAllowlist, "spec.container.network.hosts", "hosts need the allowlist policy")
	v.Check(c.Network.Policy != spec.NetworkFull || policy.AllowFull, "spec.container.network.policy", "full network access is turned off in the settings")
	return nil
}

// checkImage applies the image policy. A refusal has CodeInvalid.
func checkImage(ctx context.Context, q Querier, policy settings.Containers, ref string) error {
	if !imageRE.MatchString(ref) {
		return apperr.New(apperr.CodeInvalid, "%q is not an image name", ref)
	}
	listed, err := exists(ctx, q, `SELECT 1 FROM images WHERE ref = ?`, ref)
	if err != nil || listed {
		return err
	}
	switch policy.ImagePolicy {
	case settings.ImagesAny:
		return nil
	case settings.ImagesRegistries:
		for _, p := range policy.Registries {
			if strings.HasPrefix(ref, p) {
				return nil
			}
		}
		return apperr.New(apperr.CodeInvalid, "%s is neither an approved image nor from an approved registry", ref)
	}
	return apperr.New(apperr.CodeInvalid, "%s is not an approved image", ref)
}

func validateReferences(ctx context.Context, q Querier, t *spec.Task, v *apperr.Validation) error {
	check := func(field, what, query, id string) error {
		ok, err := exists(ctx, q, query, id)
		if err == nil && !ok {
			v.Add(field, "there is no %s %q", what, id)
		}
		return err
	}
	if t.Runtime.Pool != "" && t.Runtime.Credential != "" {
		v.Add("spec.runtime.credential", "choose a pool or a credential, not both")
	}
	if t.Runtime.Pool != "" {
		if err := check("spec.runtime.pool", "pool", `SELECT 1 FROM pools WHERE id = ?`, t.Runtime.Pool); err != nil {
			return err
		}
	}
	if t.Runtime.Credential != "" {
		if err := check("spec.runtime.credential", "credential", `SELECT 1 FROM credentials WHERE id = ?`, t.Runtime.Credential); err != nil {
			return err
		}
	}
	for _, id := range t.Placement.Agents {
		if err := check("spec.placement.agents", "execution agent", `SELECT 1 FROM agents WHERE id = ?`, id); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for i, g := range t.Tools.MCP {
		field := fmt.Sprintf("spec.tools.mcp.%d", i)
		v.Check(!seen[g.Server], field, "%s is listed twice", g.Server)
		seen[g.Server] = true
		var raw string
		err := q.QueryRowContext(ctx, `SELECT tools FROM mcp_servers WHERE slug = ?`, g.Server).Scan(&raw)
		if err == sql.ErrNoRows { //nolint:errorlint // Scan returns it bare
			v.Add(field, "there is no MCP server %q", g.Server)
			continue
		}
		if err != nil {
			return err
		}
		var tools []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(raw), &tools); err != nil {
			return err
		}
		v.Check(len(g.Tools) > 0, field, "allow at least one tool of %s", g.Server)
		for _, name := range g.Tools {
			// Servers that were never reached have no list to check against.
			known := len(tools) == 0
			for _, k := range tools {
				known = known || k.Name == name
			}
			v.Check(known && name == filepath.Base(name) && !strings.ContainsAny(name, "*()"), field, "%s has no tool %q", g.Server, name)
		}
	}
	return nil
}
