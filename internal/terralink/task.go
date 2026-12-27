package terralink

import (
	"context"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/task"
)

func taskSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "A task: what an agent is asked to do, in which container, with which tools, limits and result.",
			Category: "Tasks",
			DescriptionMD: "Every change to `spec` becomes a new revision, as in the web app's task editor. `spec` is the task's " +
				"specification as JSON, written with `jsonencode()`; its fields are those of the API's `spec.Task` " +
				"(name, prompt, input_schema, runtime, container, tools, result, limits, concurrency, retry, retention).",
			Examples: []schema.Example{{Title: "A daily report", HCL: `resource "tl_foreman_task" "feed" {
  slug = "parse-feed"
  spec = jsonencode({
    name   = "Parse feed"
    prompt = "Summarise the newest items of {{ input.url }}."
    input_schema = {
      type       = "object"
      properties = { url = { type = "string" } }
      required   = ["url"]
    }
    result = { type = "report", required = ["report.md"] }
  })
}`}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the task's ID or slug"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id": {Type: schema.TypeString, Computed: true, Stable: true, Description: "The task's ID."},
			"slug": {Type: schema.TypeString, Required: true, ReplaceOnChange: true,
				Validators:  &schema.Validators{Pattern: `^[a-z0-9]+(-[a-z0-9]+)*$`, MaxLength: ptr(int64(64))},
				Description: "Short unique name, used in run numbers such as parse-feed/11."},
			"enabled":  {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "A disabled task starts no runs."},
			"spec":     {Type: schema.TypeString, Required: true, Description: "The task's specification as JSON."},
			"note":     {Type: schema.TypeString, Optional: true, Description: "What changed, for the task's history. Kept with the revision a change makes."},
			"revision": {Type: schema.TypeInt64, Computed: true, Description: "The current revision's number."},
		},
	}
}

type taskHandler struct{ *handlers }

type taskState struct {
	ID       string  `json:"id"`
	Slug     string  `json:"slug"`
	Enabled  bool    `json:"enabled"`
	Spec     string  `json:"spec"`
	Note     *string `json:"note"`
	Revision int64   `json:"revision"`
}

type taskConfig struct {
	Slug    string  `json:"slug"`
	Enabled bool    `json:"enabled"`
	Spec    string  `json:"spec"`
	Note    *string `json:"note"`
}

func (h *taskHandler) input(cfg taskConfig) (task.Input, error) {
	in := task.Input{Slug: cfg.Slug, Enabled: cfg.Enabled}
	if cfg.Note != nil {
		in.Note = *cfg.Note
	}
	if err := decodeStrict(cfg.Spec, &in.Spec); err != nil {
		return in, link.InvalidArgument("/spec", "spec is not a task specification", err.Error())
	}
	return in, nil
}

// state describes a task; spec is the prior text while the server still has
// what was applied, so a read shows drift only when the task changed.
func (h *taskHandler) state(t task.Task, priorSpec string, private applied, note *string) (taskState, applied) {
	stored := canonical(t.Spec)
	s := taskState{ID: t.ID, Slug: t.Slug, Enabled: t.Enabled, Spec: stored, Note: note, Revision: t.Revision}
	if priorSpec != "" && private.Stored == stored {
		s.Spec = priorSpec
	}
	return s, applied{Stored: stored}
}

func (h *taskHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return nil, err
	}
	var cfg taskConfig
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	in, err := h.input(cfg)
	if err != nil {
		return nil, err
	}
	t, err := h.s.Tasks.Create(ctx, in)
	if err != nil {
		return nil, h.fail(ctx, "create a task", err, taskSchema().Attributes)
	}
	st, priv := h.state(t, cfg.Spec, applied{Stored: canonical(t.Spec)}, cfg.Note)
	return &link.CreateResponse{State: st, Private: priv}, nil
}

func (h *taskHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksRead)
	if err != nil {
		return nil, err
	}
	var prior taskState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	key := prior.ID
	if key == "" {
		key = prior.Slug
	}
	t, err := h.s.Tasks.Get(ctx, key)
	if err != nil {
		return nil, h.fail(ctx, "read a task", err, nil)
	}
	st, priv := h.state(t, prior.Spec, readApplied(req.Private), prior.Note)
	return &link.ReadResponse{State: st, Private: priv}, nil
}

func (h *taskHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return nil, err
	}
	var cfg taskConfig
	var prior taskState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	in, err := h.input(cfg)
	if err != nil {
		return nil, err
	}
	t, err := h.s.Tasks.Update(ctx, prior.ID, in, nil)
	if err != nil {
		return nil, h.fail(ctx, "change a task", err, taskSchema().Attributes)
	}
	st, priv := h.state(t, cfg.Spec, applied{Stored: canonical(t.Spec)}, cfg.Note)
	return &link.UpdateResponse{State: st, Private: priv}, nil
}

func (h *taskHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove a task", h.s.Tasks.Delete(ctx, id), nil)
}

func (h *taskHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksRead)
	if err != nil {
		return nil, err
	}
	t, err := h.s.Tasks.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a task", err, nil)
	}
	st, priv := h.state(t, "", applied{}, nil)
	return &link.ImportResponse{State: st, Private: priv}, nil
}

func ptr[T any](v T) *T { return &v }
