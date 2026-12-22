// Package credentials keeps the AI provider credentials. Secrets are sealed in
// the database and only ever leave it towards the provider: the API shows a
// hint, never the value.
package credentials

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Health of a credential.
const (
	HealthUnknown  = "unknown"
	HealthOK       = "ok"
	HealthCooldown = "cooldown"
	HealthRejected = "rejected"
)

// Credential is a provider credential without its secret.
type Credential struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind" enum:"api_key,oauth_token" doc:"api_key stays on the server; oauth_token (claude setup-token) is given to the run"`
	BaseURL string `json:"base_url,omitempty" doc:"Another Messages API endpoint; empty: Anthropic"`
	Hint    string `json:"hint" doc:"The last characters of the secret"`
	Enabled bool   `json:"enabled"`
	// Models limits the credential to some models; empty: any.
	Models        []string   `json:"models"`
	MaxRuns       int        `json:"max_runs" doc:"Runs using it at once; 0: no limit"`
	Health        string     `json:"health" enum:"unknown,ok,cooldown,rejected"`
	HealthReason  string     `json:"health_reason,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// VersionOf is what a credential's version covers: what a person changes, not
// when runs use it or what the provider says about it.
func (c Credential) VersionOf() any {
	return struct {
		ID, Name, Kind, BaseURL, Hint string
		Enabled                       bool
		Models                        []string
		MaxRuns                       int
		Updated                       time.Time
	}{c.ID, c.Name, c.Kind, c.BaseURL, c.Hint, c.Enabled, c.Models, c.MaxRuns, c.UpdatedAt}
}

// Input is a credential to create or change.
type Input struct {
	Name    string   `json:"name" maxLength:"100"`
	Kind    string   `json:"kind" enum:"api_key,oauth_token"`
	BaseURL string   `json:"base_url,omitempty" maxLength:"500"`
	Secret  string   `json:"secret,omitempty" writeOnly:"true" maxLength:"4096" doc:"Required when creating; leave out to keep the stored one"`
	Enabled bool     `json:"enabled"`
	Models  []string `json:"models,omitempty"`
	MaxRuns int      `json:"max_runs,omitempty" minimum:"0"`
}

// Service manages credentials.
type Service struct{ st *store.Store }

// New returns the service.
func New(st *store.Store) *Service { return &Service{st: st} }

var _ runs.Credentials = (*Service)(nil)

const columns = `id, name, kind, base_url, hint, enabled, models, max_runs, health, health_reason, cooldown_until, last_used_at, created_at, updated_at`

func at(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := sqlitedb.FromMillis(v)
	return &t
}

func scan(row func(...any) error) (Credential, error) {
	var c Credential
	var models string
	var cooldown, used, created, updated int64
	err := row(&c.ID, &c.Name, &c.Kind, &c.BaseURL, &c.Hint, &c.Enabled, &models, &c.MaxRuns, &c.Health, &c.HealthReason, &cooldown, &used, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return c, apperr.New(apperr.CodeNotFound, "no such credential")
	}
	if err != nil {
		return c, err
	}
	c.CooldownUntil, c.LastUsedAt = at(cooldown), at(used)
	if c.CooldownUntil != nil && c.CooldownUntil.Before(time.Now()) {
		c.CooldownUntil = nil
		if c.Health == HealthCooldown {
			c.Health = HealthOK
		}
	}
	c.CreatedAt, c.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	return c, json.Unmarshal([]byte(models), &c.Models)
}

// List returns every credential by name.
func (s *Service) List(ctx context.Context) ([]Credential, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM credentials ORDER BY name`)
	return store.Collect(rows, err, func(r *sql.Rows) (Credential, error) { return scan(r.Scan) })
}

