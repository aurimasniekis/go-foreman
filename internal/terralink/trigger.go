package terralink

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

func triggerSchema() schema.Resource {
	return schema.Resource{
		Docs: schema.Docs{
			Summary:  "A trigger that starts a task's runs: a schedule, a webhook or Pulse events.",
			Category: "Tasks",
			DescriptionMD: "Set the block that matches `kind`. `input` is the run's input as JSON, with `{{ placeholders }}` " +
				"filled from what arrived: `schedule.time` and `trigger.name` for schedules; `payload`, `headers` and " +
				"`query` for webhooks; `event.data`, `event.id`, `event.type`, `event.subject`, `event.source` and " +
				"`event.time` for Pulse. `condition`, for webhooks and Pulse, is an [expr-lang](https://expr-lang.org) " +
				"expression over the same names; a delivery starts a run only when it is true.",
			Examples: []schema.Example{
				{Title: "Every weekday morning", HCL: `resource "tl_foreman_trigger" "mornings" {
  task = tl_foreman_task.feed.slug
  name = "Weekday mornings"
  kind = "schedule"
  schedule = {
    cron     = "0 7 * * 1-5"
    timezone = "Europe/Vilnius"
  }
  input = jsonencode({ url = "https://hnrss.org/newest" })
}`},
				{Title: "A webhook", HCL: `resource "tl_foreman_trigger" "pushed" {
  task    = tl_foreman_task.feed.slug
  name    = "Feed pushed"
  kind    = "webhook"
  webhook = { dedupe_header = "X-Delivery" }
  input   = jsonencode({ url = "{{ payload.url }}" })
}

output "hook_secret" {
  value     = tl_foreman_trigger.pushed.secret
  sensitive = true
}`},
				{Title: "A Pulse state reaching a value", HCL: `resource "tl_foreman_trigger" "liked" {
  task      = tl_foreman_task.feed.slug
  name      = "30 liked tracks"
  kind      = "pulse"
  pulse     = { subject = "evt.pulse.state.changed.playhead.liked_count" }
  condition = "event.data.value >= 30"
}`},
			},
			Notes: []schema.Note{{Kind: "warning", MD: "A webhook's `secret` is kept in Terraform state, which is how Terraform can hand it to the sender. Raise `secret_version` to replace it."}},
		},
		Identity:  schema.Identity{Attributes: []string{"id"}, ImportIDDescription: "the trigger's ID"},
		Lifecycle: schema.Lifecycle{Update: true, Import: true},
		Attributes: map[string]*schema.Attribute{
			"id":      {Type: schema.TypeString, Computed: true, Stable: true, Description: "The trigger's ID."},
			"task":    {Type: schema.TypeString, Required: true, ReplaceOnChange: true, Description: "The task's slug or ID."},
			"name":    {Type: schema.TypeString, Required: true, Validators: &schema.Validators{MinLength: ptr(int64(1)), MaxLength: ptr(int64(100))}, Description: "A name for people."},
			"kind":    {Type: schema.TypeString, Required: true, ReplaceOnChange: true, Validators: &schema.Validators{OneOf: []string{triggers.KindSchedule, triggers.KindWebhook, triggers.KindPulse}}, Description: "schedule, webhook or pulse."},
			"enabled": {Type: schema.TypeBool, Optional: true, Computed: true, Default: true, Description: "A disabled trigger starts nothing."},
			"schedule": {Type: schema.TypeNested, Nesting: schema.NestingSingle, Optional: true, Description: "For kind = schedule.",
				Attributes: map[string]*schema.Attribute{
					"cron":     {Type: schema.TypeString, Required: true, Description: "Five fields, or a macro such as @daily."},
					"timezone": {Type: schema.TypeString, Optional: true, Description: "An IANA zone such as Europe/Vilnius; unset: UTC."},
					"missed":   {Type: schema.TypeString, Optional: true, Validators: &schema.Validators{OneOf: []string{"skip", "once"}}, Description: "After downtime: skip the missed runs, or start the latest one once; unset: skip."},
				}},
			"webhook": {Type: schema.TypeNested, Nesting: schema.NestingSingle, Optional: true, Description: "For kind = webhook.",
				Attributes: map[string]*schema.Attribute{
					"dedupe_header": {Type: schema.TypeString, Optional: true, Description: "Header that identifies a delivery, such as X-GitHub-Delivery; a repeated value starts nothing. Unset: Idempotency-Key or X-Request-Id."},
				}},
			"pulse": {Type: schema.TypeNested, Nesting: schema.NestingSingle, Optional: true, Description: "For kind = pulse.",
				Attributes: map[string]*schema.Attribute{
					"subject": {Type: schema.TypeString, Required: true, Description: "NATS subject filter, such as evt.feed.*.created."},
				}},
			"input": {Type: schema.TypeString, Optional: true, Description: "The run's input as JSON, with {{ placeholders }}."},
			"condition": {Type: schema.TypeString, Optional: true, Validators: &schema.Validators{MaxLength: ptr(int64(triggers.MaxCondition))},
				Description: "Webhooks and Pulse: an expr-lang expression over what arrived that must be true for a run to start, such as event.data.value >= 30. Unset: every delivery starts a run."},
			"secret":         {Type: schema.TypeString, Computed: true, Sensitive: true, Description: "Webhooks: the secret to send as a bearer token or to sign the body with."},
			"secret_version": {Type: schema.TypeInt64, Optional: true, Description: "Webhooks: raise it to replace the secret."},
			"path":           {Type: schema.TypeString, Computed: true, Stable: true, Description: "Webhooks: the path to POST to, under Foreman's address."},
			"url":            {Type: schema.TypeString, Computed: true, Description: "Webhooks: the address to POST to, when Foreman's external address is configured."},
		},
	}
}

