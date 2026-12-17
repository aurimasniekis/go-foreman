package credentials

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Strategies of a pool.
const (
	// RoundRobin takes the member used least recently.
	RoundRobin = "round_robin"
	// Priority takes the usable member with the highest priority, and the
	// least recently used among equals.
	Priority = "priority"
)

// Member is a credential of a pool.
type Member struct {
	Credential string `json:"credential" doc:"The credential's ID"`
	Name       string `json:"name,omitempty" readOnly:"true"`
	Health     string `json:"health,omitempty" readOnly:"true"`
	Priority   int    `json:"priority,omitempty" doc:"Higher goes first, with the priority strategy"`
}

// Pool is a set of credentials runs take turns with.
type Pool struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Strategy  string    `json:"strategy" enum:"round_robin,priority"`
	Default   bool      `json:"default" doc:"Tasks that name no pool or credential use it"`
	Members   []Member  `json:"members"`
	Tasks     []string  `json:"tasks" doc:"Slugs of the tasks that name this pool"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PoolInput is a pool to create or change.
type PoolInput struct {
	Name     string        `json:"name" maxLength:"100"`
	Strategy string        `json:"strategy" enum:"round_robin,priority"`
	Default  bool          `json:"default,omitempty"`
	Members  []MemberInput `json:"members" maxItems:"100"`
}

// MemberInput is a credential to have in a pool.
type MemberInput struct {
	Credential string `json:"credential" doc:"ID or name"`
	Priority   int    `json:"priority,omitempty" minimum:"-1000" maximum:"1000"`
}

// Pools lists the pools.
func (s *Service) Pools(ctx context.Context) ([]Pool, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT id FROM pools ORDER BY is_default DESC, name`)
	ids, err := store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var id string
		return id, r.Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	out := make([]Pool, 0, len(ids))
	for _, id := range ids {
		p, err := s.Pool(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Pool returns a pool by ID or name.
func (s *Service) Pool(ctx context.Context, key string) (Pool, error) {
	q := s.st.Read()
	var p Pool
	var created, updated int64
	err := q.QueryRowContext(ctx, `SELECT id, name, strategy, is_default, created_at, updated_at FROM pools WHERE id = ?1 OR name = ?1`, key).
		Scan(&p.ID, &p.Name, &p.Strategy, &p.Default, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return p, apperr.New(apperr.CodeNotFound, "no such pool")
	}
	if err != nil {
		return p, err
	}
	p.CreatedAt, p.UpdatedAt = sqlitedb.FromMillis(created), sqlitedb.FromMillis(updated)
	rows, err := q.QueryContext(ctx, `SELECT c.id, c.name, c.health, m.priority FROM pool_members m JOIN credentials c ON c.id = m.credential_id
		WHERE m.pool_id = ? ORDER BY m.priority DESC, c.name`, p.ID)
	p.Members, err = store.Collect(rows, err, func(r *sql.Rows) (Member, error) {
		var m Member
		return m, r.Scan(&m.Credential, &m.Name, &m.Health, &m.Priority)
	})
	if err != nil {
		return p, err
	}
	p.Tasks, err = s.poolTasks(ctx, p.ID)
	return p, err
}

// poolTasks lists the tasks whose current revision names a pool.
func (s *Service) poolTasks(ctx context.Context, id string) ([]string, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT t.slug FROM tasks t JOIN task_revisions r ON r.task_id = t.id AND r.revision = t.revision
		WHERE t.deleted_at = 0 AND json_extract(r.spec, '$.runtime.pool') = ? ORDER BY t.slug`, id)
	return store.Collect(rows, err, func(r *sql.Rows) (string, error) {
		var slug string
		return slug, r.Scan(&slug)
	})
}

// members resolves the input's credentials, by ID or name.
func (s *Service) members(ctx context.Context, tx *sqlitedb.Tx, in []MemberInput) ([]MemberInput, error) {
	var v apperr.Validation
	out := make([]MemberInput, 0, len(in))
	seen := map[string]bool{}
	for i, m := range in {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM credentials WHERE id = ?1 OR name = ?1`, m.Credential).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			v.Add(fmt.Sprintf("members[%d].credential", i), "no credential %q", m.Credential)
			continue
		}
		if err != nil {
			return nil, err
		}
		if seen[id] {
			v.Add(fmt.Sprintf("members[%d].credential", i), "is in the pool already")
			continue
		}
		seen[id] = true
		out = append(out, MemberInput{Credential: id, Priority: m.Priority})
	}
	return out, v.Err()
}

