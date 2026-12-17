package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auditchain"
	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-foreman/internal/identity"
)

// AuditEvent is an entry of the audit log.
type AuditEvent struct {
	Seq int64 `json:"seq"`
	audit.Event
}

type auditQuery struct {
	humakit.PageParams
	Action     string    `query:"action" doc:"Exact action, such as user.update"`
	ActorID    string    `query:"actor_id"`
	TargetKind string    `query:"target_kind"`
	TargetID   string    `query:"target_id"`
	Outcome    string    `query:"outcome" enum:"success,failure,denied"`
	Since      time.Time `query:"since"`
	Until      time.Time `query:"until"`
}

// auditPage returns a page of the newest events, after the cursor.
func auditPage(ctx context.Context, log *auditchain.Store, in *auditQuery) (humakit.Page[AuditEvent], error) {
	page := humakit.Page[AuditEvent]{Items: []AuditEvent{}}
	got, err := log.List(ctx, auditchain.ListOptions{
		Action: in.Action, ActorID: in.ActorID, TargetKind: in.TargetKind, TargetID: in.TargetID,
		Outcome: audit.Outcome(in.Outcome), Since: in.Since, Until: in.Until,
		Limit: in.Size(), Cursor: in.Cursor,
	})
	if errors.Is(err, auditchain.ErrInvalidCursor) {
		return page, apperr.New(apperr.CodeInvalid, "the cursor is not valid")
	}
	if err != nil {
		return page, err
	}
	for _, r := range got.Records {
		page.Items = append(page.Items, AuditEvent{Seq: r.Seq, Event: r.Event})
	}
	page.NextCursor = got.NextCursor
	return page, nil
}

// AddSystem declares version, health and audit log.
func AddSystem(ops *Operations, info buildinfo.Info, checker *health.Checker, log *auditchain.Store) {
	tags := []string{"System"}
	Add(ops, huma.Operation{OperationID: "get-version", Method: http.MethodGet, Path: "/version", Summary: "Server version", Tags: tags}, SignedIn(),
		func(context.Context, *struct{}) (*struct{ Body buildinfo.Info }, error) {
			return &struct{ Body buildinfo.Info }{info}, nil
		})
	Add(ops, huma.Operation{OperationID: "get-health", Method: http.MethodGet, Path: "/health", Summary: "Health checks with details", Tags: tags}, Can(identity.SettingsRead),
		func(ctx context.Context, _ *struct{}) (*struct{ Body health.Report }, error) {
			return &struct{ Body health.Report }{checker.Evaluate(ctx)}, nil
		})
	Add(ops, huma.Operation{OperationID: "list-audit-events", Method: http.MethodGet, Path: "/audit-events", Summary: "List audit events, newest first", Tags: tags}, Can(identity.AuditRead),
		func(ctx context.Context, in *auditQuery) (*struct{ Body humakit.Page[AuditEvent] }, error) {
			page, err := auditPage(ctx, log, in)
			return &struct{ Body humakit.Page[AuditEvent] }{page}, err
		})
	Add(ops, huma.Operation{OperationID: "verify-audit-log", Method: http.MethodPost, Path: "/audit-events/verify", Summary: "Check the audit log for tampering", Tags: tags}, Can(identity.AuditRead),
		func(ctx context.Context, _ *struct{}) (*struct{ Body auditchain.Result }, error) {
			res, err := log.Verify(ctx)
			return &struct{ Body auditchain.Result }{res}, err
		})
}
