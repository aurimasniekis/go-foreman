package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/humakit"
	"github.com/aurimasniekis/go-x/sse"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// RunPath names a run by ID.
type RunPath struct {
	ID string `path:"run" doc:"Run ID"`
}

// RunNumberPath names a run by its task and number.
type RunNumberPath struct {
	ByKey
	Number int64 `path:"number" minimum:"1"`
}

// StartBody is the input of a new run.
type StartBody struct {
	Input json.RawMessage `json:"input,omitempty" doc:"Input matching the task's input schema"`
}

// OneOffBody is the definition of a one-off run.
type OneOffBody struct {
	Spec spec.Task `json:"spec" doc:"As a task's, without input_schema, concurrency, persistence and a kept workspace. An empty name becomes the first line of the prompt."`
}

// EventsQuery pages a run's events.
type EventsQuery struct {
	RunPath
	After int64 `query:"after" minimum:"0" doc:"Sequence number of the last event already read"`
	Limit int   `query:"limit" minimum:"1" maximum:"500" default:"500"`
}

// AddRuns declares runs.
func AddRuns(ops *Operations, svc *runs.Service) {
	read, tags := Can(identity.RunsRead), []string{"Runs"}
	// A one-off run chooses its own prompt, image, credential, network and
	// tools: that is writing a task and running it.
	oneOff := Can(identity.TasksWrite, identity.TasksRun)
	// A lost answer and a retry must not start a second paid run.
	keys := newIdempotency()
	Add(ops, huma.Operation{OperationID: "get-usage", Method: http.MethodGet, Path: "/usage", Summary: "Model usage",
		Description: "Tokens, provider requests and cost over the last 24 hours or 7, 30 or 90 days, split by task, credential, model, agent or how runs were started. Costs are at the prices of the time; it is an estimate, not a bill.", Tags: tags}, read,
		func(ctx context.Context, in *runs.UsageQuery) (*struct{ Body runs.UsageReport }, error) {
			loc, err := location(in.TZ)
			if err != nil {
				return nil, err
			}
			r, err := svc.Usage(ctx, *in, loc, time.Now())
			return &struct{ Body runs.UsageReport }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "get-overview", Method: http.MethodGet, Path: "/overview", Summary: "Runs at a glance",
		Description: "Active runs by state, the queue's wait, the last 24 hours and the last 14 days by outcome, tokens and cost.", Tags: tags}, read,
		func(ctx context.Context, in *struct {
			TZ string `query:"tz" doc:"IANA time zone the days follow, such as Europe/Vilnius; default UTC"`
		}) (*struct{ Body runs.Overview }, error) {
			loc, err := location(in.TZ)
			if err != nil {
				return nil, err
			}
			o, err := svc.Overview(ctx, loc, time.Now())
			return &struct{ Body runs.Overview }{o}, err
		})
	Add(ops, huma.Operation{OperationID: "list-runs", Method: http.MethodGet, Path: "/runs", Summary: "List runs", Description: "Newest first.", Tags: tags}, read,
		func(ctx context.Context, in *runs.Filter) (*struct{ Body runs.Page }, error) {
			p, err := svc.List(ctx, *in)
			return &struct{ Body runs.Page }{p}, err
		})
	Add(ops, huma.Operation{OperationID: "start-run", Method: http.MethodPost, Path: "/tasks/{task}/runs", Summary: "Run a task",
		Description: "Queues a run with an input. A task that does not allow overlapping runs may record it as skipped.", Tags: tags, DefaultStatus: http.StatusCreated},
		Can(identity.TasksRun),
		func(ctx context.Context, in *struct {
			ByKey
			Body StartBody
		}) (*struct{ Body runs.Run }, error) {
			r, err := svc.Create(ctx, runs.Start{Task: in.Key, Input: in.Body.Input, Trigger: runs.Trigger{Kind: "manual"}})
			return &struct{ Body runs.Run }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "start-one-off-run", Method: http.MethodPost, Path: "/runs", Summary: "Start a one-off run",
		Description: "Queues a run of a definition of its own, without a task. One-off runs are named one_off/number, run beside each other and keep no memory, storage or workspace." +
			"\n\nSend an Idempotency-Key header to retry without starting a second run. For 24 hours a repeat with the same key and definition answers with the first run, as it was when it started, and starts nothing; the key with another definition is refused with 409. A request that failed may be repeated with its key. Keys belong to the user, and each API token has its own. They are kept in memory: a restart of the server forgets them.",
		Tags: tags, DefaultStatus: http.StatusCreated}, oneOff,
		func(ctx context.Context, in *struct {
			humakit.IdempotencyKeyInput
			Body OneOffBody
		}) (*struct{ Body runs.Run }, error) {
			p, _ := webapi.PrincipalFrom(ctx)
			scope := "start-one-off-run\x00" + p.UserID + "\x00" + p.TokenID
			r, replayed, err := humakit.Idempotent(ctx, keys, scope, in.Key, in.Body.Spec, func() (runs.Run, error) {
				return svc.StartOneOff(ctx, in.Body.Spec)
			})
			// A replay writes nothing, so nothing has checked the caller since the
			// request came in, and it may have waited for the first one.
			if err == nil && replayed {
				err = svc.CheckCaller(ctx)
			}
			return &struct{ Body runs.Run }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "get-run", Method: http.MethodGet, Path: "/runs/{run}", Summary: "Get a run", Tags: tags}, read,
		func(ctx context.Context, in *RunPath) (*struct{ Body runs.Detail }, error) {
			d, err := detail(ctx, svc, in.ID)
			return &struct{ Body runs.Detail }{d}, err
		})
	Add(ops, huma.Operation{OperationID: "get-task-run", Method: http.MethodGet, Path: "/tasks/{task}/runs/{number}", Summary: "Get a run by its number", Tags: tags}, read,
		func(ctx context.Context, in *RunNumberPath) (*struct{ Body runs.Detail }, error) {
			id, err := svc.ByNumber(ctx, in.Key, in.Number)
			if err != nil {
				return nil, err
			}
			d, err := detail(ctx, svc, id)
			return &struct{ Body runs.Detail }{d}, err
		})
	Add(ops, huma.Operation{OperationID: "cancel-run", Method: http.MethodPost, Path: "/runs/{run}/cancel", Summary: "Cancel a run",
		Description: "A queued run ends at once; a running one is stopped by its agent.", Tags: tags}, Can(identity.RunsCancel),
		func(ctx context.Context, in *RunPath) (*struct{ Body runs.Run }, error) {
			r, err := svc.Cancel(ctx, in.ID)
			return &struct{ Body runs.Run }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "rerun-run", Method: http.MethodPost, Path: "/runs/{run}/rerun", Summary: "Run again",
		Description: "Starts a new run of the task's current revision with the same input. A one-off run starts again from its own definition, which also requires `tasks:write`.", Tags: tags, DefaultStatus: http.StatusCreated}, Can(identity.TasksRun),
		func(ctx context.Context, in *RunPath) (*struct{ Body runs.Run }, error) {
			old, err := runs.Find(ctx, svc.Store().Read(), in.ID)
			if err != nil {
				return nil, err
			}
			rerun := svc.Rerun
			if old.OneOff {
				if ctx, err = oneOff.Enforce(ctx); err != nil {
					return nil, err
				}
				rerun = svc.RerunOneOff
			}
			r, err := rerun(ctx, in.ID)
			return &struct{ Body runs.Run }{r}, err
		})
	Add(ops, huma.Operation{OperationID: "list-run-events", Method: http.MethodGet, Path: "/runs/{run}/events", Summary: "Read a run's events",
		Description: "Events after a sequence number, oldest first. Follow /runs/{run}/stream for live ones.", Tags: tags}, read,
		func(ctx context.Context, in *EventsQuery) (*struct{ Body runs.EventPage }, error) {
			p, err := svc.Events(ctx, in.ID, in.After, in.Limit)
			return &struct{ Body runs.EventPage }{p}, err
		})
}

