package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Results takes what the runtime submits, checks it and keeps a copy that the
// runtime cannot change unnoticed: the server verifies checksum and content
// again.
type Results struct {
	want   spec.Result
	dir    string   // where accepted copies go
	roots  []string // where submitted files may come from
	schema *jsonschema.Resolved

	mu     sync.Mutex
	events []event.Draft
	files  []spec.File
	failed string
}

// NewResults prepares the store in dir for files below roots.
func NewResults(want spec.Result, dir string, roots []string) (*Results, error) {
	r := &Results{want: want, dir: dir, roots: roots, files: []spec.File{}}
	if want.Type == spec.ResultJSON && len(want.Schema) > 0 {
		s, err := ResolveSchema(want.Schema)
		if err != nil {
			return nil, err
		}
		r.schema = s
	}
	return r, os.MkdirAll(dir, 0o700)
}

// ResolveSchema parses a JSON Schema. References to other documents are
// refused.
func ResolveSchema(raw json.RawMessage) (*jsonschema.Resolved, error) {
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("invalid JSON Schema: %w", err)
	}
	res, err := s.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON Schema: %w", err)
	}
	return res, nil
}

// rejection tells the runtime what to correct.
type rejection struct{ problems []string }

func (r *rejection) Error() string { return strings.Join(r.problems, "\n") }

func reject(format string, args ...any) error {
	return &rejection{[]string{fmt.Sprintf(format, args...)}}
}

// Missing says what is still needed, or nothing when the result is complete.
func (r *Results) Missing() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	has := func(name string) bool {
		return slices.ContainsFunc(r.files, func(f spec.File) bool { return f.Name == name })
	}
	for _, name := range r.want.Required {
		if !has(name) {
			out = append(out, "the file "+name)
		}
	}
	if len(r.files) == 0 && len(out) == 0 {
		switch r.want.Type {
		case spec.ResultNone:
		case spec.ResultFile, spec.ResultFiles:
			out = append(out, "a file, submitted with submit_file")
		case spec.ResultReport:
			out = append(out, "a report, submitted with submit_report")
		default:
			out = append(out, "a "+r.want.Type+" result, submitted with submit_result")
		}
	}
	return out
}

// Failure is the reason the runtime gave with report_failure.
func (r *Results) Failure() string { r.mu.Lock(); defer r.mu.Unlock(); return r.failed }

func (r *Results) note(t event.Type, s event.Submission) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event.Draft{Time: time.Now(), Type: t, Source: event.SourceRunner, Payload: s})
}

// Events returns what happened to submissions since the last call. The
// runtime records it after the calls that caused it, which it learns of later.
func (r *Results) Events() []event.Draft {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

// Files lists the accepted submissions.
func (r *Results) Files() []spec.File { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.files) }

// Open opens the copy of an accepted submission.
func (r *Results) Open(name string) (*os.File, error) {
	for _, f := range r.Files() {
		if f.Name == name {
			return os.Open(r.blob(name))
		}
	}
	return nil, os.ErrNotExist
}

func (r *Results) blob(name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(r.dir, hex.EncodeToString(sum[:]))
}

// CleanName checks the name of a result file: a relative path without
// surprises on any operating system.
func CleanName(name string) (string, error) {
	switch {
	case name == "" || len(name) > 200 || !utf8.ValidString(name):
		return "", errors.New("the name must be 1 to 200 bytes of UTF-8")
	case name == "." || name != path.Clean(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:"):
		return "", fmt.Errorf("%q is not a plain relative path", name)
	case strings.ContainsFunc(name, func(c rune) bool { return c < ' ' || c == 0x7f }):
		return "", errors.New("the name contains control characters")
	}
	return name, nil
}

func (r *Results) put(f spec.File, src io.Reader) (spec.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	left, kept := r.want.MaxBytes, 0
	for _, o := range r.files {
		if o.Name != f.Name {
			left -= o.Size
			kept++
		}
	}
	if kept >= r.want.MaxFiles {
		return f, reject("at most %d files may be submitted", r.want.MaxFiles)
	}
	tmp, err := os.CreateTemp(r.dir, "new-*")
	if err != nil {
		return f, err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	if f.Size, err = io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, left+1)); err != nil {
		return f, err
	}
	if f.Size > left {
		return f, reject("the result is too large: all submissions together may have %d bytes", r.want.MaxBytes)
	}
	f.SHA256 = hex.EncodeToString(h.Sum(nil))
	if err := errors.Join(tmp.Sync(), os.Rename(tmp.Name(), r.blob(f.Name))); err != nil {
		return f, err
	}
	r.files = append(slices.DeleteFunc(r.files, func(o spec.File) bool { return o.Name == f.Name }), f)
	return f, nil
}

