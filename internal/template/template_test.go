package template_test

import (
	"reflect"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/template"
)

func TestRender(t *testing.T) {
	data := map[string]any{
		"input": map[string]any{"url": "https://x", "n": 3.0, "evil": "{{ input.url }}", "tags": []any{"a", "b"}},
		"event": map[string]any{"data": map[string]any{"feed-id": true}},
	}
	for in, want := range map[string]string{
		"Read {{ input.url }}, {{input.n}} times": "Read https://x, 3 times",
		"{{ input.missing }}!":                    "!",
		"{{ input.evil }}":                        "{{ input.url }}",
		"{{ input.tags.1 }}":                      "b",
		`\{{ input.url }}`:                        "{{ input.url }}",
		"{{ event.data.feed-id }}":                "true",
	} {
		if got := template.Render(in, data); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
	got := template.RenderValue(map[string]any{"n": "{{ input.n }}", "s": "n={{ input.n }}", "tags": "{{ input.tags }}", "gone": "{{ input.x }}", "fixed": 1.0}, data)
	if want := map[string]any{"n": 3.0, "s": "n=3", "tags": []any{"a", "b"}, "fixed": 1.0}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestVars(t *testing.T) {
	got, err := template.Vars(`{{ input.a }} {{input.b.c}} {{ input.a }} \{{ no }}`)
	if err != nil || !reflect.DeepEqual(got, []string{"input.a", "input.b.c"}) {
		t.Errorf("%v, %v", got, err)
	}
	for _, bad := range []string{"{{ }}", "{{ a b }}", "{{ env('X') }}", "{{ .x }}"} {
		if _, err := template.Vars(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
