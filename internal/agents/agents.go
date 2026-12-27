// Package agents keeps the execution agents: the foreman-agent processes that
// run containers on Docker hosts and dial out to the server.
package agents

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Online is how recently an agent must have synced to count as online.
const Online = time.Minute

// tokenPrefix starts every agent token, so it is recognised in leaks.
const tokenPrefix = "fag_"

// Agent is an execution agent.
type Agent struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Labels   map[string]string `json:"labels"`
	MaxRuns  int               `json:"max_runs" doc:"Runs it takes at once"`
	Enabled  bool              `json:"enabled"`
	Draining bool              `json:"draining" doc:"Finishes what it has and takes nothing new"`
	// Host is what the agent reported about its machine and Docker.
	Host       json.RawMessage `json:"host,omitempty"`
	Version    string          `json:"version,omitempty"`
	LastSeenAt *time.Time      `json:"last_seen_at,omitempty"`
	Online     bool            `json:"online"`
	Running    int             `json:"running" doc:"Runs it has now"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
	// tokenDigest is the stored digest of the token the agent signed in with.
	tokenDigest string
}

// VersionOf is what an agent's version covers: what a person changes, not
// what its syncs report or how many runs it has, so syncing never refuses an edit.
func (a Agent) VersionOf() any {
	return struct {
		ID, Name          string
		Labels            map[string]string
		MaxRuns           int
		Enabled, Draining bool
		Updated           time.Time
	}{a.ID, a.Name, a.Labels, a.MaxRuns, a.Enabled, a.Draining, a.UpdatedAt}
}

// Input is an agent to create or change.
type Input struct {
	Name     string            `json:"name" maxLength:"64" doc:"Lower-case letters, digits and dashes"`
	Labels   map[string]string `json:"labels,omitempty" doc:"Tasks can require labels, such as gpu=true"`
	MaxRuns  int               `json:"max_runs" minimum:"1" maximum:"256"`
	Enabled  bool              `json:"enabled"`
	Draining bool              `json:"draining,omitempty"`
}

// Created is a new agent with the token it signs in with, shown once.
type Created struct {
	Agent
	Token string `json:"token" doc:"Shown only now; give it to foreman-agent"`
	// ServerURL is the address foreman-agent should be given.
	ServerURL string `json:"server_url,omitempty"`
}

// Service manages agents.
type Service struct{ st *store.Store }

// New returns the service.
func New(st *store.Store) *Service { return &Service{st: st} }

const columns = `a.id, a.name, a.labels, a.max_runs, a.enabled, a.draining, a.host, a.version, a.last_seen_at, a.created_at, a.updated_at,
	(SELECT COUNT(*) FROM runs r WHERE r.agent_id = a.id AND r.state IN ('assigned', 'preparing', 'starting', 'running', 'finalizing'))`

func scan(row func(...any) error, now time.Time) (Agent, error) {
	var a Agent
	var labels, host string
	var seen, created, updated int64
	err := row(&a.ID, &a.Name, &labels, &a.MaxRuns, &a.Enabled, &a.Draining, &host, &a.Version, &seen, &created, &updated, &a.Running)
	if errors.Is(err, sql.ErrNoRows) {
		return a, apperr.New(apperr.CodeNotFound, "no such agent")
	}
	if err != nil {
		return a, err
	}
	if host != "{}" {
		a.Host = json.RawMessage(host)
	}
	if seen != 0 {
		t := sqlitedb.FromMillis(seen)
		a.LastSeenAt, a.Online = &t, now.Sub(t) < Online
	}
	a.CreatedAt, a.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	return a, json.Unmarshal([]byte(labels), &a.Labels)
}

// List returns every agent by name.
func (s *Service) List(ctx context.Context) ([]Agent, error) {
	now := time.Now()
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM agents a ORDER BY a.name`)
	return store.Collect(rows, err, func(r *sql.Rows) (Agent, error) { return scan(r.Scan, now) })
}

// Get returns an agent by ID or name.
func (s *Service) Get(ctx context.Context, key string) (Agent, error) {
	return scan(s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM agents a WHERE a.id = ?1 OR a.name = ?1`, key).Scan, time.Now())
}

var nameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func check(in *Input) error {
	var v apperr.Validation
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	v.Check(len(in.Name) <= 64 && nameRE.MatchString(in.Name), "name", "must be lower case words joined by dashes, such as docker-1")
	v.Check(in.MaxRuns >= 1 && in.MaxRuns <= 256, "max_runs", "must be between 1 and 256")
	for k, val := range in.Labels {
		v.Check(k != "" && len(k) <= 64 && len(val) <= 256 && !strings.ContainsAny(k, "= \n"), "labels", "%q is not a usable label", k)
	}
	if in.Labels == nil {
		in.Labels = map[string]string{}
	}
	return v.Err()
}

func (s *Service) newToken(id string) (token, digest string, err error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	token = tokenPrefix + id + "." + base64.RawURLEncoding.EncodeToString(secret)
	mac, err := s.st.Keys.MAC(store.KeyAPIToken, []byte(token))
	return token, hex.EncodeToString(mac), err
}

// Create adds an agent and returns the token it signs in with.
func (s *Service) Create(ctx context.Context, in Input) (Created, error) {
	if err := check(&in); err != nil {
		return Created{}, err
	}
	id, err := ulid.NewPrefixed("agt")
	if err != nil {
		return Created{}, err
	}
	token, digest, err := s.newToken(id)
	if err != nil {
		return Created{}, err
	}
	labels, _ := json.Marshal(in.Labels)
	err = s.st.Tx(ctx, "agent.create", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		_, err := tx.ExecContext(ctx, `INSERT INTO agents (id, name, labels, max_runs, enabled, draining, token_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Name, string(labels), in.MaxRuns, in.Enabled, in.Draining, digest, now, now)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "an agent named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "agent", Action: "create", ID: id, Name: in.Name})
	})
	if err != nil {
		return Created{}, err
	}
	a, err := s.Get(ctx, id)
	return Created{Agent: a, Token: token}, err
}

