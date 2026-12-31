package store_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Store.Tx checks the caller of a change by the context it is given. So
// changes go through it, with the context of the request, and only what checks
// a request's permission names it. A route that can change something and is not
// an operation of httpapi.Add is listed here, to show who it answers to.
func TestChangesGoThroughTheStore(t *testing.T) {
	const root = "../.."
	// What may do without, by file and function.
	allowed := map[string][]string{
		"DB": { // the database under the store
			"internal/identity/store.go changeAccount", // checks an own account's change itself
			"internal/identity/tokens.go NewTokens",    // its writes for a request go through changeAccount
			"internal/app/app.go wire",                 // the stores of sessions, tokens and sign-in throttling
			"internal/app/app.go housekeeping",
		},
		"Write()":          {"internal/app/app.go housekeeping"},
		"Write as a value": {},
		"fresh context": {
			"internal/pulsebus/pulsebus.go end",
			"internal/runs/metrics.go Collect",
			"internal/tools/getclaude/main.go main",
			"internal/apptest/apptest.go Serve",
		},
		"FollowUp": { // records of a change that is already stored
			"internal/httpapi/mcp.go AddMCPServers",
			"internal/runs/events.go appendServer",
		},
		"Require": { // who checks a request's permission
			"internal/httpapi/api.go Add",
			"internal/httpapi/api.go Enforce",
			"internal/terralink/terralink.go allow",
		},
		"route": {
			// The sign-in module checks its own.
			`internal/app/app.go routes a.auth.Prefix() + "/"`,
			// Each of these ends in the API's operations, or checks the same.
			`internal/app/app.go routes httpapi.Prefix + "/"`,
			"internal/app/app.go routes MCPPath",
			`internal/app/app.go routes terralink.Prefix + "/"`,
			// A webhook, by its secret.
			`internal/app/app.go routes "POST " + triggers.HookPrefix + "{id}"`,
			// Agents and their attempts, by their tokens.
			`internal/app/app.go routes agentapi.Prefix + "/"`,
			`internal/agentapi/server.go Handler "POST " + Prefix + "/sync"`,
			`internal/agentapi/server.go Handler "POST " + Prefix + "/attempts/{attempt}/progress"`,
			`internal/agentapi/server.go Handler "POST " + Prefix + "/attempts/{attempt}/events"`,
			`internal/agentapi/server.go Handler "POST " + Prefix + "/attempts/{attempt}/terminal"`,
			`internal/agentapi/server.go Handler "PUT " + Prefix + "/attempts/{attempt}/files/{category}/{name...}"`,
			`internal/agentapi/server.go Handler "POST " + Prefix + "/attempts/{attempt}/finish"`,
			`internal/agentapi/server.go Handler Prefix + "/attempts/{attempt}/llm/{path...}"`,
			`internal/agentapi/server.go Handler Prefix + "/attempts/{attempt}/mcp/{server}"`,
			// Not the server's: the agent's way up for a container, and what
			// the runner in a container takes from its agent.
			`internal/agent/agent.go uplink "/llm/"`,
			`internal/agent/agent.go uplink "/mcp/"`,
			"internal/agent/agent.go uplink egress.Path",
			`internal/runner/archive.go archiveHandlers "POST /v1/workspace"`,
			`internal/runner/runner.go control "POST /v1/start"`,
			`internal/runner/runner.go control "POST /v1/stop"`,
			`internal/runner/state.go stateHandlers "PUT /v1/state/{kind}"`,
			`internal/runner/state.go stateHandlers "POST /v1/state/{kind}"`,
			// The web interface's files.
			`internal/app/app.go routes "/"`,
		},
	}
	used := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/store/") || strings.HasPrefix(rel, "internal/storetest/") {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			called := map[ast.Expr]bool{}
			for _, decl := range f.Decls {
				where := rel
				if fn, ok := decl.(*ast.FuncDecl); ok {
					where += " " + fn.Name.Name
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok {
						called[call.Fun] = true
					}
					what, place := use(n), where
					if pattern := changingRoute(n); pattern != "" {
						what, place = "route", where+" "+pattern
					}
					if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Write" && !called[sel] {
						what = "Write as a value"
					}
					if what == "" {
						return true
					}
					used[what+" "+place] = true
					if !slices.Contains(allowed[what], place) {
						t.Errorf("%s: %s: %s is not listed; a change goes through store.Store.Tx with its request's context",
							fset.Position(n.Pos()), place, what)
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for what, places := range allowed {
		for _, p := range places {
			if !used[what+" "+p] {
				t.Errorf("%s no longer uses %s; remove it from the list", p, what)
			}
		}
	}
}

// use names what n does past Store.Tx or its check of the caller, if anything.
func use(n ast.Node) string {
	switch n := n.(type) {
	case *ast.CallExpr:
		if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "new" && len(n.Args) == 1 && isRequest(n.Args[0]) {
			return "fresh context"
		}
		if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
			switch {
			case sel.Sel.Name == "Write" && len(n.Args) == 0:
				return "Write()"
			case sel.Sel.Name == "NewRequest" && isPackage(sel.X, "http", "httptest"):
				return "fresh context" // the new request's
			}
		}
	case *ast.CompositeLit:
		if isRequest(n.Type) {
			return "fresh context"
		}
	case *ast.ValueSpec:
		if isRequest(n.Type) {
			return "fresh context"
		}
	case *ast.SelectorExpr:
		switch name := n.Sel.Name; {
		case name == "DB":
			return "DB"
		case isPackage(n.X, "context") && (name == "Background" || name == "TODO"):
			return "fresh context"
		case isPackage(n.X, "store") && (name == "FollowUp" || name == "Require"):
			return name
		}
	}
	return ""
}

// isRequest reports whether x is the type http.Request.
func isRequest(x ast.Expr) bool {
	sel, ok := x.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Request" && isPackage(sel.X, "http")
}

func isPackage(x ast.Expr, names ...string) bool {
	id, ok := x.(*ast.Ident)
	return ok && slices.Contains(names, id.Name)
}

// changingRoute returns the pattern of a route n registers for more than
// reading, or "".
func changingRoute(n ast.Node) string {
	call, ok := n.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc" {
		return ""
	}
	first := call.Args[0]
	for b, ok := first.(*ast.BinaryExpr); ok; b, ok = first.(*ast.BinaryExpr) {
		first = b.X
	}
	if lit, ok := first.(*ast.BasicLit); ok && (strings.HasPrefix(lit.Value, `"GET `) || strings.HasPrefix(lit.Value, `"HEAD `)) {
		return ""
	}
	return types.ExprString(call.Args[0])
}
