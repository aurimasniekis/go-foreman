// Package schema checks JSON against JSON Schemas and says which field is
// wrong.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

// Problem is one thing wrong with a document.
type Problem struct {
	Path    string `json:"path"` // such as feeds.0.url; empty for the whole document
	Message string `json:"message"`
}

// Error lists every problem found.
type Error struct{ Problems []Problem }

func (e *Error) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = strings.TrimPrefix(p.Path+": "+p.Message, ": ")
	}
	return strings.Join(parts, "; ")
}

// Schema is a compiled JSON Schema, draft 2020-12 or draft-07.
type Schema struct{ resolved *jsonschema.Resolved }

// Compile parses a schema. References to other documents are refused.
func Compile(raw json.RawMessage) (*Schema, error) {
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("not a JSON Schema: %w", err)
	}
	if err := checkTypes(&s); err != nil {
		return nil, err
	}
	r, err := s.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	if err != nil {
		return nil, fmt.Errorf("not a valid JSON Schema: %w", err)
	}
	return &Schema{r}, nil
}

// checkTypes refuses type names the library would silently never match.
func checkTypes(s *jsonschema.Schema) error {
	if s == nil {
		return nil
	}
	for _, t := range append([]string{s.Type}, s.Types...) {
		if t != "" && !slices.Contains([]string{"null", "boolean", "object", "array", "number", "string", "integer"}, t) {
			return fmt.Errorf("not a valid JSON Schema: unknown type %q", t)
		}
	}
	for _, m := range []map[string]*jsonschema.Schema{s.Properties, s.PatternProperties, s.Defs, s.Definitions} {
		for name, sub := range m {
			if err := checkTypes(sub); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	for _, sub := range slices.Concat([]*jsonschema.Schema{s.Items, s.AdditionalProperties}, s.AnyOf, s.OneOf, s.AllOf, s.PrefixItems) {
		if err := checkTypes(sub); err != nil {
			return err
		}
	}
	return nil
}

// CompileObject is Compile for a schema that must describe an object.
func CompileObject(raw json.RawMessage) (*Schema, error) {
	s, err := Compile(raw)
	if err != nil {
		return nil, err
	}
	if s.resolved.Schema().Type != "object" {
		return nil, errors.New(`the schema must have "type": "object"`)
	}
	return s, nil
}

// Empty accepts only an object without properties.
func Empty() *Schema {
	s, err := Compile(json.RawMessage(`{"type":"object","additionalProperties":false}`))
	if err != nil {
		panic(err)
	}
	return s
}

// Properties are the names of the declared top-level properties, and whether
// others may occur too.
func (s *Schema) Properties() (names []string, open bool) {
	root := s.resolved.Schema()
	extra := root.AdditionalProperties
	return slices.Sorted(maps.Keys(root.Properties)), extra == nil || extra.Not == nil
}

// Decode parses exactly one JSON value.
func Decode(raw []byte) (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return v, nil
}

// Check validates raw, fills in defaults and returns the result. A mismatch
// is an *Error.
func (s *Schema) Check(raw []byte) (any, error) {
	v, err := Decode(raw)
	if err != nil {
		return nil, &Error{[]Problem{{Message: "not valid JSON: " + err.Error()}}}
	}
	if err := s.resolved.ApplyDefaults(&v); err != nil {
		return nil, err
	}
	var c checker
	c.walk(s.resolved.Schema(), v, "")
	if err := s.resolved.Validate(v); err != nil && len(c.problems) == 0 {
		c.add("", "%s", trim(err.Error()))
	}
	if len(c.problems) > 0 {
		return nil, &Error{c.problems}
	}
	return v, nil
}

// trim drops the library's positions from a message.
func trim(s string) string {
	if i := strings.LastIndex(s, ": "); i >= 0 && strings.HasPrefix(s, "validating ") {
		return s[i+2:]
	}
	return s
}

type checker struct{ problems []Problem }

func (c *checker) add(path, format string, args ...any) {
	c.problems = append(c.problems, Problem{path, fmt.Sprintf(format, args...)})
}

func join(path, name string) string { return strings.TrimPrefix(path+"."+name, ".") }

// walk finds the field behind a problem. What it does not understand it leaves
// to the validation of the whole document, which alone decides.
func (c *checker) walk(s *jsonschema.Schema, v any, path string) {
	if s == nil || s.Ref != "" || s.DynamicRef != "" {
		return
	}
	switch val := v.(type) {
	case map[string]any:
		for _, name := range s.Required {
			if _, ok := val[name]; !ok {
				c.add(join(path, name), "is required")
			}
		}
		for _, name := range slices.Sorted(maps.Keys(val)) {
			if p, ok := s.Properties[name]; ok {
				c.walk(p, val[name], join(path, name))
			} else if s.AdditionalProperties != nil && s.AdditionalProperties.Not != nil && len(s.PatternProperties) == 0 {
				c.add(join(path, name), "is not a known field")
			}
		}
	case []any:
		for i, item := range val {
			if s.Items != nil {
				c.walk(s.Items, item, join(path, strconv.Itoa(i)))
			}
		}
	}
	own := s.CloneSchemas()
	own.Properties, own.PatternProperties, own.AdditionalProperties, own.Required, own.Items = nil, nil, nil, nil, nil
	own.Schema, own.ID, own.Defs, own.Definitions, own.Default = "", "", nil, nil, nil
	if r, err := own.Resolve(nil); err == nil {
		if err := r.Validate(v); err != nil {
			c.add(path, "%s", trim(err.Error()))
			return
		}
	}
	if text, ok := v.(string); ok {
		if msg := format(s.Format, text); msg != "" {
			c.add(path, "%s", msg)
		}
	}
}

// format checks the formats the input form offers; JSON Schema leaves them
// to the application.
func format(name, v string) string {
	ok := true
	switch name {
	case "uri", "url":
		u, err := url.Parse(v)
		ok = err == nil && u.IsAbs() && (u.Host != "" || u.Opaque != "")
	case "email":
		a, err := mail.ParseAddress(v)
		ok = err == nil && a.Address == v
	case "date":
		_, err := time.Parse(time.DateOnly, v)
		ok = err == nil
	case "date-time":
		_, err := time.Parse(time.RFC3339, v)
		ok = err == nil
	}
	if ok {
		return ""
	}
	return fmt.Sprintf("is not a valid %s", name)
}
