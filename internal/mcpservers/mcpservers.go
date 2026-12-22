// Package mcpservers keeps the MCP servers runs may use. Foreman, not the run,
// talks to them: header values (their credentials) are sealed in the database
// and never reach a container, and a run sees only the tools its task allows.
package mcpservers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/mcpclient"
	"github.com/aurimasniekis/go-x/netpolicy"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Tool is one tool a server offers.
type Tool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty" doc:"The server says the tool changes nothing"`
}

// Server is an MCP server without its header values.
type Server struct {
	ID           string   `json:"id"`
	Slug         string   `json:"slug" doc:"The name runs and tasks use"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	URL          string   `json:"url" doc:"The streamable HTTP endpoint"`
	HeaderNames  []string `json:"header_names" doc:"Headers Foreman sends, such as Authorization; their values are never shown"`
	Enabled      bool     `json:"enabled"`
	AllowPrivate bool     `json:"allow_private" doc:"The server is on this machine or a private network"`
	// Tools are the tools the server offered when it was last reached.
	Tools     []Tool     `json:"tools"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// VersionOf is what a server's version covers: what a person changes, not
// what the last check of it found.
func (s Server) VersionOf() any {
	return struct {
		ID, Slug, Name, Description, URL string
		HeaderNames                      []string
		Enabled, AllowPrivate            bool
		Updated                          time.Time
	}{s.ID, s.Slug, s.Name, s.Description, s.URL, s.HeaderNames, s.Enabled, s.AllowPrivate, s.UpdatedAt}
}

// Input is a server to create or change.
type Input struct {
	Slug        string `json:"slug" maxLength:"40"`
	Name        string `json:"name" maxLength:"100"`
	Description string `json:"description,omitempty" maxLength:"1000"`
	URL         string `json:"url" maxLength:"500"`
	// Headers replace the stored ones when sent; leave out to keep them.
	Headers      map[string]string `json:"headers,omitempty" writeOnly:"true" doc:"Sent with every request, for example Authorization; replaces the stored headers when given"`
	Enabled      bool              `json:"enabled"`
	AllowPrivate bool              `json:"allow_private,omitempty"`
}

// Service manages MCP servers and keeps the client sessions to them.
type Service struct {
	st   *store.Store
	Pool *mcpclient.Pool
	log  *slog.Logger
}

// New returns the service. version is announced to the servers.
func New(st *store.Store, version string, log *slog.Logger) (*Service, error) {
	s := &Service{st: st, log: log}
	pool, err := mcpclient.NewPool(s.dial, mcpclient.WithClientInfo("foreman", version), mcpclient.WithLogger(log),
		mcpclient.WithCallTimeout(5*time.Minute))
	if err != nil {
		return nil, err
	}
	s.Pool = pool
	return s, nil
}

// Close ends every session.
func (s *Service) Close() { s.Pool.Close() }

func (s *Service) dial(_ context.Context, srv mcpclient.Server) (mcp.Transport, error) {
	var policy *netpolicy.Policy
	if strings.HasPrefix(srv.Revision, "private:") {
		p, _, err := netpolicy.TrustedEndpoint(srv.URL)
		if err != nil {
			return nil, err
		}
		policy = &p
	}
	return mcpclient.HTTPTransport(srv.URL, srv.Headers, policy)
}

const columns = `id, slug, name, description, url, header_names, enabled, allow_private, tools, checked_at, last_error, created_at, updated_at`

func scan(row func(...any) error) (Server, error) {
	var s Server
	var names, tools string
	var checked, created, updated int64
	err := row(&s.ID, &s.Slug, &s.Name, &s.Description, &s.URL, &names, &s.Enabled, &s.AllowPrivate, &tools, &checked, &s.LastError, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return s, apperr.New(apperr.CodeNotFound, "no such MCP server")
	}
	if err != nil {
		return s, err
	}
	if checked != 0 {
		t := sqlitedb.FromMillis(checked)
		s.CheckedAt = &t
	}
	s.CreatedAt, s.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	if err := json.Unmarshal([]byte(names), &s.HeaderNames); err != nil {
		return s, err
	}
	return s, json.Unmarshal([]byte(tools), &s.Tools)
}

// List returns every server by name.
func (s *Service) List(ctx context.Context) ([]Server, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM mcp_servers ORDER BY name`)
	return store.Collect(rows, err, func(r *sql.Rows) (Server, error) { return scan(r.Scan) })
}

// Get returns a server by ID or slug.
func (s *Service) Get(ctx context.Context, key string) (Server, error) {
	return scan(s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM mcp_servers WHERE id = ?1 OR slug = ?1`, key).Scan)
}

