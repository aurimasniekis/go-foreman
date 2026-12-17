package demo_test

import (
	"net/http"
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
	if got := last(demo.Script(map[string]string{"mcp__foreman__submit_report": ""})); got != "mcp__foreman__submit_report" {
		t.Errorf("report: %s", got)
	}
	json := demo.Script(map[string]string{"mcp__foreman__submit_result": "Submit the final JSON result of the task."})
	if in, _ := json[1].Input.(map[string]any); in == nil || in["result"] == nil {
		t.Errorf("json: %+v", json[1])
	}
	md := demo.Script(map[string]string{"mcp__foreman__submit_result": "Submit the final markdown result of the task."})
	if in, _ := md[1].Input.(map[string]any); in == nil {
		t.Errorf("markdown: %+v", md[1])
	} else if _, ok := in["result"].(string); !ok {
		t.Errorf("markdown result is not text: %+v", in)
	}
	if s := demo.Script(map[string]string{}); len(s) != 2 {
		t.Errorf("no result: %+v", s)
	}
}