// SubmitValue takes a text, Markdown or JSON result.
func (r *Results) SubmitValue(raw json.RawMessage) (spec.File, error) {
	f := spec.File{Kind: r.want.Type}
	var body []byte
	switch r.want.Type {
	case spec.ResultJSON:
		v, err := decodeStrict(raw)
		if err != nil {
			return f, reject("the result is not valid JSON: %v", err)
		}
		if r.schema != nil {
			if err := r.schema.Validate(v); err != nil {
				return f, reject("the result does not match the JSON Schema: %v", err)
			}
		}
		if body, err = json.MarshalIndent(v, "", "  "); err != nil {
			return f, err
		}
		f.Name, f.MediaType = "result.json", "application/json"
	case spec.ResultText, spec.ResultMarkdown:
		var s string
		if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
			return f, reject("the result must be a text that is not empty")
		}
		body, f.Name, f.MediaType = []byte(s), "result.txt", "text/plain; charset=utf-8"
		if r.want.Type == spec.ResultMarkdown {
			f.Name, f.MediaType = "result.md", "text/markdown; charset=utf-8"
		}
	default:
		return f, reject("this task does not take a value as its result")
	}
	return r.put(f, bytes.NewReader(body))
}

func decodeStrict(raw []byte) (any, error) {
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

// openBelow opens a regular file below one of the roots. os.Root keeps every
// step, also through symbolic links, inside the root.
func (r *Results) openBelow(p string) (*os.File, string, error) {
	for _, dir := range r.roots {
		rel := p
		if filepath.IsAbs(p) {
			var err error
			if rel, err = filepath.Rel(dir, p); err != nil || !filepath.IsLocal(rel) {
				continue
			}
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, "", err
		}
		info, err := root.Stat(rel)
		if err == nil && !info.Mode().IsRegular() {
			err = errors.New("not a regular file")
		}
		var f *os.File
		if err == nil {
			f, err = root.Open(rel)
		}
		_ = root.Close()
		switch {
		case err == nil:
			return f, filepath.ToSlash(rel), nil
		case errors.Is(err, os.ErrNotExist) && !filepath.IsAbs(p):
			continue
		default:
			return nil, "", reject("cannot use %s: %v", p, err)
		}
	}
	return nil, "", reject("there is no file %s below %s", p, strings.Join(r.roots, " or "))
}

// SubmitFile takes a file the runtime wrote.
func (r *Results) SubmitFile(p, name, description, kind string) (spec.File, error) {
	out := spec.File{Kind: kind, Description: description}
	src, rel, err := r.openBelow(p)
	if err != nil {
		return out, err
	}
	defer func() { _ = src.Close() }()
	if name == "" {
		name = rel
	}
	if out.Name, err = CleanName(name); err != nil {
		return out, reject("%v", err)
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(src, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return out, err
	}
	if n == 0 {
		return out, reject("the file %s is empty", p)
	}
	if out.MediaType = mime.TypeByExtension(path.Ext(out.Name)); out.MediaType == "" {
		out.MediaType = http.DetectContentType(head[:n])
	}
	if ext := path.Ext(out.Name); ext == ".md" || ext == ".markdown" {
		out.MediaType = "text/markdown; charset=utf-8"
	}
	return r.put(out, io.MultiReader(bytes.NewReader(head[:n]), src))
}

// answer turns the outcome of a submission into what the model and the event
// feed see.
func (r *Results) answer(f spec.File, err error) (*mcp.CallToolResult, any, error) {
	var rej *rejection
	if errors.As(err, &rej) {
		r.note(event.TypeResultRejected, event.Submission{Kind: f.Kind, Name: f.Name, Problems: rej.problems})
		return say(true, "Rejected. "+rej.Error()+"\nCorrect this and submit again."), nil, nil
	}
	if err != nil {
		return say(true, "Foreman could not store the submission: "+err.Error()), nil, nil //nolint:nilerr // the model gets the error
	}
	r.note(event.TypeResultAccepted, event.Submission{Kind: f.Kind, Name: f.Name, Size: f.Size})
	msg := fmt.Sprintf("Accepted %s (%d bytes).", f.Name, f.Size)
	if m := r.Missing(); len(m) > 0 {
		msg += " Still needed: " + strings.Join(m, ", ") + "."
	} else {
		msg += " The result is complete. Finish your turn."
	}
	return say(false, msg), nil, nil
}

func say(isError bool, text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: isError, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// Server returns the MCP server with the tools this task needs.
func (r *Results) Server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "foreman", Version: "1"}, nil)
	type valueInput struct {
		Result any `json:"result" jsonschema:"the complete final result"`
	}
	type textInput struct {
		Result string `json:"result" jsonschema:"the complete final result"`
	}
	type fileInput struct {
		Path        string `json:"path" jsonschema:"path of a file below /output or /workspace"`
		Name        string `json:"name,omitempty" jsonschema:"name in the result; default: the relative path"`
		Description string `json:"description,omitempty" jsonschema:"one line about the file"`
	}
	type failInput struct {
		Reason string `json:"reason" jsonschema:"why the task cannot be completed, and what was tried"`
	}
	value := func(v any) (*mcp.CallToolResult, any, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, nil, err
		}
		return r.answer(r.SubmitValue(raw))
	}
	switch r.want.Type {
	case spec.ResultJSON:
		tool := &mcp.Tool{Name: "submit_result", Description: "Submit the final JSON result of the task. It is validated; correct it and submit again when it is rejected. The last accepted submission counts."}
		if len(r.want.Schema) > 0 {
			tool.Description += " The value of result must match this JSON Schema: " + string(r.want.Schema)
		}
		mcp.AddTool(s, tool, func(_ context.Context, _ *mcp.CallToolRequest, in valueInput) (*mcp.CallToolResult, any, error) {
			return value(in.Result)
		})
	case spec.ResultText, spec.ResultMarkdown:
		mcp.AddTool(s, &mcp.Tool{Name: "submit_result", Description: "Submit the final " + r.want.Type + " result of the task. The last accepted submission counts."},
			func(_ context.Context, _ *mcp.CallToolRequest, in textInput) (*mcp.CallToolResult, any, error) {
				return value(in.Result)
			})
	case spec.ResultReport:
		mcp.AddTool(s, &mcp.Tool{Name: "submit_report", Description: "Submit the final report, a Markdown or HTML file you wrote below /output."},
			func(_ context.Context, _ *mcp.CallToolRequest, in fileInput) (*mcp.CallToolResult, any, error) {
				return r.answer(r.SubmitFile(in.Path, in.Name, in.Description, "report"))
			})
	}
	if r.want.Type != spec.ResultNone {
		mcp.AddTool(s, &mcp.Tool{Name: "submit_file", Description: "Submit a file you wrote below /output or /workspace as part of the result. Submitting the same name again replaces it."},
			func(_ context.Context, _ *mcp.CallToolRequest, in fileInput) (*mcp.CallToolResult, any, error) {
				return r.answer(r.SubmitFile(in.Path, in.Name, in.Description, "file"))
			})
	}
	mcp.AddTool(s, &mcp.Tool{Name: "report_failure", Description: "Report that the task cannot be completed. Use it instead of guessing or asking; nobody will answer. It ends the run as failed."},
		func(_ context.Context, _ *mcp.CallToolRequest, in failInput) (*mcp.CallToolResult, any, error) {
			if strings.TrimSpace(in.Reason) == "" {
				return say(true, "A reason is required."), nil, nil
			}
			r.mu.Lock()
			r.failed = in.Reason
			r.mu.Unlock()
			return say(false, "Recorded. Finish your turn."), nil, nil
		})
	return s
}
