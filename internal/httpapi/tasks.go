package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

// ByKey names a task by ID or slug.
type ByKey struct {
	Key string `path:"task" doc:"Task ID or slug"`
}

// RevisionPath names one revision of a task.
type RevisionPath struct {
	ByKey
	Revision int64 `path:"revision" minimum:"1"`
}

// PreviewBody is a specification to check and render.
type PreviewBody struct {
	Slug  string          `json:"slug,omitempty" doc:"Used for the run name in the preview"`
	Spec  spec.Task       `json:"spec"`
	Input json.RawMessage `json:"input,omitempty" doc:"Input to render the prompt with; defaults are filled in"`
}

// AddTasks declares tasks and their revisions.
func AddTasks(ops *Operations, tasks *task.Service) {
	read, write, tags := Can(identity.TasksRead), Can(identity.TasksWrite), []string{"Tasks"}
	Add(ops, huma.Operation{OperationID: "list-tasks", Method: http.MethodGet, Path: "/tasks", Summary: "List tasks", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[task.Task], error) {
			items, err := tasks.List(ctx)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "get-task", Method: http.MethodGet, Path: "/tasks/{task}", Summary: "Get a task", Tags: tags}, read,
		func(ctx context.Context, in *ByKey) (*Versioned[task.Task], error) {
			return versioned(tasks.Get(ctx, in.Key))
		})
	Add(ops, huma.Operation{OperationID: "create-task", Method: http.MethodPost, Path: "/tasks", Summary: "Create a task", Tags: tags, DefaultStatus: http.StatusCreated}, write,
		func(ctx context.Context, in *struct{ Body task.Input }) (*Versioned[task.Task], error) {
			return versioned(tasks.Create(ctx, in.Body))
		})
	Add(ops, huma.Operation{OperationID: "update-task", Method: http.MethodPut, Path: "/tasks/{task}", Summary: "Update a task",
		Description: "A changed specification becomes a new revision. Runs that started keep the revision they started with.", Tags: tags}, write,
		func(ctx context.Context, in *struct {
			ByKey
			humakit.IfMatchInput
			Body task.Input
		}) (*Versioned[task.Task], error) {
			return versioned(tasks.Update(ctx, in.Key, in.Body, matches[task.Task](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "delete-task", Method: http.MethodDelete, Path: "/tasks/{task}", Summary: "Delete a task",
		Description: "Its runs stay readable; its slug can be used again.", Tags: tags}, write,
		func(ctx context.Context, in *ByKey) (*struct{}, error) { return nil, tasks.Delete(ctx, in.Key) })
	Add(ops, huma.Operation{OperationID: "list-task-revisions", Method: http.MethodGet, Path: "/tasks/{task}/revisions", Summary: "List a task's revisions", Tags: tags}, read,
		func(ctx context.Context, in *ByKey) (*List[task.Revision], error) {
			items, err := tasks.Revisions(ctx, in.Key)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "get-task-revision", Method: http.MethodGet, Path: "/tasks/{task}/revisions/{revision}", Summary: "Get one revision of a task", Tags: tags}, read,
		func(ctx context.Context, in *RevisionPath) (*struct{ Body task.Revision }, error) {
			r, err := tasks.Revision(ctx, in.Key, in.Revision)
			return &struct{ Body task.Revision }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "restore-task-revision", Method: http.MethodPost, Path: "/tasks/{task}/revisions/{revision}/restore",
		Summary: "Restore a revision", Description: "The old specification becomes a new revision.", Tags: tags}, write,
		func(ctx context.Context, in *struct {
			RevisionPath
			humakit.IfMatchInput
		}) (*Versioned[task.Task], error) {
			return versioned(tasks.Restore(ctx, in.Key, in.Revision, matches[task.Task](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "preview-task", Method: http.MethodPost, Path: "/tasks/preview", Summary: "Check and render a specification",
		Description: "Validates a specification and shows the prompt and system instructions a run would get, without saving.", Tags: tags}, read,
		func(ctx context.Context, in *struct{ Body PreviewBody }) (*struct{ Body task.Preview }, error) {
			p, err := tasks.Preview(ctx, in.Body.Slug, in.Body.Spec, in.Body.Input)
			return &struct{ Body task.Preview }{p}, err
		})
}