// Update changes an agent. match checks the version the change is based on.
func (s *Service) Update(ctx context.Context, key string, in Input, match func(Agent) error) (Agent, error) {
	if err := check(&in); err != nil {
		return Agent{}, err
	}
	cur, err := s.Get(ctx, key)
	if err != nil {
		return Agent{}, err
	}
	if match != nil {
		if err := match(cur); err != nil {
			return Agent{}, err
		}
	}
	labels, _ := json.Marshal(in.Labels)
	err = s.st.Tx(ctx, "agent.update", func(tx *sqlitedb.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE agents SET name = ?, labels = ?, max_runs = ?, enabled = ?, draining = ?, updated_at = ? WHERE id = ?`,
			in.Name, string(labels), in.MaxRuns, in.Enabled, in.Draining, tx.NowMillis(), cur.ID)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "an agent named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "agent", Action: "update", ID: cur.ID, Name: in.Name,
			Details: map[string]any{"enabled": in.Enabled, "draining": in.Draining, "max_runs": in.MaxRuns}})
	})
	if err != nil {
		return Agent{}, err
	}
	return s.Get(ctx, cur.ID)
}

// Rotate replaces an agent's token; the old one stops working at once.
func (s *Service) Rotate(ctx context.Context, key string) (Created, error) {
	cur, err := s.Get(ctx, key)
	if err != nil {
		return Created{}, err
	}
	token, digest, err := s.newToken(cur.ID)
	if err != nil {
		return Created{}, err
	}
	err = s.st.Tx(ctx, "agent.rotate", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET token_id = ?, updated_at = ? WHERE id = ?`, digest, tx.NowMillis(), cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "agent", Action: "rotate_token", ID: cur.ID, Name: cur.Name})
	})
	if err != nil {
		return Created{}, err
	}
	cur, err = s.Get(ctx, cur.ID)
	return Created{Agent: cur, Token: token}, err
}

// Delete removes an agent. Its runs are lost when their leases end.
func (s *Service) Delete(ctx context.Context, key string) error {
	cur, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	return s.st.Tx(ctx, "agent.delete", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "agent", Action: "delete", ID: cur.ID, Name: cur.Name})
	})
}

// ErrUnknownToken is returned for a token that names no agent.
var ErrUnknownToken = apperr.New(apperr.CodeUnauthenticated, "this agent token is not valid")

// Authenticate finds the agent of a token.
func (s *Service) Authenticate(ctx context.Context, token string) (Agent, error) {
	rest, ok := strings.CutPrefix(token, tokenPrefix)
	id, _, ok2 := strings.Cut(rest, ".")
	if !ok || !ok2 {
		return Agent{}, ErrUnknownToken
	}
	var digest string
	if err := s.st.Read().QueryRowContext(ctx, `SELECT token_id FROM agents WHERE id = ?`, id).Scan(&digest); err != nil {
		return Agent{}, ErrUnknownToken
	}
	want, err := hex.DecodeString(digest)
	if err != nil || !s.st.Keys.VerifyMAC(store.KeyAPIToken, []byte(token), want) {
		return Agent{}, ErrUnknownToken
	}
	a, err := s.Get(ctx, id)
	a.tokenDigest = digest
	return a, err
}

// Seen records that an agent synced, with what it says about its host.
func (s *Service) Seen(ctx context.Context, id string, host json.RawMessage, version string) error {
	if len(host) == 0 {
		host = json.RawMessage("{}")
	}
	return s.st.Tx(ctx, "agent.seen", func(tx *sqlitedb.Tx) error {
		var was int64
		if err := tx.QueryRowContext(ctx, `SELECT last_seen_at FROM agents WHERE id = ?`, id).Scan(&was); err != nil {
			return err
		}
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET host = ?, version = ?, last_seen_at = ? WHERE id = ?`, string(host), version, now, id); err != nil {
			return err
		}
		if now-was > Online.Milliseconds() { // came online: the list should show it
			return s.st.Notify(ctx, tx, store.Change{Kind: "agent", Action: "update", ID: id})
		}
		return nil
	})
}

// Refresh reads a signed-in agent again. It stays signed in with the token it
// came with.
func (s *Service) Refresh(ctx context.Context, a Agent) (Agent, error) {
	now, err := s.Get(ctx, a.ID)
	now.tokenDigest = a.tokenDigest
	return now, err
}

// Scheduling is the agent as the run scheduler needs it.
func (a Agent) Scheduling() runs.Agent {
	return runs.Agent{ID: a.ID, Name: a.Name, Labels: a.Labels, MaxRuns: a.MaxRuns, TokenDigest: a.tokenDigest}
}
