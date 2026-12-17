// Package settings holds what administrators configure while Foreman runs.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// General are settings that fit nowhere else.
type General struct {
	DefaultModel string `json:"default_model" doc:"Model of tasks that name none; empty: Claude Code's own default"`
	MaxRuns      int    `json:"max_runs" minimum:"0" doc:"Runs at once on all agents together; 0: no limit"`
	// Instructions are added to the system instructions of every run.
	Instructions string `json:"instructions" doc:"Added to the system instructions of every run"`
}

// Image policies.
const (
	ImagesApproved   = "approved"
	ImagesRegistries = "registries"
	ImagesAny        = "any"
)

// Containers is the policy for run containers, and their defaults.
type Containers struct {
	ImagePolicy string   `json:"image_policy" enum:"approved,registries,any" doc:"approved: only listed images; registries: any image of the listed registries; any: every image"`
	Registries  []string `json:"registries" doc:"Image name prefixes such as ghcr.io/acme/ for the registries policy"`
	AllowFull   bool     `json:"allow_full_network" doc:"Lets tasks use the full network policy"`
	// PrivateNetworks may be reached with the allowlist policy.
	PrivateNetworks []string       `json:"private_networks" doc:"Private address ranges tasks may list hosts of, such as 10.0.0.0/8"`
	Defaults        spec.Container `json:"defaults" doc:"For tasks that do not say otherwise"`
	Maximum         ContainerMax   `json:"maximum" doc:"What a task may ask for at most"`
}

// ContainerMax bounds tasks. Zero means no bound.
type ContainerMax struct {
	CPUMillis int64 `json:"cpu_millis" minimum:"0"`
	MemoryMB  int64 `json:"memory_mb" minimum:"0"`
	DiskMB    int64 `json:"disk_mb" minimum:"0"`
}

// Runs are the defaults for budgets, retries and results.
type Runs struct {
	Limits         spec.Limits `json:"limits"`
	Retry          spec.Retry  `json:"retry"`
	ResultMaxBytes int64       `json:"result_max_bytes" minimum:"1"`
	ResultMaxFiles int         `json:"result_max_files" minimum:"1"`
}

// Retention are the defaults for how long files are kept.
type Retention struct {
	spec.Retention
	RunsDays int `json:"runs_days" minimum:"0" doc:"After how many days a run is deleted with everything it has; 0: never"`
}

// Pulse is the connection to the event bus.
type Pulse struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url" doc:"NATS URL of Pulse"`
	// Publish sends run events to Pulse.
	Publish bool   `json:"publish" doc:"Publish an event when a run starts and ends"`
	Subject string `json:"subject" doc:"Subject prefix of published events"`
}

// sections maps types to rows.
type section interface {
	General | Containers | Runs | Retention | Pulse
}

func name[T section]() string {
	var v T
	switch any(v).(type) {
	case General:
		return "general"
	case Containers:
		return "containers"
	case Runs:
		return "runs"
	case Retention:
		return "retention"
	}
	return "pulse"
}

// Default returns the values of a new installation.
func Default[T section]() T {
	var v T
	switch p := any(&v).(type) {
	case *Containers:
		*p = Containers{
			ImagePolicy: ImagesApproved, Registries: []string{}, PrivateNetworks: []string{},
			Defaults: spec.Container{
				Pull: "missing", CPUMillis: 2000, MemoryMB: 4096, DiskMB: 5120, TmpMB: 512, PIDs: 512, Network: spec.Network{Policy: spec.NetworkGateway},
			},
		}
	case *Runs:
		*p = Runs{Limits: spec.Limits{TimeoutSeconds: 1800}, Retry: spec.Retry{MaxAttempts: 3, BackoffSeconds: 30}, ResultMaxBytes: 50 << 20, ResultMaxFiles: 50}
	case *Retention:
		p.LogsDays, p.ArtifactsDays, p.WorkspaceDays = 30, 90, 7
	case *Pulse:
		p.URL, p.Subject = "nats://127.0.0.1:4222", "evt.foreman"
	}
	return v
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Get reads a section.
func Get[T section](ctx context.Context, q querier) (T, error) {
	v := Default[T]()
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM settings WHERE section = ?`, name[T]()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(raw), &v)
}

// Put replaces a section. check sees the current value in the same
// transaction.
func Put[T section](ctx context.Context, st *store.Store, v T, check func(T) error) (T, error) {
	if err := validate(v); err != nil {
		return v, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	err = st.Tx(ctx, "settings.put", func(tx *sqlitedb.Tx) error {
		cur, err := Get[T](ctx, tx)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (section, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (section) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, name[T](), string(raw), tx.NowMillis()); err != nil {
			return err
		}
		return st.Record(ctx, tx, store.Change{Kind: "settings", Action: "update", ID: name[T](), Name: name[T]()})
	})
	if err != nil {
		return v, err
	}
	return Get[T](ctx, st.Read())
}

func validate(in any) error {
	var v apperr.Validation
	switch s := in.(type) {
	case Containers:
		for _, n := range s.PrivateNetworks {
			_, err := netip.ParsePrefix(n)
			v.Check(err == nil, "private_networks", "%q is not a range such as 10.0.0.0/8", n)
		}
		for _, r := range s.Registries {
			v.Check(strings.Contains(r, "/") && !strings.ContainsAny(r, " *"), "registries", "%q is not a prefix such as ghcr.io/acme/", r)
		}
		d := s.Defaults
		v.Check(d.CPUMillis >= 100 && d.MemoryMB >= 256 && d.DiskMB >= 64 && d.TmpMB >= 16 && d.PIDs >= 32, "defaults",
			"must set at least 100 CPU millis, 256 MB memory, 64 MB disk, 16 MB tmp and 32 processes")
		v.Check(d.Image == "", "defaults.image", "choose the default under images")
		v.Check(d.Network.Policy != spec.NetworkFull || s.AllowFull, "defaults.network", "the full network policy is not allowed")
	case Runs:
		v.Check(s.Limits.TimeoutSeconds >= 10, "limits.timeout_seconds", "must be at least 10")
	case Pulse:
		u, err := url.Parse(s.URL)
		v.Check(!s.Enabled || err == nil && (u.Scheme == "nats" || u.Scheme == "tls" || u.Scheme == "ws" || u.Scheme == "wss") && u.Host != "" && u.User == nil,
			"url", "must be a URL such as nats://pulse.example.com:4222, without a password")
		v.Check(!strings.ContainsAny(s.Subject, " *>") && s.Subject != "", "subject", "must be a subject without wildcards")
	}
	return v.Err()
}
