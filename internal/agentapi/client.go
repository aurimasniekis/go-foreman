package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Client calls the server for an agent.
type Client struct {
	// Base is the server's address, such as https://foreman.example.com.
	Base  string
	Token string
	HTTP  *http.Client
}

// Error is a refusal by the server.
type Error struct {
	Status int
	Problem
}

func (e *Error) Error() string { return fmt.Sprintf("server: %d %s: %s", e.Status, e.Code, e.Message) }

// Superseded reports whether the server no longer counts the attempt as the
// agent's: its container should go.
func Superseded(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == "superseded" || e.Status == http.StatusConflict && e.Code == "conflict")
}

// Permanent reports whether repeating the call cannot help.
func Permanent(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status >= 400 && e.Status < 500 && e.Status != http.StatusTooManyRequests && e.Status != http.StatusRequestTimeout
}

func (c *Client) url(path string) string { return strings.TrimRight(c.Base, "/") + Prefix + path }

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, header http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if req.Header.Get("Content-Type") == "" && body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		e := &Error{Status: res.StatusCode}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if json.Unmarshal(b, &e.Problem) != nil || e.Code == "" {
			e.Code, e.Message = http.StatusText(res.StatusCode), strings.TrimSpace(string(b))
		}
		return e
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, path, bytes.NewReader(b), nil, out)
}

// Sync reports what the agent has and returns what it should have.
func (c *Client) Sync(ctx context.Context, req SyncRequest) (SyncResponse, error) {
	var out SyncResponse
	return out, c.post(ctx, "/sync", req, &out)
}

func attempt(id string) string { return "/attempts/" + url.PathEscape(id) }

// Progress moves an attempt forward.
func (c *Client) Progress(ctx context.Context, attemptID string, req ProgressRequest) error {
	return c.post(ctx, attempt(attemptID)+"/progress", req, nil)
}

// Events sends runner events and returns the newest one the server holds.
func (c *Client) Events(ctx context.Context, attemptID string, events []event.Event) (int64, error) {
	var out EventsResponse
	return out.LastEvent, c.post(ctx, attempt(attemptID)+"/events", EventsRequest{Events: events}, &out)
}

// Terminal ships terminal records and returns how far the server stored them.
func (c *Client) Terminal(ctx context.Context, attemptID string, recs []recording.Record) (uint64, error) {
	var out TerminalResponse
	return out.Stored, c.post(ctx, attempt(attemptID)+"/terminal", TerminalRequest{Records: recs}, &out)
}

// Upload sends a file of an attempt.
func (c *Client) Upload(ctx context.Context, attemptID, category string, f spec.File, body io.Reader) error {
	h := http.Header{}
	h.Set(HeaderSHA256, f.SHA256)
	h.Set(HeaderKind, f.Kind)
	if f.Description != "" {
		h.Set(HeaderDescription, f.Description)
	}
	if f.MediaType != "" {
		h.Set("Content-Type", f.MediaType)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	segments := strings.Split(f.Name, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url(attempt(attemptID)+"/files/"+category+"/"+strings.Join(segments, "/")), body)
	if err != nil {
		return err
	}
	req.ContentLength = f.Size
	req.Header = h
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		e := &Error{Status: res.StatusCode}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if json.Unmarshal(b, &e.Problem) != nil {
			e.Message = string(b)
		}
		return e
	}
	return nil
}

// Finish ends an attempt.
func (c *Client) Finish(ctx context.Context, attemptID string, out spec.Outcome) (runs.Run, error) {
	var r runs.Run
	return r, c.post(ctx, attempt(attemptID)+"/finish", FinishRequest{Outcome: out}, &r)
}

// LLM forwards a runner's model request to the server's broker, as the agent.
// path is the provider path, such as /v1/messages.
func (c *Client) LLM(ctx context.Context, attemptID string, r *http.Request, path string) (*http.Response, error) {
	return c.relay(ctx, attemptID, "/llm"+path, r)
}

// MCP relays a request of the runtime to the MCP gateway for a server; the
// caller has checked the slug.
func (c *Client) MCP(ctx context.Context, attemptID, server string, r *http.Request) (*http.Response, error) {
	return c.relay(ctx, attemptID, "/mcp/"+server, r)
}

func (c *Client) relay(ctx context.Context, attemptID, path string, r *http.Request) (*http.Response, error) {
	target := c.url(attempt(attemptID) + path)
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	// The server's own address, an attempt and a path the caller has
	// checked.
	req, err := http.NewRequestWithContext(ctx, r.Method, target, r.Body) //nolint:gosec // see above
	if err != nil {
		return nil, err
	}
	req.ContentLength = r.ContentLength
	for k, v := range r.Header {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "cookie", "host", "connection", "proxy-authorization", "origin", "sec-fetch-site":
		default:
			req.Header[k] = v
		}
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	return c.HTTP.Do(req) //nolint:gosec // as above
}
