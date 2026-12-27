// Package terralink is Foreman's TerraLink Link: Terraform manages tasks,
// triggers, MCP servers, credentials, pools, images and settings through the
// same services as the API, with the caller's API token and permissions.
package terralink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"

	"github.com/aurimasniekis/terraform-provider-terralink/sdk/gateway"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/link"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/protocol"
	"github.com/aurimasniekis/terraform-provider-terralink/sdk/schema"

	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/images"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

// Prefix is where the gateway is served.
const Prefix = "/terralink"

// Version is the contract's version. Any change to the definitions,
// including their documentation, is a new contract: raise it then.
const Version = "1.0.0"

// Services are what the Link's handlers call.
type Services struct {
	Store       *store.Store
	Tasks       *task.Service
	Triggers    *triggers.Service
	MCP         *mcpservers.Service
	Credentials *credentials.Service
	Images      *images.Service
	Log         *slog.Logger
	// Allow checks the caller's permission; nil: the signed-in principal's.
	Allow func(ctx context.Context, perm rbac.Permission) error
}

// New defines and freezes the Link.
func New(s Services) (*link.Frozen, error) {
	l := link.New(link.Info{
		ID:      "foreman",
		Name:    "Foreman",
		Version: Version,
		Summary: "Manages Foreman's tasks, triggers, MCP servers, provider credentials, pools, images and settings.",
		DescriptionMD: "Foreman runs autonomous AI agents in disposable containers. This Link manages what the web app's " +
			"Tasks and Settings pages manage, with the same checks, permissions and audit log.",
		AuthNotesMD: "Create an API token in Foreman under Settings → API Tokens and send it as " +
			"`Authorization: Bearer <token>` in the provider block's `headers`. The token's permissions apply: " +
			"tasks and triggers need `tasks:write`, MCP servers `mcp:manage`, credentials and pools " +
			"`credentials:manage`, images and settings `settings:manage`.",
	})
	h := &handlers{s: s}
	for _, r := range []struct {
		name string
		def  schema.Resource
		impl resource
	}{
		{"task", taskSchema(), &taskHandler{h}},
		{"trigger", triggerSchema(), &triggerHandler{h}},
		{"mcp_server", mcpSchema(), &mcpHandler{h}},
		{"credential", credentialSchema(), &credentialHandler{h}},
		{"pool", poolSchema(), &poolHandler{h}},
		{"image", imageSchema(), &imageHandler{h}},
		{"settings", settingsSchema(), &settingsHandler{h}},
	} {
		if err := l.Resource(r.name, r.def, r.impl); err != nil {
			return nil, err
		}
	}
	return l.Freeze()
}

// Discovery is where the gateway describes the Links it serves.
const Discovery = "/.well-known/terralink"

// public says whether a request is for discovery or the schema, which
// describe the API, hold no data, and Terraform fetches before it has a token.
func public(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	return p == Discovery || strings.HasPrefix(p, Prefix+"/v1/links/") && (strings.HasSuffix(p, "/schema") || strings.Contains(p, "/schemas/"))
}

// Handler serves the gateway under Prefix and its discovery document. Put it
// behind Foreman's authentication: discovery and the schema are open, and
// everything else needs a signed-in caller, whose permissions each operation
// checks.
func Handler(frozen *link.Frozen, log *slog.Logger) (http.Handler, error) {
	g, err := gateway.New([]*link.Frozen{frozen}, gateway.WithLogger(log))
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !public(r) {
			if _, ok := webapi.PrincipalFrom(r.Context()); !ok {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("WWW-Authenticate", "Bearer")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(protocol.ErrorResponse{Diagnostics: []protocol.Diagnostic{{
					Severity: "error", Code: protocol.CodeUnauthenticated,
					Summary: "Send a Foreman API token",
					Detail:  "Create one under Settings → API Tokens and put Authorization = \"Bearer <token>\" in the provider's headers.",
				}}})
				return
			}
		}
		g.ServeHTTP(w, r)
	}), nil
}

type resource interface {
	link.ResourceHandler
	link.Importer
}

