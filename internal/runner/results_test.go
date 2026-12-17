package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

func newResults(t *testing.T, want spec.Result) (r *Results, output string) {
	t.Helper()
	dir := t.TempDir()
	output = filepath.Join(dir, "output")
	if err := os.MkdirAll(output, 0o700); err != nil {
		t.Fatal(err)
	}
	if want.MaxBytes == 0 {
		want.MaxBytes = 1 << 20
	}
	if want.MaxFiles == 0 {
		want.MaxFiles = 5
	}
	r, err := NewResults(want, filepath.Join(dir, "results"), []string{output}, func(event.Draft) {})
	if err != nil {
		t.Fatal(err)
	}
	return r, output
}

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func rejected(err error) bool { var r *rejection; return errors.As(err, &r) }

func TestJSONResultIsValidated(t *testing.T) {
	r, _ := newResults(t, spec.Result{Type: spec.ResultJSON, Schema: json.RawMessage(
		`{"type":"object","required":["count"],"properties":{"count":{"type":"integer","minimum":1}},"additionalProperties":false}`)})
	for _, bad := range []string{``, `{`, `{} {}`, `{}`, `{"count":0}`, `{"count":"1"}`, `{"count":1,"x":2}`} {
		if _, err := r.SubmitValue(json.RawMessage(bad)); !rejected(err) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if len(r.Missing()) != 1 {
		t.Error("the result counts as complete before a valid submission")
	}
	if _, err := r.SubmitValue(json.RawMessage(`{"count":3}`)); err != nil || len(r.Missing()) != 0 {
		t.Errorf("valid submission: %v, missing %v", err, r.Missing())
	}
	if _, err := r.SubmitValue(json.RawMessage(`{"count":4}`)); err != nil || len(r.Files()) != 1 {
		t.Errorf("a second submission must replace the first: %v, %v", err, r.Files())
	}
}

func TestFilesCannotLeaveTheOutput(t *testing.T) {
	r, out := newResults(t, spec.Result{Type: spec.ResultFiles})
	secret := write(t, filepath.Dir(out), "secret", "top secret")
	if err := errors.Join(os.Symlink(secret, filepath.Join(out, "link")), os.Symlink("..", filepath.Join(out, "up")), os.Mkdir(filepath.Join(out, "dir"), 0o700)); err != nil {
		t.Fatal(err)
	}
	write(t, out, "empty", "")
	for _, p := range []string{secret, "../secret", filepath.Join(out, "..", "secret"), "link", "up/secret", "dir", "missing", "empty", "/etc/passwd"} {
		if f, err := r.SubmitFile(p, "", "", "file"); !rejected(err) {
			t.Errorf("%s was accepted as %+v, %v", p, f, err)
		}
	}
	write(t, out, "ok.md", "# ok")
	for _, name := range []string{"../x", "/x", "a/../b", "a//b", `a\b`, "c:x", "a\nb", "."} {
		if _, err := r.SubmitFile("ok.md", name, "", "file"); !rejected(err) {
			t.Errorf("the name %q was accepted: %v", name, err)
		}
	}
	f, err := r.SubmitFile(filepath.Join(out, "ok.md"), "", "", "file")
	if err != nil || f.Name != "ok.md" || !strings.HasPrefix(f.MediaType, "text/markdown") {
		t.Fatalf("%+v, %v", f, err)
	}
	write(t, out, "ok.md", "changed afterwards")
	src, err := r.Open("ok.md")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if b, _ := io.ReadAll(src); string(b) != "# ok" {
		t.Errorf("the accepted copy changed to %q", b)
	}
}

func TestResultLimits(t *testing.T) {
	r, out := newResults(t, spec.Result{Type: spec.ResultFiles, MaxBytes: 10, MaxFiles: 2, Required: []string{"a"}})
	write(t, out, "a", "123456")
	write(t, out, "b", "12345")
	write(t, out, "c", "1")
	if _, err := r.SubmitFile("b", "", "", "file"); err != nil || !slices.Equal(r.Missing(), []string{"the file a"}) {
		t.Fatalf("%v, missing %v", err, r.Missing())
	}
	if _, err := r.SubmitFile("a", "", "", "file"); !rejected(err) {
		t.Errorf("more bytes than allowed: %v", err)
	}
	write(t, out, "a", "12345")
	if _, err := r.SubmitFile("a", "", "", "file"); err != nil || len(r.Missing()) != 0 {
		t.Errorf("%v, missing %v", err, r.Missing())
	}
	if _, err := r.SubmitFile("c", "", "", "file"); !rejected(err) {
		t.Errorf("more files than allowed: %v", err)
	}
}

func TestJournal(t *testing.T) {
	j, err := OpenJournal(filepath.Join(t.TempDir(), "events"), func(s string) string { return strings.ReplaceAll(s, "hunter2", "[REDACTED]") })
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if err := j.Add(event.Draft{Type: event.TypeLog, Payload: event.Log{Message: strings.Repeat("hunter2 ", i+1)}}); err != nil {
			t.Fatal(err)
		}
	}
	lines, last, err := j.Next(t.Context(), 2)
	if err != nil || last != 5 || strings.Contains(string(lines), "hunter2") {
		t.Fatalf("last %d, %v: %s", last, err, lines)
	}
	if es, err := Decode(lines); err != nil || len(es) != 3 || es[0].Seq != 3 || es[2].Seq != 5 {
		t.Fatalf("%+v, %v", es, err)
	}
	if _, _, err := j.Next(t.Context(), 9); err == nil {
		t.Error("a position after the end was accepted")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := j.Next(ctx, 5); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting at the end: %v", err)
	}
	go func() { _ = j.Add(event.Draft{Type: event.TypeLog, Payload: event.Log{}}); j.Close() }()
	if _, last, err := j.Next(t.Context(), 5); err != nil || last != 6 {
		t.Errorf("woken with %d, %v", last, err)
	}
	if _, _, err := j.Next(t.Context(), 6); !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %v", err)
	}
}