type triggerHandler struct{ *handlers }

type scheduleBlock struct {
	Cron     string  `json:"cron"`
	Timezone *string `json:"timezone"`
	Missed   *string `json:"missed"`
}

type webhookBlock struct {
	DedupeHeader *string `json:"dedupe_header"`
}

type pulseBlock struct {
	Subject string `json:"subject"`
}

type triggerState struct {
	ID            string         `json:"id"`
	Task          string         `json:"task"`
	Name          string         `json:"name"`
	Kind          string         `json:"kind"`
	Enabled       bool           `json:"enabled"`
	Schedule      *scheduleBlock `json:"schedule"`
	Webhook       *webhookBlock  `json:"webhook"`
	Pulse         *pulseBlock    `json:"pulse"`
	Input         *string        `json:"input"`
	Condition     *string        `json:"condition"`
	Secret        *string        `json:"secret"`
	SecretVersion *int64         `json:"secret_version"`
	Path          *string        `json:"path"`
	URL           *string        `json:"url"`
}

func triggerInput(c triggerState) (triggers.Input, error) {
	in := triggers.Input{Name: c.Name, Kind: c.Kind, Enabled: c.Enabled}
	in.Condition = deref(c.Condition)
	if c.Schedule != nil {
		in.Schedule = &triggers.Schedule{Cron: c.Schedule.Cron, Timezone: deref(c.Schedule.Timezone), Missed: deref(c.Schedule.Missed)}
	}
	if c.Webhook != nil {
		in.Webhook = &triggers.Webhook{DedupeHeader: deref(c.Webhook.DedupeHeader)}
	}
	if c.Pulse != nil {
		in.Pulse = &triggers.Pulse{Subject: c.Pulse.Subject}
	}
	if c.Input != nil {
		if !json.Valid([]byte(*c.Input)) {
			return in, link.InvalidArgument("/input", "input is not JSON", "Write it with jsonencode().")
		}
		in.Input = json.RawMessage(*c.Input)
	}
	return in, nil
}

