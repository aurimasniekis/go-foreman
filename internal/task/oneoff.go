package task

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// One-off runs belong to a built-in task that migration 0008 stores as deleted
// and without a revision, so [Find] and every list leave it out. Each of its
// runs keeps the definition it was started from.
const (
	OneOffID   = "tsk_one_off"
	OneOffSlug = "one_off"
)

// oneOffName is the longest name taken from a prompt, in characters.
const oneOffName = 80

// nameFrom is the name of a one-off run that was given none: the first line of
// its prompt that has text.
func nameFrom(prompt string) string {
	for line := range strings.Lines(prompt) {
		if line = strings.TrimSpace(line); line != "" {
			if r := []rune(line); len(r) > oneOffName {
				line = strings.TrimSpace(string(r[:oneOffName]))
			}
			return line
		}
	}
	return "One-off run"
}

// NamedByPrompt reports whether the name of a one-off run's definition is a
// piece of its prompt, which must not go where the prompt may not.
func NamedByPrompt(t spec.Task) bool { return t.Name == nameFrom(t.Prompt) }

// CheckOneOff checks the definition of a one-off run and completes it: like a
// task's, and without what only makes sense between the runs of a task.
func CheckOneOff(ctx context.Context, q Querier, t *spec.Task) error {
	var v apperr.Validation
	if string(t.InputSchema) == "null" {
		t.InputSchema = nil
	}
	v.Check(len(t.InputSchema) == 0, "spec.input_schema", "a one-off run takes no input; write the values in the prompt")
	v.Check(t.Persistence == (spec.Persistence{}), "spec.persistence", "a one-off run keeps no memory or storage")
	v.Check(t.Concurrency == (spec.Concurrency{}), "spec.concurrency", "a one-off run has no other runs to wait for")
	v.Check(!t.Retention.KeepWorkspace, "spec.retention.keep_workspace", "a one-off run does not keep its workspace")
	v.Check(t.Retention.WorkspaceDays == 0, "spec.retention.workspace_days", "a one-off run does not keep its workspace")
	if err := v.Err(); err != nil {
		return err
	}
	if t.Name = strings.TrimSpace(t.Name); t.Name == "" {
		t.Name = nameFrom(t.Prompt)
	}
	if err := validate(ctx, q, t, &v); err != nil {
		return err
	}
	return v.Err()
}

// ResolveOneOff is [Resolve] for a checked definition of a one-off run.
func ResolveOneOff(ctx context.Context, q Querier, t spec.Task, meta RunMeta) (spec.Run, spec.Policy, error) {
	run, policy, err := Resolve(ctx, q, Task{ID: OneOffID, Slug: OneOffSlug, Spec: t}, json.RawMessage("{}"), meta)
	// One-off runs do not wait for each other, and what the settings keep of
	// every task's workspace is not kept of theirs.
	policy.Concurrency = spec.Concurrency{Overlap: spec.OverlapParallel}
	policy.Retention.KeepWorkspace = false
	return run, policy, err
}
