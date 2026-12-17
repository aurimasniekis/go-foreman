package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Client talks to a runner from outside its container.
type Client struct{ http *http.Client }

// NewClient makes a client over the connections dial returns. Each must lead
// to the runner's control socket.
func NewClient(dial func(context.Context) (net.Conn, error)) *Client {
	return &Client{&http.Client{Transport: bridge.Transport(dial)}}
}

// Close ends the connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) do(ctx context.Context, method, path string, in any, header http.Header) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://runner/v1/"+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= http.StatusBadRequest {
		defer func() { _ = res.Body.Close() }()
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		return nil, &Error{res.StatusCode, strings.TrimSpace(string(msg))}
	}
	return res, nil
}

// Terminal returns the terminal records after a sequence number.
func (c *Client) Terminal(ctx context.Context, after uint64) (Terminal, error) {
	res, err := c.do(ctx, http.MethodGet, "terminal?after="+strconv.FormatUint(after, 10), nil, nil)
	if err != nil {
		return Terminal{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var t Terminal
	return t, json.NewDecoder(res.Body).Decode(&t)
}

// Error is a refusal by the runner.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("runner: %s (%d)", e.Message, e.Status) }

func (c *Client) status(ctx context.Context, method, path string, in any) (Status, error) {
	res, err := c.do(ctx, method, path, in, nil)
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var s Status
	return s, json.NewDecoder(res.Body).Decode(&s)
}

// Status asks how far the attempt is.
func (c *Client) Status(ctx context.Context) (Status, error) {
	return c.status(ctx, http.MethodGet, "status", nil)
}

// Start begins the attempt. It is safe to repeat.
func (c *Client) Start(ctx context.Context, req StartRequest) (Status, error) {
	return c.status(ctx, http.MethodPost, "start", req)
}

// Stop ends the attempt with an outcome.
func (c *Client) Stop(ctx context.Context, out spec.Outcome) error {
	_, err := c.status(ctx, http.MethodPost, "stop", out)
	return err
}

// maxLine bounds one event of a runner that may have been tampered with.
const maxLine = 4 << 20

// Events calls yield with each journal line after event number after, until
// the attempt has finished, yield fails or the connection breaks.
func (c *Client) Events(ctx context.Context, after int64, yield func(line []byte) error) error {
	res, err := c.do(ctx, http.MethodGet, "events?after="+strconv.FormatInt(after, 10), nil, nil)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		if err := yield(sc.Bytes()); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (c *Client) open(ctx context.Context, kind, name string, offset int64) (io.ReadCloser, error) {
	h := http.Header{}
	if offset > 0 {
		h.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	res, err := c.do(ctx, http.MethodGet, kind+"/"+strings.Join(parts, "/"), nil, h)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// File opens a submitted file from offset on.
func (c *Client) File(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	return c.open(ctx, "files", name, offset)
}

// Log opens one of Status.Logs from offset on.
func (c *Client) Log(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	return c.open(ctx, "logs", name, offset)
}