// Get returns a credential by ID or name.
func (s *Service) Get(ctx context.Context, key string) (Credential, error) {
	return scan(s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM credentials WHERE id = ?1 OR name = ?1`, key).Scan)
}

func check(in *Input, creating bool) error {
	var v apperr.Validation
	in.Name = strings.TrimSpace(in.Name)
	in.Secret = strings.TrimSpace(in.Secret)
	v.Check(in.Name != "", "name", "enter a name")
	v.Check(in.Kind == runs.KindAPIKey || in.Kind == runs.KindOAuthToken, "kind", "must be api_key or oauth_token")
	v.Check(!creating || in.Secret != "", "secret", "enter the key or token")
	v.Check(in.Secret == "" || len(in.Secret) >= 16, "secret", "is too short to be a key or token")
	if in.BaseURL != "" {
		u, err := url.Parse(in.BaseURL)
		v.Check(err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil, "base_url", "must be an http or https address")
		v.Check(in.Kind == runs.KindAPIKey, "base_url", "only API keys can use another endpoint")
	}
	v.Check(in.MaxRuns >= 0, "max_runs", "cannot be negative")
	if in.Models == nil {
		in.Models = []string{}
	}
	return v.Err()
}

func hint(secret string) string {
	if len(secret) < 12 {
		return "…"
	}
	return "…" + secret[len(secret)-4:]
}

// Create stores a credential.
func (s *Service) Create(ctx context.Context, in Input) (Credential, error) {
	if err := check(&in, true); err != nil {
		return Credential{}, err
	}
	id, err := ulid.NewPrefixed("crd")
	if err != nil {
		return Credential{}, err
	}
	sealed, err := s.st.Keys.Seal(store.KeySecret, []byte("credential:"+id), []byte(in.Secret))
	if err != nil {
		return Credential{}, err
	}
	models, _ := json.Marshal(in.Models)
	err = s.st.Tx(ctx, "credential.create", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		_, err := tx.ExecContext(ctx, `INSERT INTO credentials (id, name, kind, base_url, secret, hint, enabled, models, max_runs, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, in.Name, in.Kind, in.BaseURL, sealed, hint(in.Secret), in.Enabled, string(models), in.MaxRuns, now, now)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "a credential named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "credential", Action: "create", ID: id, Name: in.Name, Details: map[string]any{"kind": in.Kind}})
	})
	if err != nil {
		return Credential{}, err
	}
	return s.Get(ctx, id)
}

// Update changes a credential; a new secret also makes it healthy again.
func (s *Service) Update(ctx context.Context, key string, in Input, match func(Credential) error) (Credential, error) {
	if err := check(&in, false); err != nil {
		return Credential{}, err
	}
	cur, err := s.Get(ctx, key)
	if err != nil {
		return Credential{}, err
	}
	if match != nil {
		if err := match(cur); err != nil {
			return Credential{}, err
		}
	}
	models, _ := json.Marshal(in.Models)
	err = s.st.Tx(ctx, "credential.update", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		_, err := tx.ExecContext(ctx, `UPDATE credentials SET name = ?, kind = ?, base_url = ?, enabled = ?, models = ?, max_runs = ?, updated_at = ? WHERE id = ?`,
			in.Name, in.Kind, in.BaseURL, in.Enabled, string(models), in.MaxRuns, now, cur.ID)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "a credential named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		details := map[string]any{"enabled": in.Enabled}
		if in.Secret != "" {
			sealed, err := s.st.Keys.Seal(store.KeySecret, []byte("credential:"+cur.ID), []byte(in.Secret))
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE credentials SET secret = ?, hint = ?, health = ?, health_reason = '', cooldown_until = 0 WHERE id = ?`,
				sealed, hint(in.Secret), HealthUnknown, cur.ID); err != nil {
				return err
			}
			details["secret"] = "replaced"
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "credential", Action: "update", ID: cur.ID, Name: in.Name, Details: details})
	})
	if err != nil {
		return Credential{}, err
	}
	return s.Get(ctx, cur.ID)
}

// Delete removes a credential no task names. Runs that use it fail at their
// next request.
func (s *Service) Delete(ctx context.Context, key string) error {
	cur, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	rows, err := s.st.Read().QueryContext(ctx, `SELECT t.slug FROM tasks t JOIN task_revisions r ON r.task_id = t.id AND r.revision = t.revision
		WHERE t.deleted_at = 0 AND json_extract(r.spec, '$.runtime.credential') IN (?, ?) ORDER BY t.slug`, cur.ID, cur.Name)
	tasks, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var slug string
		return slug, r.Scan(&slug)
	})
	if err != nil {
		return err
	}
	if len(tasks) > 0 {
		return apperr.New(apperr.CodeConflict, "tasks use this credential: %s; choose another for them first", strings.Join(tasks, ", "))
	}
	return s.st.Tx(ctx, "credential.delete", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM credentials WHERE id = ?`, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "credential", Action: "delete", ID: cur.ID, Name: cur.Name})
	})
}