// triggerOf describes a trigger, in the prior's forms where they are equal.
func triggerOf(t triggers.Trigger, prior triggerState, secret *string) triggerState {
	s := triggerState{ID: t.ID, Task: t.TaskSlug, Name: t.Name, Kind: t.Kind, Enabled: t.Enabled,
		Secret: secret, SecretVersion: prior.SecretVersion, Path: str(t.Path), URL: str(t.URL)}
	if prior.Task == t.TaskID {
		s.Task = t.TaskID
	}
	if t.Schedule != nil {
		s.Schedule = &scheduleBlock{Cron: t.Schedule.Cron, Timezone: str(t.Schedule.Timezone), Missed: str(t.Schedule.Missed)}
		// Unset and skip are the same; keep the form the configuration has.
		if t.Schedule.Missed == "skip" && (prior.Schedule == nil || prior.Schedule.Missed == nil) {
			s.Schedule.Missed = nil
		}
	}
	if t.Webhook != nil && (t.Webhook.DedupeHeader != "" || prior.Webhook != nil) {
		s.Webhook = &webhookBlock{DedupeHeader: str(t.Webhook.DedupeHeader)}
	}
	if t.Pulse != nil {
		s.Pulse = &pulseBlock{Subject: t.Pulse.Subject}
	}
	if t.Condition != "" {
		s.Condition = keep(prior.Condition, prior.Condition != nil && strings.TrimSpace(*prior.Condition) == t.Condition, t.Condition)
	}
	if len(t.Input) > 0 && string(t.Input) != "null" {
		server := compactJSON(t.Input)
		s.Input = keep(prior.Input, prior.Input != nil && canonicalRaw(*prior.Input) == canonicalRaw(server), server)
	}
	return s
}

func canonicalRaw(raw string) string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	return canonical(v)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (h *triggerHandler) Create(ctx context.Context, req *link.CreateRequest) (*link.CreateResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return nil, err
	}
	var cfg triggerState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	in, err := triggerInput(cfg)
	if err != nil {
		return nil, err
	}
	c, err := h.s.Triggers.Create(ctx, cfg.Task, in)
	if err != nil {
		return nil, h.fail(ctx, "create a trigger", err, triggerSchema().Attributes)
	}
	return &link.CreateResponse{State: triggerOf(c.Trigger, cfg, str(c.Secret))}, nil
}

func (h *triggerHandler) Read(ctx context.Context, req *link.ReadRequest) (*link.ReadResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksRead)
	if err != nil {
		return nil, err
	}
	var prior triggerState
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	t, err := h.s.Triggers.Get(ctx, prior.ID)
	if err != nil {
		return nil, h.fail(ctx, "read a trigger", err, nil)
	}
	return &link.ReadResponse{State: triggerOf(t, prior, prior.Secret)}, nil
}

func (h *triggerHandler) Update(ctx context.Context, req *link.UpdateRequest) (*link.UpdateResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return nil, err
	}
	var cfg, prior triggerState
	if err := req.Planned.Decode(&cfg); err != nil {
		return nil, err
	}
	if err := req.Prior.Decode(&prior); err != nil {
		return nil, err
	}
	in, err := triggerInput(cfg)
	if err != nil {
		return nil, err
	}
	t, err := h.s.Triggers.Update(ctx, prior.ID, in, nil)
	if err != nil {
		return nil, h.fail(ctx, "change a trigger", err, triggerSchema().Attributes)
	}
	secret := prior.Secret
	if t.Kind == triggers.KindWebhook && deref64(cfg.SecretVersion) != deref64(prior.SecretVersion) {
		c, err := h.s.Triggers.RotateSecret(ctx, t.ID)
		if err != nil {
			return nil, h.fail(ctx, "replace a webhook's secret", err, nil)
		}
		t, secret = c.Trigger, str(c.Secret)
	}
	return &link.UpdateResponse{State: triggerOf(t, cfg, secret)}, nil
}

func deref64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func (h *triggerHandler) Delete(ctx context.Context, req *link.DeleteRequest) error {
	ctx, err := h.allow(ctx, identity.TasksWrite)
	if err != nil {
		return err
	}
	id, _ := req.Prior.String("id")
	return h.fail(ctx, "remove a trigger", h.s.Triggers.Delete(ctx, id), nil)
}

func (h *triggerHandler) Import(ctx context.Context, req *link.ImportRequest) (*link.ImportResponse, error) {
	ctx, err := h.allow(ctx, identity.TasksRead)
	if err != nil {
		return nil, err
	}
	t, err := h.s.Triggers.Get(ctx, req.ID)
	if err != nil {
		return nil, h.fail(ctx, "import a trigger", err, nil)
	}
	return &link.ImportResponse{State: triggerOf(t, triggerState{}, nil)}, nil
}
