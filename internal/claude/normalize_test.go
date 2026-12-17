package claude

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/claude/transcript"

	"github.com/aurimasniekis/go-foreman/internal/event"
)

// testdata/session.jsonl was written by Claude Code 2.1.351 in a Foreman
// container against a scripted API. Records with Claude Code's own prompt text
// were removed.
func recorded(t *testing.T) []event.Draft {
	t.Helper()
	f, err := os.Open("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var n Normalizer
	var out []event.Draft
	for r, err := range transcript.NewScanner(f, 0).All() {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n.Feed(r)...)
	}
	return out
}

func find[T any](t *testing.T, ds []event.Draft, typ event.Type, correlation string) T {
	t.Helper()
	for _, d := range ds {
		if d.Type == typ && d.Correlation == correlation {
			return d.Payload.(T)
		}
	}
	t.Fatalf("no %s event for %q", typ, correlation)
	panic("unreachable")
}

func TestRecordedSession(t *testing.T) {
	ds := recorded(t)
	var order []string
	for _, d := range ds {
		if d.Type != event.TypeUsage {
			order = append(order, string(d.Type))
		}
	}
	turn := []string{"message", "tool.call", "tool.result"}
	want := slices.Concat([]string{"prompt"}, turn, turn, turn, turn, []string{"message"})
	if !slices.Equal(order, want) {
		t.Fatalf("events: %v\nwant: %v", order, want)
	}

	bash := find[event.ToolCall](t, ds, event.TypeToolCall, "toolu_0")
	if bash.Kind != event.ToolCommand || !strings.HasPrefix(bash.Title, "id; echo hello") {
		t.Errorf("command: %+v", bash)
	}
	if r := find[event.ToolResult](t, ds, event.TypeToolResult, "toolu_0"); r.Status != event.ToolOK || !strings.Contains(r.Output.Text, "hello") || r.DurationMS <= 0 {
		t.Errorf("command result: %+v", r)
	}
	w := find[event.ToolResult](t, ds, event.TypeToolResult, "toolu_1")
	if w.File == nil || !w.File.Created || w.File.Path != "/output/report.md" || w.File.Added != 3 || w.File.Removed != 0 {
		t.Errorf("written file: %+v", w.File)
	}
	if r := find[event.ToolResult](t, ds, event.TypeToolResult, "toolu_2"); r.Status != event.ToolDenied {
		t.Errorf("the denied call is shown as %q", r.Status)
	}
	if c := find[event.ToolCall](t, ds, event.TypeToolCall, "toolu_3"); c.Kind != event.ToolResults || c.Tool != "submit_result" {
		t.Errorf("result tool: %+v", c)
	}
	last := ds[len(ds)-1].Payload.(event.Usage)
	if got := last.Models["claude-sonnet-5-5"]; !last.Final || got.Input != 7000 || got.Output != 350 || got.CacheRead != 140 || got.CacheWrite != 70 {
		t.Errorf("final usage: %+v", last)
	}
}

func feed(t *testing.T, n *Normalizer, record map[string]any) []event.Draft {
	t.Helper()
	b, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var out []event.Draft
	for r, err := range transcript.NewScanner(strings.NewReader(string(b)+"\n"), 0).All() {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n.Feed(r)...)
	}
	return out
}

func toolResult(content any, use any, isError bool) map[string]any {
	return map[string]any{"type": "user", "toolUseResult": use, "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": content, "is_error": isError},
	}}}
}

func TestEditShowsDiff(t *testing.T) {
	var n Normalizer
	lines := []string{" a", "-b", "+c", "+d"}
	ds := feed(t, &n, toolResult("updated", map[string]any{"filePath": "/workspace/x.go", "structuredPatch": []any{
		map[string]any{"oldStart": 3, "oldLines": 2, "newStart": 3, "newLines": 3, "lines": lines},
	}}, false))
	f := find[event.ToolResult](t, ds, event.TypeToolResult, "t1").File
	if f == nil || f.Created || f.Added != 2 || f.Removed != 1 || len(f.Hunks) != 1 || f.Hunks[0].OldStart != 3 || !slices.Equal(f.Hunks[0].Lines, lines) {
		t.Errorf("diff: %+v", f)
	}
}

func TestHugeContentIsCut(t *testing.T) {
	var n Normalizer
	text := strings.Repeat("ą", event.MaxText) // two bytes each, so the cut falls inside the text
	ds := feed(t, &n, toolResult(text, map[string]any{"filePath": "/x", "type": "create", "content": strings.Repeat("l\n", 3*maxDiffLines), "structuredPatch": []any{}}, false))
	r := find[event.ToolResult](t, ds, event.TypeToolResult, "t1")
	if len(r.Output.Text) > event.MaxText || r.Output.Size != len(text) || strings.ContainsRune(r.Output.Text, '\uFFFD') {
		t.Errorf("text cut to %d of %d", len(r.Output.Text), r.Output.Size)
	}
	if !r.File.Cut || r.File.Added != 3*maxDiffLines || len(r.File.Hunks[0].Lines) != maxDiffLines {
		t.Errorf("diff: cut %v, added %d, shown %d", r.File.Cut, r.File.Added, len(r.File.Hunks[0].Lines))
	}
}

func TestOddRecordsDoNotPanic(t *testing.T) {
	var n Normalizer
	for _, content := range []any{nil, 7, "text", []any{1, nil}, []any{map[string]any{"type": "tool_use", "input": "x"}}} {
		for _, typ := range []string{"user", "assistant", "other"} {
			feed(t, &n, map[string]any{"type": typ, "toolUseResult": 5, "message": map[string]any{"role": typ, "content": content}})
		}
	}
	if ds := feed(t, &n, toolResult("no", "Error: no", true)); find[event.ToolResult](t, ds, event.TypeToolResult, "t1").Status != event.ToolFailed {
		t.Error("a failed call is not shown as failed")
	}
}