// Open returns a credential's kind and secret.
func (s *Service) Open(ctx context.Context, id string) (kind, secret string, err error) {
	var sealed []byte
	if err := s.st.Read().QueryRowContext(ctx, `SELECT kind, secret FROM credentials WHERE id = ?`, id).Scan(&kind, &sealed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", apperr.New(apperr.CodeNotFound, "the run's credential was deleted")
		}
		return "", "", err
	}
	plain, err := s.st.Keys.Open(store.KeySecret, []byte("credential:"+id), sealed)
	return kind, string(plain), err
}

// Endpoint returns where requests with a credential go.
func (s *Service) Endpoint(ctx context.Context, id string) (string, error) {
	var base string
	err := s.st.Read().QueryRowContext(ctx, `SELECT base_url FROM credentials WHERE id = ?`, id).Scan(&base)
	if base == "" {
		base = "https://api.anthropic.com"
	}
	return base, err
}

// Choose picks a credential for a run: the task's own, a member of its pool
// or of the default pool, or any usable one. Within a pool the strategy
// decides; otherwise the one used least recently.
func (s *Service) Choose(ctx context.Context, tx *sqlitedb.Tx, p spec.Policy, model string) (string, error) {
	now := tx.NowMillis()
	usable := `c.enabled = 1 AND c.health <> 'rejected' AND c.cooldown_until <= ?1
		AND (c.models = '[]' OR EXISTS (SELECT 1 FROM json_each(c.models) m WHERE m.value = ?2))
		AND (c.max_runs = 0 OR c.max_runs > (SELECT COUNT(*) FROM run_attempts a WHERE a.credential_id = c.id AND a.finished_at = 0))`
	pick := func(query string, args ...any) (string, error) {
		var id string
		err := tx.QueryRowContext(ctx, query, append([]any{now, model}, args...)...).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return id, err
	}
	var id string
	var err error
	switch {
	case p.Credential != "":
		id, err = pick(`SELECT c.id FROM credentials c WHERE (c.id = ?3 OR c.name = ?3) AND `+usable, p.Credential)
	default:
		pool := p.Pool
		if pool == "" {
			_ = tx.QueryRowContext(ctx, `SELECT id FROM pools WHERE is_default = 1`).Scan(&pool)
		}
		if pool != "" {
			id, err = pick(`SELECT c.id FROM credentials c JOIN pool_members m ON m.credential_id = c.id JOIN pools p ON p.id = m.pool_id
				WHERE (p.id = ?3 OR p.name = ?3) AND `+usable+`
				ORDER BY CASE p.strategy WHEN 'priority' THEN m.priority ELSE 0 END DESC, c.last_used_at, c.id LIMIT 1`, pool)
		} else {
			id, err = pick(`SELECT c.id FROM credentials c WHERE ` + usable + ` ORDER BY c.last_used_at, c.id LIMIT 1`)
		}
	}
	if err != nil || id == "" {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE credentials SET last_used_at = ? WHERE id = ?`, now, id)
	return id, err
}

// Report records what the provider said about a credential: ok, rejected
// (the key is wrong or revoked), or cooldown until a time.
func (s *Service) Report(ctx context.Context, id, health, reason string, until time.Time) error {
	if !slices.Contains([]string{HealthOK, HealthRejected, HealthCooldown}, health) {
		return errors.New("unknown credential health " + health)
	}
	return s.st.Tx(ctx, "credential.health", func(tx *sqlitedb.Tx) error {
		var cur string
		if err := tx.QueryRowContext(ctx, `SELECT health FROM credentials WHERE id = ?`, id).Scan(&cur); err != nil {
			return err
		}
		cooldown := int64(0)
		if health == HealthCooldown {
			cooldown = sqlitedb.Millis(until)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE credentials SET health = ?, health_reason = ?, cooldown_until = ? WHERE id = ?`, health, reason, cooldown, id); err != nil {
			return err
		}
		if cur != health {
			return s.st.Notify(ctx, tx, store.Change{Kind: "credential", Action: "update", ID: id})
		}
		return nil
	})
}