var (
	slugRE   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	headerRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// Forbidden headers are the transport's own.
var forbidden = []string{"content-type", "content-length", "host", "accept", "mcp-session-id", "mcp-protocol-version", "connection", "transfer-encoding"}

func check(in *Input) error {
	var v apperr.Validation
	in.Slug, in.Name, in.URL = strings.TrimSpace(in.Slug), strings.TrimSpace(in.Name), strings.TrimSpace(in.URL)
	v.Check(slugRE.MatchString(in.Slug) && !strings.Contains(in.Slug, "--") && !strings.HasSuffix(in.Slug, "-"), "slug",
		"use lowercase letters, digits and single dashes, starting with a letter and not ending with a dash")
	v.Check(in.Name != "", "name", "enter a name")
	u, err := url.Parse(in.URL)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.Fragment != "":
		v.Add("url", "must be an http or https address")
	case u.Scheme == "http" && !in.AllowPrivate:
		v.Add("url", "must be https, unless the server is on a private network")
	case u.Scheme != "https" && u.Scheme != "http":
		v.Add("url", "must be an http or https address")
	}
	for k, val := range in.Headers {
		v.Check(headerRE.MatchString(k), "headers", "%q is not a header name", k)
		v.Check(!slices.Contains(forbidden, strings.ToLower(k)), "headers", "Foreman sets %s itself", k)
		v.Check(!strings.ContainsAny(val, "\r\n\x00"), "headers", "the value of %s has a line break", k)
	}
	return v.Err()
}

func (s *Service) seal(id string, h map[string]string) ([]byte, string, error) {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	slices.Sort(names)
	listed, _ := json.Marshal(names)
	if len(h) == 0 {
		return nil, string(listed), nil
	}
	plain, _ := json.Marshal(h)
	sealed, err := s.st.Keys.Seal(store.KeySecret, []byte("mcp:"+id), plain)
	return sealed, string(listed), err
}

func constraint(err error, slug string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "an MCP server with the slug %q exists", slug)
	}
	return err
}

