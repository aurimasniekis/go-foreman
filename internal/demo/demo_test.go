package demo_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/demo"
	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
)

func TestSeed(t *testing.T) {
	s := apptest.New(t)
	seeded, err := demo.Seed(t.Context(), s.App)
	if err != nil || !seeded {
		t.Fatalf("seeded %v: %v", seeded, err)
	}
	if again, err := demo.Seed(t.Context(), s.App); err != nil || again {
		t.Errorf("second seed: %v, %v", again, err)
	}
	tasks, err := s.Tasks.List(t.Context())
	if err != nil || len(tasks) != len(demo.Tasks()) {
		t.Errorf("%d tasks, %v", len(tasks), err)
	}
	for _, u := range demo.Users {
		s.SignIn(u.Username, demo.Password).Want(http.StatusOK, http.MethodGet, "/api/v1/auth/me", nil, nil)
	}
}

func TestDemoScript(t *testing.T) {
	last := func(s fakeclaude.Script) string { return s[len(s)-2].Tool }
	tools := func(m map[string]string) fakeclaude.Conversation { return fakeclaude.Conversation{Tools: m} }
	if got := last(demo.Script(tools(map[string]string{"mcp__foreman__submit_report": ""}))); got != "mcp__foreman__submit_report" {
		t.Errorf("report: %s", got)
	}
	json := demo.Script(tools(map[string]string{"mcp__foreman__submit_result": "Submit the final JSON result of the task."}))
	if in, _ := json[1].Input.(map[string]any); in == nil || in["result"] == nil {
		t.Errorf("json: %+v", json[1])
	}
	md := demo.Script(tools(map[string]string{"mcp__foreman__submit_result": "Submit the final markdown result of the task."}))
	if in, _ := md[1].Input.(map[string]any); in == nil {
		t.Errorf("markdown: %+v", md[1])
	} else if _, ok := in["result"].(string); !ok {
		t.Errorf("markdown result is not text: %+v", in)
	}
	if s := demo.Script(tools(map[string]string{})); len(s) != 2 {
		t.Errorf("no result: %+v", s)
	}
}

// A task that keeps memory and storage gets a note in each.
func TestDemoScriptKeeps(t *testing.T) {
	s := demo.Script(fakeclaude.Conversation{
		Tools:  map[string]string{"mcp__foreman__submit_report": ""},
		System: "- `/memory`: your memory of this task\n- `/storage`: files kept for this task's later runs",
	})
	var paths []string
	for _, st := range s {
		if in, ok := st.Input.(map[string]string); ok && (st.Tool == "Write" || st.Tool == "Read") {
			paths = append(paths, st.Tool+" "+in["file_path"])
		}
	}
	want := []string{"Read /foreman/input.json", "Read /memory/MEMORY.md", "Write /memory/MEMORY.md", "Read /storage/last-run.txt", "Write /storage/last-run.txt", "Write /output/report.md"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Errorf("steps: %v", paths)
	}
	if last := s[len(s)-2].Tool; last != "mcp__foreman__submit_report" {
		t.Errorf("last tool: %s", last)
	}
}
