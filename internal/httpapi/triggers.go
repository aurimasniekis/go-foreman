package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/aurimasniekis/go-x/humakit"
	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/pulsebus"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

// AddTriggers declares schedules, webhooks and Pulse triggers.
func AddTriggers(ops *Operations, svc *triggers.Service) {
	read, write, tags := Can(identity.TasksRead), Can(identity.TasksWrite), []string{"Triggers"}
	Add(ops, huma.Operation{OperationID: "list-triggers", Method: http.MethodGet, Path: "/triggers", Summary: "List triggers",
		Description: "Every task's triggers, or one task's with `task`.", Tags: tags}, read,
		func(ctx context.Context, in *struct {
			Task string `query:"task" doc:"A task's slug or ID"`
		}) (*List[triggers.Trigger], error) {
			items, err := svc.List(ctx, in.Task)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "create-trigger", Method: http.MethodPost, Path: "/tasks/{task}/triggers", Summary: "Add a trigger to a task",
		Description: "A webhook's secret is in the answer, and only there.", Tags: tags, DefaultStatus: http.StatusCreated}, write,
		func(ctx context.Context, in *struct {
			Task string `path:"task"`
			Body triggers.Input
		}) (*struct{ Body triggers.Created }, error) {
			c, err := svc.Create(ctx, in.Task, in.Body)
			return &struct{ Body triggers.Created }{c}, err
		})
	Add(ops, huma.Operation{OperationID: "get-trigger", Method: http.MethodGet, Path: "/triggers/{id}", Summary: "Get a trigger", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[triggers.Trigger], error) {
			return versioned(svc.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "update-trigger", Method: http.MethodPut, Path: "/triggers/{id}", Summary: "Change a trigger",
		Description: "The kind stays what it was.", Tags: tags}, write,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body triggers.Input
		}) (*Versioned[triggers.Trigger], error) {
			return versioned(svc.Update(ctx, in.ID, in.Body, matches[triggers.Trigger](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "rotate-trigger-secret", Method: http.MethodPost, Path: "/triggers/{id}/rotate-secret", Summary: "Give a webhook a new secret",
		Description: "The old secret stops working at once.", Tags: tags}, write,
		func(ctx context.Context, in *ByID) (*struct{ Body triggers.Created }, error) {
			c, err := svc.RotateSecret(ctx, in.ID)
			return &struct{ Body triggers.Created }{c}, err
		})
	Add(ops, huma.Operation{OperationID: "delete-trigger", Method: http.MethodDelete, Path: "/triggers/{id}", Summary: "Remove a trigger",
		Description: "Runs it started stay.", Tags: tags}, write,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, svc.Delete(ctx, in.ID) })
	Add(ops, huma.Operation{OperationID: "list-trigger-deliveries", Method: http.MethodGet, Path: "/triggers/{id}/deliveries", Summary: "List a trigger's deliveries",
		Description: "Newest first. What arrived is included only for callers with `runs:sensitive`.", Tags: tags}, read,
		func(ctx context.Context, in *struct {
			ByID
			Limit int `query:"limit" minimum:"0" maximum:"200" doc:"At most this many; default 50"`
		}) (*List[triggers.Delivery], error) {
			items, err := svc.Deliveries(ctx, in.ID, in.Limit, Can(identity.RunsSensitive).Check(ctx) == nil)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "preview-schedule", Method: http.MethodPost, Path: "/triggers/preview-schedule", Summary: "Show when a schedule fires",
		Description: "Checks a cron expression and time zone and returns the next five times.", Tags: tags}, read,
		func(_ context.Context, in *struct{ Body triggers.Schedule }) (*struct {
			Body struct {
				Times []time.Time `json:"times"`
			}
		}, error) {
			times, err := triggers.PreviewSchedule(in.Body, 5)
			out := &struct {
				Body struct {
					Times []time.Time `json:"times"`
				}
			}{}
			out.Body.Times = times
			return out, err
		})
	Add(ops, huma.Operation{OperationID: "check-trigger-condition", Method: http.MethodPost, Path: "/triggers/check-condition", Summary: "Try a condition on a sample delivery",
		Description: "Checks a webhook's or Pulse trigger's condition and evaluates it on a sample of what a delivery gives.", Tags: tags}, read,
		func(_ context.Context, in *struct{ Body triggers.ConditionCheck }) (*struct{ Body triggers.ConditionResult }, error) {
			res, err := triggers.CheckCondition(in.Body)
			return &struct{ Body triggers.ConditionResult }{res}, err
		})
}

// AddPulse declares the state of the connection to Pulse.
func AddPulse(ops *Operations, bus *pulsebus.Bus) {
	Add(ops, huma.Operation{OperationID: "get-pulse-status", Method: http.MethodGet, Path: "/settings/pulse/status",
		Summary: "Get the state of the Pulse connection", Tags: []string{"Settings"}}, Can(identity.SettingsRead),
		func(context.Context, *struct{}) (*struct{ Body pulsebus.Status }, error) {
			return &struct{ Body pulsebus.Status }{bus.Status()}, nil
		})
}
