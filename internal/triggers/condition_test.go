package triggers

import (
	"strings"
	"testing"
)

func TestConditionCompiles(t *testing.T) {
	for _, c := range []struct{ kind, src, err string }{
		{KindPulse, "event.data.value >= 30", ""},
		{KindPulse, `event.subject endsWith ".liked_count" && (event.data?.value ?? 0) >= 30`, ""},
		{KindWebhook, `payload.action == "opened" && headers["x-github-event"] == "issues"`, ""},
		{KindWebhook, `trigger.name != "" and query.mode in ["a", "b"]`, ""},
		{KindPulse, "payload.value > 1", "unknown name payload"},
		{KindWebhook, "event.data.value > 1", "unknown name event"},
		{KindPulse, `"opened"`, "expected bool"},
		{KindPulse, "event.data.value >=", "unexpected token"},
		{KindSchedule, "true", "only webhooks and Pulse triggers"},
		{KindPulse, strings.Repeat("a", MaxCondition+1), "at most"},
	} {
		_, err := compileCondition(c.kind, c.src)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s %q: %v", c.kind, c.src, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s %q: got %v, want %q", c.kind, c.src, err, c.err)
		}
	}
}

func TestConditionMatches(t *testing.T) {
	state := func(v any) map[string]any {
		return map[string]any{"event": map[string]any{"subject": "evt.pulse.state.changed.playhead.liked_count", "data": map[string]any{"name": "playhead.liked_count", "value": v}}}
	}
	for _, c := range []struct {
		src  string
		data map[string]any
		want bool
		err  string
	}{
		{"event.data.value >= 30", state(30.0), true, ""}, // JSON numbers are float64
		{"event.data.value >= 30", state(29.0), false, ""},
		{"event.data.value >= 30", state(nil), false, "invalid operation"},
		{"event.data.value >= 30", map[string]any{"event": map[string]any{"data": "text"}}, false, "cannot fetch"},
		// Known only when it runs: a value that is not true or false does not match.
		{"event.data.value", state(1.0), false, "type float64, not true or false"},
		{"event.data.value", state(true), true, ""},
		{"(event.data?.value ?? 0) >= 30", state(nil), false, ""},
		{"", state(1.0), true, ""},
	} {
		ok, err := matches(KindPulse, c.src, c.data)
		if ok != c.want || (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%q on %v: %v, %v", c.src, c.data, ok, err)
		}
	}
}

func TestCheckCondition(t *testing.T) {
	res, err := CheckCondition(ConditionCheck{Kind: KindWebhook, Condition: `payload.action == "opened"`, Data: map[string]any{"payload": map[string]any{"action": "opened"}}})
	if err != nil || !res.Matched {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := CheckCondition(ConditionCheck{Kind: KindWebhook, Condition: "nope >"}); err == nil {
		t.Fatal("a broken condition was accepted")
	}
}