// newIdempotency keeps the answers of keyed requests in memory, for a day.
func newIdempotency() *humakit.Idempotency {
	answers, err := humakit.NewMemoryIdempotencyStore()
	if err != nil {
		panic(err) // only an option can be refused, and none is given
	}
	return &humakit.Idempotency{Store: answers}
}

// detail reads a run. The definition of a one-off run is what a revision is to
// a task, so it takes the same permission to see.
func detail(ctx context.Context, svc *runs.Service, id string) (runs.Detail, error) {
	d, err := svc.Get(ctx, id)
	if Can(identity.TasksRead).Check(ctx) != nil {
		d.Definition = nil
	}
	return d, err
}

// RunStream follows a run's events as Server-Sent Events, from the one after
// ?after= or Last-Event-ID, and ends with an "end" event once the run has
// finished and every event was sent.
func RunStream(svc *runs.Service, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("run")
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		if v := sse.LastEventID(r); v != "" {
			after, _ = strconv.ParseInt(v, 10, 64)
		}
		ctx := r.Context()
		if _, err := svc.Events(ctx, id, 0, 1); err != nil {
			code := apperr.CodeOf(err)
			http.Error(w, err.Error(), apperr.HTTPStatus(code))
			return
		}
		sub := svc.Appended.Subscribe(1, id)
		defer sub.Close()
		sw, err := sse.NewWriter(w)
		if err != nil {
			return
		}
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		go func() { _ = sw.Heartbeat(ctx, 15*time.Second) }()
		for {
			page, err := svc.Events(ctx, id, after, 500)
			if err != nil {
				if ctx.Err() == nil {
					log.Error("run stream", "run", id, "error", err)
				}
				return
			}
			for _, e := range page.Items {
				if err := sw.Event("event", strconv.FormatInt(e.Seq, 10), e); err != nil {
					return
				}
				after = e.Seq
			}
			if page.Done && after >= page.Last {
				_ = sw.Event(sse.EndEvent, "", map[string]string{"reason": "finished"})
				return
			}
			if after >= page.Last {
				select {
				case <-ctx.Done():
					return
				case <-sub.C():
				case <-time.After(10 * time.Second): // a missed signal costs at most this
				}
			}
		}
	})
}

