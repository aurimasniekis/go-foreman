// Package httpapi is the HTTP API: operations, their access rules and the
// OpenAPI document generated from them.
package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/humakit"
	"github.com/aurimasniekis/go-x/mcpserver"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Prefix is the path of the API.
const Prefix = "/api/v1"

// Rule says who may call an operation. The zero Rule lets nobody in.
type Rule struct {
	public, signedIn bool
	perms            []rbac.Permission
}

// Public allows everyone, SignedIn every user, and Can the holders of all of
// perms.
func Public() Rule                      { return Rule{public: true} }
func SignedIn() Rule                    { return Rule{signedIn: true} }
func Can(perms ...rbac.Permission) Rule { return Rule{perms: perms} }

// Check authorizes the principal of ctx.
func (r Rule) Check(ctx context.Context) error {
	if r.public {
		return nil
	}
	p, ok := webapi.PrincipalFrom(ctx)
	switch {
	case !ok:
		return apperr.New(apperr.CodeUnauthenticated, "sign in or send an API token")
	case p.Limited:
		return apperr.New(apperr.CodeMFARequired, "the second factor is missing")
	case r.signedIn:
		return nil
	case len(r.perms) == 0:
		return apperr.New(apperr.CodeForbidden, "this is not available")
	}
	for _, perm := range r.perms {
		if !p.Can(perm) {
			return apperr.New(apperr.CodeForbidden, "this needs the permission %s", perm)
		}
	}
	return nil
}

// Enforce checks the rule inside an operation that needs more than its own
// rule says, depending on what it is asked to change. What is stored with the
// context it returns is stored only while the caller holds these permissions
// and those ctx already requires.
func (r Rule) Enforce(ctx context.Context) (context.Context, error) {
	if err := r.Check(ctx); err != nil {
		return nil, err
	}
	return store.Require(ctx, r.perms...), nil
}

// Guard applies the rule to a plain handler, for streams and downloads.
func (r Rule) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := r.Check(req.Context()); err != nil {
			_ = apperr.WriteProblem(w, req, err)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// Operations collects the operations of every feature before they are served.
type Operations struct {
	rules    map[string]Rule
	register []func(huma.API)
}

// Add declares an operation. A handler returns apperr errors; any other error
// becomes an opaque 500. What the handler stores is stored only while the
// caller holds the rule's permissions; an operation without one stores nothing.
func Add[I, O any](ops *Operations, op huma.Operation, rule Rule, h func(context.Context, *I) (*O, error)) {
	if _, dup := ops.rules[op.OperationID]; dup || op.OperationID == "" {
		panic(fmt.Sprintf("httpapi: operation ID %q is empty or used twice", op.OperationID))
	}
	if f := hiddenEmbed(reflect.TypeFor[I]()); f != "" {
		panic(fmt.Sprintf("httpapi: %s embeds %s, whose parameters huma would ignore; export it", op.OperationID, f))
	}
	if ops.rules == nil {
		ops.rules = map[string]Rule{}
	}
	ops.rules[op.OperationID] = rule
	// Every operation is also a tool of the admin MCP server (/mcp), which
	// calls it as the caller, so the rule above holds there too.
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	if _, set := op.Extensions[mcpserver.ExtClass]; !set {
		op.Extensions[mcpserver.ExtClass] = mcpClass(op.Method)
	}
	if len(rule.perms) > 0 {
		op.Extensions[mcpserver.ExtPermission] = rule.perms[0].String()
	}
	if !rule.public {
		op.Security = []map[string][]string{{"session": {}}, {"token": {}}}
		if len(rule.perms) > 0 {
			var names []string
			for _, perm := range rule.perms {
				names = append(names, "`"+perm.String()+"`")
			}
			op.Description = joinParagraphs(op.Description, "Requires "+strings.Join(names, " and ")+".")
		}
	}
	ops.register = append(ops.register, func(api huma.API) {
		huma.Register(api, op, func(ctx context.Context, in *I) (*O, error) {
			if len(rule.perms) > 0 {
				ctx = store.Require(ctx, rule.perms...)
			}
			out, err := h(ctx, in)
			if err != nil {
				return nil, humakit.Problem(err)
			}
			return out, nil
		})
	})
}

// mcpClass says what calling an operation does: reads change nothing,
// deletes cannot be undone.
func mcpClass(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return "read"
	case http.MethodDelete:
		return "destructive"
	}
	return "write"
}

// hiddenEmbed names the first embedded struct of t with an unexported type.
func hiddenEmbed(t reflect.Type) string {
	if t.Kind() != reflect.Struct {
		return ""
	}
	for i := range t.NumField() {
		if f := t.Field(i); f.Anonymous && !f.IsExported() {
			return f.Name
		}
	}
	return ""
}

func joinParagraphs(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n\n" + b
}

// Mount registers every operation on mux below Prefix and returns the API,
// whose OpenAPI method gives the document.
func (ops *Operations) Mount(mux *http.ServeMux, version string) huma.API {
	humakit.Install()
	cfg := huma.DefaultConfig("Foreman", version)
	cfg.Info.Description = "Runs autonomous AI agents in isolated containers."
	cfg.Components.Schemas = huma.NewMapRegistry("#/components/schemas/", humakit.SchemaNamer)
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: "foreman_session", Description: "Browser session; unsafe requests also need X-CSRF-Token."},
		"token":   {Type: "http", Scheme: "bearer", Description: "API token."},
	}
	cfg.Servers = []*huma.Server{{URL: Prefix}}
	cfg.DocsPath = ""
	cfg.CreateHooks = nil // no $schema property and Link header in every answer
	api := humago.NewWithPrefix(mux, Prefix, cfg)
	humakit.RequireRules(api, ops.rules, func(ctx huma.Context, r Rule) error { return r.Check(ctx.Context()) })
	for _, register := range ops.register {
		register(api)
	}
	return api
}
