// Package template fills {{ path.to.value }} placeholders. That is all it can
// do: there are no functions, conditions or access to anything but the data.
package template

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// path is a dotted name; parts may contain dashes, and are numbers in lists.
var placeholder = regexp.MustCompile(`\\?\{\{\s*([^{}]*?)\s*\}\}`) //nolint:gochecknoglobals // compiled once
var path = regexp.MustCompile(`^[A-Za-z_][\w-]*(\.[\w-]+)*$`)      //nolint:gochecknoglobals // compiled once

// Vars lists the distinct paths a text uses, in order. A malformed
// placeholder is an error. A backslash in front of {{ keeps it as it is.
func Vars(text string) ([]string, error) {
	var out []string
	for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
		switch {
		case m[0][0] == '\\':
		case !path.MatchString(m[1]):
			return nil, fmt.Errorf("%s is not a placeholder such as {{ input.name }}", m[0])
		case !slices.Contains(out, m[1]):
			out = append(out, m[1])
		}
	}
	return out, nil
}

// Lookup finds the value at a path.
func Lookup(data map[string]any, p string) (any, bool) {
	var cur any = data
	for part := range strings.SplitSeq(p, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[part]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

func show(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// Render fills a text. Values that are missing become empty; text is
// inserted as it is, and never looked at for placeholders again.
func Render(text string, data map[string]any) string {
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		if m[0] == '\\' {
			return m[1:]
		}
		v, _ := Lookup(data, placeholder.FindStringSubmatch(m)[1])
		return show(v)
	})
}

// RenderValue fills every text inside a JSON value. A text that is nothing but
// one placeholder becomes the value itself, with its type; when that value is
// missing, the field is left out.
func RenderValue(v any, data map[string]any) any {
	out, _ := renderValue(v, data)
	return out
}

func renderValue(v any, data map[string]any) (any, bool) {
	switch x := v.(type) {
	case string:
		if m := placeholder.FindStringSubmatch(x); m != nil && m[0] == strings.TrimSpace(x) && m[0][0] != '\\' {
			return Lookup(data, m[1])
		}
		return Render(x, data), true
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if r, ok := renderValue(e, data); ok {
				out[k] = r
			}
		}
		return out, true
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			if r, ok := renderValue(e, data); ok {
				out = append(out, r)
			}
		}
		return out, true
	}
	return v, true
}
