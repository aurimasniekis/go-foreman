package task

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-foreman/internal/schema"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/template"
)

// RunMeta is what a run's templates may use besides its input.
type RunMeta struct {
	ID          string
	Number      int64
	TriggerKind string
	TriggerName string
}

// knownVars are the placeholders besides input.*.
//
//nolint:gochecknoglobals // read-only table
var knownVars = []string{"run.id", "run.name", "run.number", "task.id", "task.slug", "task.name", "trigger.kind", "trigger.name"}

// CheckInput validates an input against a task's schema and fills in its
// defaults. The error names the fields.
func CheckInput(t spec.Task, raw json.RawMessage) (json.RawMessage, map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	s := schema.Empty()
	if len(t.InputSchema) > 0 {
		var err error
		if s, err = schema.CompileObject(t.InputSchema); err != nil {
			return nil, nil, err
		}
	}
	val, err := s.Check(raw)
	var wrong *schema.Error
	if errors.As(err, &wrong) {
		var v apperr.Validation
		for _, p := range wrong.Problems {
			v.Add(strings.TrimSuffix("input."+p.Path, "."), "%s", p.Message)
		}
		return nil, nil, v.Err()
	}
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(val)
	obj, _ := val.(map[string]any)
	return out, obj, err
}

// Resolve makes the complete configuration of one run: defaults are filled
// in, limits checked against today's policy, and templates rendered.
func Resolve(ctx context.Context, q Querier, t Task, input json.RawMessage, meta RunMeta) (spec.Run, spec.Policy, error) {
	fail := func(err error) (spec.Run, spec.Policy, error) { return spec.Run{}, spec.Policy{}, err }
	general, err := settings.Get[settings.General](ctx, q)
	if err != nil {
		return fail(err)
	}
	containers, err := settings.Get[settings.Containers](ctx, q)
	if err != nil {
		return fail(err)
	}
	defaults, err := settings.Get[settings.Runs](ctx, q)
	if err != nil {
		return fail(err)
	}
	keep, err := settings.Get[settings.Retention](ctx, q)
	if err != nil {
		return fail(err)
	}
	checked, values, err := CheckInput(t.Spec, input)
	if err != nil {
		return fail(err)
	}

	s := t.Spec
	run := spec.Run{
		RunID: meta.ID, TaskID: t.ID, TaskSlug: t.Slug, TaskName: s.Name, Number: meta.Number, Revision: t.Revision,
		Input: checked, Runtime: s.Runtime.Runtime, Tools: s.Tools, Result: s.Result,
		Limits: limits(s.Limits, defaults.Limits), Container: container(s.Container, containers.Defaults),
	}
	run.Runtime.Model = cmp.Or(run.Runtime.Model, general.DefaultModel)
	run.Result.Type = cmp.Or(run.Result.Type, spec.ResultNone)
	run.Result.MaxBytes = cmp.Or(run.Result.MaxBytes, defaults.ResultMaxBytes)
	run.Result.MaxFiles = cmp.Or(run.Result.MaxFiles, defaults.ResultMaxFiles)
	if run.Container.Image == "" {
		err := q.QueryRowContext(ctx, `SELECT ref FROM images ORDER BY is_default DESC, created_at LIMIT 1`).Scan(&run.Container.Image)
		if errors.Is(err, sql.ErrNoRows) {
			return fail(apperr.New(apperr.CodeConflict, "the task names no image and no default image is configured"))
		}
		if err != nil {
			return fail(err)
		}
	}
	// The policy may have changed since the task was saved.
	if err := checkImage(ctx, q, containers, run.Container.Image); err != nil {
		return fail(err)
	}
	if p := s.Persistence; p.Enabled() {
		run.Persistence = spec.Persistence{Memory: p.Memory, Storage: p.Storage, Save: cmp.Or(p.Save, spec.SaveSuccess)}
		if p.Storage {
			run.Persistence.StorageMB = cmp.Or(p.StorageMB, spec.StorageDefaultMB)
			if m := containers.Maximum.DiskMB; m > 0 {
				run.Persistence.StorageMB = min(run.Persistence.StorageMB, m)
			}
		}
	}
	if run.Container.Network.Policy == spec.NetworkFull && !containers.AllowFull {
		return fail(apperr.New(apperr.CodeInvalid, "full network access is turned off in the settings"))
	}

	data := map[string]any{
		"input":   values,
		"run":     map[string]any{"id": meta.ID, "name": run.Name(), "number": meta.Number},
		"task":    map[string]any{"id": t.ID, "slug": t.Slug, "name": s.Name},
		"trigger": map[string]any{"kind": meta.TriggerKind, "name": meta.TriggerName},
	}
	run.Prompt = template.Render(s.Prompt, data)
	run.Harness = harness(run, general.Instructions, template.Render(s.Instructions, data))

	policy := spec.Policy{
		Pool: s.Runtime.Pool, Credential: s.Runtime.Credential, Placement: s.Placement, Concurrency: s.Concurrency,
		Retry: spec.Retry{
			MaxAttempts:    cmp.Or(s.Retry.MaxAttempts, defaults.Retry.MaxAttempts, 1),
			BackoffSeconds: cmp.Or(s.Retry.BackoffSeconds, defaults.Retry.BackoffSeconds),
		},
		Retention: spec.Retention{
			LogsDays: cmp.Or(s.Retention.LogsDays, keep.LogsDays), ArtifactsDays: cmp.Or(s.Retention.ArtifactsDays, keep.ArtifactsDays),
			WorkspaceDays: cmp.Or(s.Retention.WorkspaceDays, keep.WorkspaceDays), KeepWorkspace: s.Retention.KeepWorkspace || keep.KeepWorkspace,
		},
	}
	policy.Concurrency.Overlap = cmp.Or(policy.Concurrency.Overlap, spec.OverlapQueue)
	return run, policy, nil
}

func container(c, d spec.Container) spec.Container {
	c.Pull = cmp.Or(c.Pull, d.Pull, "missing")
	c.CPUMillis = cmp.Or(c.CPUMillis, d.CPUMillis)
	c.MemoryMB = cmp.Or(c.MemoryMB, d.MemoryMB)
	c.DiskMB = cmp.Or(c.DiskMB, d.DiskMB)
	c.TmpMB = cmp.Or(c.TmpMB, d.TmpMB)
	c.PIDs = cmp.Or(c.PIDs, d.PIDs)
	if c.Network.Policy == "" {
		c.Network = d.Network
	}
	env := maps.Clone(d.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, c.Env)
	c.Env = env
	return c
}

// bound picks the task's limit or the default; -1 means none.
func bound[T int | int64](task, def T) T {
	if v := cmp.Or(task, def); v > 0 {
		return v
	}
	return 0
}

func limits(l, d spec.Limits) spec.Limits {
	out := spec.Limits{
		TimeoutSeconds: cmp.Or(l.TimeoutSeconds, d.TimeoutSeconds),
		InputTokens:    bound(l.InputTokens, d.InputTokens), OutputTokens: bound(l.OutputTokens, d.OutputTokens), TotalTokens: bound(l.TotalTokens, d.TotalTokens),
		MaxTurns: bound(l.MaxTurns, d.MaxTurns), MCPCalls: bound(l.MCPCalls, d.MCPCalls), CostUSD: cmp.Or(l.CostUSD, d.CostUSD),
	}
	if out.CostUSD == "-1" {
		out.CostUSD = ""
	}
	return out
}