// inlineTypes are shown in the browser as plain text; everything else is a
// download.
var inlineTypes = []string{"text/", "application/json", "application/x-ndjson"} //nolint:gochecknoglobals // read-only

// ArtifactContent serves a file of a run. Results need artifacts:read, logs
// runs:sensitive. Files are never rendered by the browser: text is sent as
// plain text with a sandbox policy, the rest as an attachment.
func ArtifactContent(svc *runs.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, f, err := svc.Open(r.Context(), r.PathValue("run"), r.PathValue("artifact"))
		if err != nil {
			code := apperr.CodeOf(err)
			http.Error(w, err.Error(), apperr.HTTPStatus(code))
			return
		}
		defer func() { _ = f.Close() }()
		perm := identity.ArtifactsRead
		if a.Category != runs.CategoryResult {
			perm = identity.RunsSensitive
		}
		if err := Can(perm).Check(r.Context()); err != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mt, _, _ := mime.ParseMediaType(a.MediaType)
		inline := r.URL.Query().Get("download") == "" && func() bool {
			for _, p := range inlineTypes {
				if strings.HasPrefix(mt, p) {
					return true
				}
			}
			return false
		}()
		name := a.Name[strings.LastIndex(a.Name, "/")+1:]
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Cache-Control", "private, max-age=3600, immutable")
		w.Header().Set("ETag", `"`+a.SHA256+`"`)
		if inline {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		}
		http.ServeContent(w, r, "", a.CreatedAt, f)
	})
}

// location is the time zone a query names, UTC when it names none.
func location(tz string) (*time.Location, error) {
	if tz == "" {
		return time.UTC, nil
	}
	l, err := time.LoadLocation(tz)
	if err != nil {
		return nil, apperr.New(apperr.CodeInvalid, "unknown time zone %q", tz)
	}
	return l, nil
}