func checkPool(in *PoolInput) error {
	var v apperr.Validation
	in.Name = strings.TrimSpace(in.Name)
	v.Check(in.Name != "", "name", "is required")
	v.Check(slices.Contains([]string{RoundRobin, Priority}, in.Strategy), "strategy", "must be round_robin or priority")
	return v.Err()
}

// CreatePool stores a pool.
func (s *Service) CreatePool(ctx context.Context, in PoolInput) (Pool, error) {
	if err := checkPool(&in); err != nil {
		return Pool{}, err
	}
	id, err := ulid.NewPrefixed("pol")
	if err != nil {
		return Pool{}, err
	}
	err = s.st.Tx(ctx, "pool.create", func(tx *sqlitedb.Tx) error {
		now := tx.NowMillis()
		if in.Default {
			if _, err := tx.ExecContext(ctx, `UPDATE pools SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO pools (id, name, strategy, is_default, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, in.Name, in.Strategy, in.Default, now, now)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "a pool named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		if err := s.setMembers(ctx, tx, id, in.Members); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "pool", Action: "create", ID: id, Name: in.Name,
			Details: map[string]any{"strategy": in.Strategy, "default": in.Default, "members": len(in.Members)}})
	})
	if err != nil {
		return Pool{}, err
	}
	return s.Pool(ctx, id)
}

// UpdatePool changes a pool and its members.
func (s *Service) UpdatePool(ctx context.Context, key string, in PoolInput, match func(Pool) error) (Pool, error) {
	if err := checkPool(&in); err != nil {
		return Pool{}, err
	}
	cur, err := s.Pool(ctx, key)
	if err != nil {
		return Pool{}, err
	}
	if match != nil {
		if err := match(cur); err != nil {
			return Pool{}, err
		}
	}
	err = s.st.Tx(ctx, "pool.update", func(tx *sqlitedb.Tx) error {
		if in.Default && !cur.Default {
			if _, err := tx.ExecContext(ctx, `UPDATE pools SET is_default = 0 WHERE is_default = 1`); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE pools SET name = ?, strategy = ?, is_default = ?, updated_at = ? WHERE id = ?`,
			in.Name, in.Strategy, in.Default, tx.NowMillis(), cur.ID)
		if sqlitedb.IsConstraint(err) {
			return apperr.New(apperr.CodeAlreadyExists, "a pool named %q exists", in.Name)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pool_members WHERE pool_id = ?`, cur.ID); err != nil {
			return err
		}
		if err := s.setMembers(ctx, tx, cur.ID, in.Members); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "pool", Action: "update", ID: cur.ID, Name: in.Name,
			Details: map[string]any{"strategy": in.Strategy, "default": in.Default, "members": len(in.Members)}})
	})
	if err != nil {
		return Pool{}, err
	}
	return s.Pool(ctx, cur.ID)
}

func (s *Service) setMembers(ctx context.Context, tx *sqlitedb.Tx, poolID string, in []MemberInput) error {
	list, err := s.members(ctx, tx, in)
	if err != nil {
		return err
	}
	for _, m := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pool_members (pool_id, credential_id, priority) VALUES (?, ?, ?)`, poolID, m.Credential, m.Priority); err != nil {
			return err
		}
	}
	return nil
}

// DeletePool removes a pool no task names.
func (s *Service) DeletePool(ctx context.Context, key string) error {
	cur, err := s.Pool(ctx, key)
	if err != nil {
		return err
	}
	if len(cur.Tasks) > 0 {
		return apperr.New(apperr.CodeConflict, "tasks use this pool: %s; choose another pool for them first", strings.Join(cur.Tasks, ", "))
	}
	return s.st.Tx(ctx, "pool.delete", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pools WHERE id = ?`, cur.ID); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "pool", Action: "delete", ID: cur.ID, Name: cur.Name})
	})
}

// VersionOf is what a pool's version covers: its settings, not its members'
// health or the tasks that use it.
func (p Pool) VersionOf() any {
	members := make([]MemberInput, len(p.Members))
	for i, m := range p.Members {
		members[i] = MemberInput{Credential: m.Credential, Priority: m.Priority}
	}
	return struct {
		ID, Name, Strategy string
		Default            bool
		Members            []MemberInput
		Updated            time.Time
	}{p.ID, p.Name, p.Strategy, p.Default, members, p.UpdatedAt}
}