type handlers struct{ s Services }

// allow checks the caller's permission and returns the context to go on with:
// what is stored under it is stored only while the caller holds perm.
func (h *handlers) allow(ctx context.Context, perm rbac.Permission) (context.Context, error) {
	check := allow
	if h.s.Allow != nil {
		check = h.s.Allow
	}
	return store.Require(ctx, perm), check(ctx, perm)
}

// allow checks the permission of the signed-in principal.
func allow(ctx context.Context, perm rbac.Permission) error {
	p, ok := webapi.PrincipalFrom(ctx)
	switch {
	case !ok:
		return link.Errorf(protocol.CodeUnauthenticated, "send a Foreman API token as Authorization: Bearer <token>")
	case p.Limited:
		return link.Errorf(protocol.CodeUnauthenticated, "the session's second factor is missing")
	case !p.Can(perm):
		return link.Errorf(protocol.CodePermissionDenied, "the API token lacks the permission %s", perm)
	}
	return nil
}

// fail turns a service error into the protocol's: field errors point at the
// attribute they concern, and unexpected errors are logged, not shown.
func (h *handlers) fail(ctx context.Context, what string, err error, attrs map[string]*schema.Attribute) error {
	if err == nil {
		return nil
	}
	var le *link.Error
	if errors.As(err, &le) {
		return err
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		h.s.Log.ErrorContext(ctx, "terralink: "+what, "error", err)
		return err
	}
	switch ae.Code {
	case apperr.CodeNotFound:
		return link.NotFound("%s", ae.Message)
	case apperr.CodeAlreadyExists, apperr.CodeConflict:
		return link.Conflict("%s", ae.Message)
	case apperr.CodeForbidden:
		return link.Errorf(protocol.CodePermissionDenied, "%s", ae.Message)
	case apperr.CodeUnauthenticated:
		return link.Errorf(protocol.CodeUnauthenticated, "%s", ae.Message)
	case apperr.CodeInvalid:
		if len(ae.Fields) > 0 {
			f := ae.Fields[0]
			var more []string
			for _, o := range ae.Fields[1:] {
				more = append(more, o.Field+": "+o.Message)
			}
			return link.InvalidArgument(path(f.Field, attrs), f.Field+": "+f.Message, strings.Join(more, "\n"))
		}
		return link.InvalidArgument("", ae.Message, "")
	}
	h.s.Log.ErrorContext(ctx, "terralink: "+what, "error", err)
	return err
}

// path is the attribute a service's field name concerns, such as /spec for
// spec.prompt, or none when the Link has no such attribute.
func path(field string, attrs map[string]*schema.Attribute) string {
	top := field
	if i := strings.IndexAny(top, ".["); i >= 0 {
		top = top[:i]
	}
	if _, ok := attrs[top]; ok {
		return "/" + top
	}
	return ""
}

// decodeStrict reads JSON into v, refusing unknown keys, for JSON attributes.
func decodeStrict(raw string, v any) error {
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("text after the JSON value")
	}
	return nil
}

// canonical is a value's JSON with sorted keys and no spacing, to compare.
func canonical(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var any any
	if json.Unmarshal(b, &any) != nil {
		return string(b)
	}
	out, _ := json.Marshal(any) // maps marshal with sorted keys
	return string(out)
}

// compactJSON is raw JSON without spacing, or raw itself when it is not JSON.
func compactJSON(raw []byte) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// applied is the private state: what the server stored at the last create or
// update, so a read can tell drift from the server's own normalizing.
type applied struct {
	Stored string `json:"stored,omitempty"`
}

func readApplied(raw json.RawMessage) applied {
	var a applied
	_ = json.Unmarshal(raw, &a)
	return a
}

// str is an optional string attribute: null for an empty value.
func str(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// keep returns the prior form of a value the server stores in another, equal
// form (an ID given as a name, JSON with other spacing), else the server's.
func keep(prior *string, same bool, server string) *string {
	if prior != nil && same {
		return prior
	}
	return str(server)
}
