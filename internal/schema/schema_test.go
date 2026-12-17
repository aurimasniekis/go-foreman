package schema_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/schema"
)

const feed = `{
	"$schema": "https://json-schema.org/draft/2020-12/schema",
	"type": "object", "required": ["feed_url"], "additionalProperties": false,
	"properties": {
		"feed_url": {"type": "string", "format": "uri"},
		"limit": {"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
		"mode": {"enum": ["fast", "full"]},
		"tags": {"type": "array", "items": {"type": "string", "minLength": 2}},
		"owner": {"type": "object", "required": ["email"], "properties": {"email": {"type": "string", "format": "email"}}}
	}
}`

func TestCheck(t *testing.T) {
	s, err := schema.CompileObject(json.RawMessage(feed))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Check([]byte(`{"feed_url":"https://example.com/feed"}`))
	if want := map[string]any{"feed_url": "https://example.com/feed", "limit": 20.0}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("defaults: %v, %v", got, err)
	}
	for in, paths := range map[string][]string{
		`{`:                        {""},
		`[]`:                       {""},
		`{}`:                       {"feed_url"},
		`{"feed_url":"not a url"}`: {"feed_url"},
		`{"feed_url":"https://x.y","limit":0,"mode":"slow"}`: {"limit", "mode"},
		`{"feed_url":"https://x.y","limit":1.5}`:             {"limit"},
		`{"feed_url":"https://x.y","tags":["ok","x",3]}`:     {"tags.1", "tags.2"},
		`{"feed_url":"https://x.y","owner":{"email":"me"}}`:  {"owner.email"},
		`{"feed_url":"https://x.y","owner":{}}`:              {"owner.email"},
		`{"feed_url":"https://x.y","other":1}`:               {"other"},
	} {
		_, err := s.Check([]byte(in))
		var e *schema.Error
		if !errors.As(err, &e) {
			t.Errorf("%s: %v", in, err)
			continue
		}
		var got []string
		for _, p := range e.Problems {
			got = append(got, p.Path)
		}
		if !reflect.DeepEqual(got, paths) {
			t.Errorf("%s: %+v", in, e.Problems)
		}
	}
	if names, open := s.Properties(); open || len(names) != 5 {
		t.Errorf("%v, %v", names, open)
	}
}

func TestCompile(t *testing.T) {
	for _, bad := range []string{``, `[]`, `{"type":"string"}`, `{"type":"object","properties":{"a":{"type":"nope"}}}`, `{"type":"object","$ref":"https://example.com/x"}`, `{"type":"object","properties":{"a":{"type":"integer","default":"x"}}}`} {
		if _, err := schema.CompileObject(json.RawMessage(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