// Create stores a server.
func (s *Service) Create(ctx context.Context, in Input) (Server, error) {
	if err := check(&in); err != nil {
		return Server{}, err
	}
	id, err := ulid.NewPrefixed("mcp")
	if err != nil {
		return Server{}, err
	}
	sealed, names, err := s.seal(id, in.Headers)
	if err != nil {
		return Server{}, err
	}
	err = s.st.Tx(ctx, "mcp_server.create", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		_, err := tx.ExecContext(ctx, `INSERT INTO mcp_servers (id, slug, name, description, url, headers, header_names, enabled, allow_private, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, in.Slug, in.Name, in.Description, in.URL, sealed, names, in.Enabled, in.AllowPrivate, now, now)
		if err != nil {
			return constraint(err, in.Slug)
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "mcp_server", Action: "create", ID: id, Name: in.Slug, Details: map[string]any{"url": in.URL}})
	})
	if err != nil {
		return Server{}, err
	}
	return s.Get(ctx, id)
}

// Update changes a server. Tasks name servers by slug, so a new slug leaves
// them pointing at nothing until they are changed too.
func (s *Service) Update(ctx context.Context, key string, in Input, match func(Server) error) (Server, error) {
	if err := check(&in); err != nil {
		return Server{}, err
	}
	cur, err := s.Get(ctx, key)
	if err != nil {
		return Server{}, err
	}
	if match != nil {
		if err := match(cur); err != nil {
			return Server{}, err
		}
	}
	err = s.st.Tx(ctx, "mcp_server.update", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		_, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET slug = ?, name = ?, description = ?, url = ?, enabled = ?, allow_private = ?, updated_at = ? WHERE id = ?`,
			in.Slug, in.Name, in.Description, in.URL, in.Enabled, in.AllowPrivate, now, cur.ID)
		if err != nil {
			return constraint(err, in.Slug)
		}
		details := map[string]any{"enabled": in.Enabled, "url": in.URL}
		if in.Headers != nil {
			sealed, names, err := s.seal(cur.ID, in.Headers)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET headers = ?, header_names = ? WHERE id = ?`, sealed, names, cur.ID); err != nil {
				return err
			}
			details["headers"] = "replaced"
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "mcp_server", Action: "update", ID: cur.ID, Name: in.Slug, Details: details})
	})
	if err != nil {
		return Server{}, err
	}
	s.Pool.CloseWhere(func(k mcpclient.Key) bool { return k.Server == cur.ID })
	return s.Get(ctx, cur.ID)
}

// Delete removes a server. Runs that use it get an error at their next call.
func (s *Service) Delete(ctx context.Context, key string) error {
	cur, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	err = s.st.Tx(ctx, "mcp_server.delete", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "mcp_server", Action: "delete", ID: cur.ID, Name: cur.Slug})
	})
	if err == nil {
		s.Pool.CloseWhere(func(k mcpclient.Key) bool { return k.Server == cur.ID })
	}
	return err
}

// Upstream returns what the pool needs to reach a server, with its headers.
func (s *Service) Upstream(ctx context.Context, key string) (mcpclient.Server, Server, error) {
	cur, err := s.Get(ctx, key)
	if err != nil {
		return mcpclient.Server{}, cur, err
	}
	var sealed []byte
	if err := s.st.Read().QueryRowContext(ctx, `SELECT headers FROM mcp_servers WHERE id = ?`, cur.ID).Scan(&sealed); err != nil {
		return mcpclient.Server{}, cur, err
	}
	headers := map[string]string{}
	if len(sealed) > 0 {
		plain, err := s.st.Keys.Open(store.KeySecret, []byte("mcp:"+cur.ID), sealed)
		if err != nil {
			return mcpclient.Server{}, cur, err
		}
		if err := json.Unmarshal(plain, &headers); err != nil {
			return mcpclient.Server{}, cur, err
		}
	}
	rev := "public:"
	if cur.AllowPrivate {
		rev = "private:"
	}
	return mcpclient.Server{
		ID: cur.ID, Slug: cur.Slug, URL: cur.URL, Headers: headers,
		Revision: rev + strconv.FormatInt(cur.UpdatedAt.UnixMilli(), 10),
	}, cur, nil
}

// owner is the pool owner of Foreman's own sessions: tool lists and checks.
const owner = "foreman"

// Refresh reaches a server, reads its tools and keeps them, or the error. A
// disabled server is not contacted.
func (s *Service) Refresh(ctx context.Context, key string) (Server, error) {
	up, cur, err := s.Upstream(ctx, key)
	if err != nil || !cur.Enabled {
		return cur, err
	}
	// A fresh session reads the list again.
	s.Pool.CloseWhere(func(k mcpclient.Key) bool { return k.Owner == owner && k.Server == cur.ID })
	listed, err := s.Pool.Tools(ctx, owner, up)
	var tools []Tool
	reason := ""
	if err != nil {
		if ctx.Err() != nil {
			return cur, ctx.Err()
		}
		reason = explain(err)
		tools = cur.Tools // the last known list stays useful
	} else {
		for _, t := range listed {
			tools = append(tools, Tool{Name: t.Name, Title: t.Title, Description: t.Description, ReadOnly: t.ReadOnly})
		}
	}
	if tools == nil {
		tools = []Tool{}
	}
	raw, _ := json.Marshal(tools)
	err = s.st.Tx(ctx, "mcp_server.check", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET tools = ?, last_error = ?, checked_at = ? WHERE id = ?`, string(raw), reason, tx.NowMillis(), cur.ID); err != nil {
			return err
		}
		return s.st.Notify(ctx, tx, store.Change{Kind: "mcp_server", Action: "update", ID: cur.ID})
	})
	if err != nil {
		return cur, err
	}
	return s.Get(ctx, cur.ID)
}

// explain turns a pool error into a sentence for the administrator. The
// pool never puts addresses, header values or the transport's own error in
// its errors; that cause goes to Foreman's log.
func explain(err error) string {
	detail := ""
	if me := (*mcpclient.Error)(nil); errors.As(err, &me) && me.Detail != "" {
		detail = " (" + me.Detail + ")"
	}
	switch {
	case errors.Is(err, mcpclient.ErrDenied):
		return "The address is not allowed" + detail + ". A server on this machine or a private network needs that switch on."
	case errors.Is(err, mcpclient.ErrTimeout):
		return "The server did not answer in time" + detail + "."
	case errors.Is(err, mcpclient.ErrRejected):
		return "The server refused the request" + detail + ". Check the headers it needs."
	case errors.Is(err, mcpclient.ErrUnavailable):
		return "The server cannot be reached" + detail + ". Check the address and that it is running; Foreman's log has the cause."
	}
	return strings.TrimPrefix(err.Error(), "mcpclient: ")
}
