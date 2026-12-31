// Package settings holds what administrators configure while Foreman runs.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/jwt/v2"
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// General are settings that fit nowhere else.
type General struct {
	DefaultModel string `json:"default_model" maxLength:"200" doc:"Model of tasks that name none; empty: Claude Code's own default"`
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
	// ClaudeCode is what the agents lend runs.
	ClaudeCode string `json:"claude_code" required:"false" doc:"The Claude Code runs use: stable or latest (the agents download each new release of that channel from Anthropic), an exact version such as 2.1.351, or image (the one in the run image). Default stable"`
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
	// CA is Pulse's certificate authority when it is not publicly trusted.
	CA string `json:"ca,omitempty" maxLength:"16384" doc:"PEM certificate of Pulse's CA, when it is not publicly trusted"`
	// Credentials is a NATS .creds file, sealed apart from the section.
	Credentials      string `json:"credentials,omitempty" writeOnly:"true" maxLength:"16384" doc:"A NATS .creds file for Foreman; leave out to keep the stored one"`
	ClearCredentials bool   `json:"clear_credentials,omitempty" writeOnly:"true" doc:"Remove the stored credentials"`
	HasCredentials   bool   `json:"has_credentials,omitempty" readOnly:"true" doc:"Credentials are stored"`
}

// credsProblem says what is wrong with a .creds file for Pulse, or "".
func credsProblem(creds string) string {
	if _, err := jwt.ParseDecoratedJWT([]byte(creds)); err != nil || !strings.Contains(creds, "-----BEGIN NATS USER JWT-----") {
		return "must be a NATS .creds file, with the user's JWT and NKEY seed"
	}
	if _, err := jwt.ParseDecoratedNKey([]byte(creds)); err != nil {
		return "has no user NKEY seed; paste the whole .creds file"
	}
	if _, err := pulse.ClientIDFromCreds([]byte(creds)); err != nil {
		return "is not one Pulse issued: its user JWT has no pulse-client tag"
	}
	return ""
}

// sealContext binds a section's secret to the section.
func sealContext(section string) []byte { return []byte("settings:" + section) }

// PulseCredentials returns the stored NATS credentials of Pulse, or "".
func PulseCredentials(ctx context.Context, st *store.Store) (string, error) {
	var sealed []byte
	err := st.Read().QueryRowContext(ctx, `SELECT secret FROM settings WHERE section = 'pulse'`).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) || err == nil && len(sealed) == 0 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := st.Keys.Open(store.KeySecret, sealContext("pulse"), sealed)
	return string(plain), err
}

// sections maps types to rows.
type Section interface {
	General | Containers | Runs | Retention | Pulse
}

func name[T Section]() string {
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
func Default[T Section]() T {
	var v T
	switch p := any(&v).(type) {
	case *Containers:
		*p = Containers{
			ImagePolicy: ImagesApproved, Registries: []string{}, PrivateNetworks: []string{}, ClaudeCode: claudecode.Default,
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
func Get[T Section](ctx context.Context, q querier) (T, error) {
	v := Default[T]()
	var raw string
	var secret bool
	err := q.QueryRowContext(ctx, `SELECT value, secret IS NOT NULL FROM settings WHERE section = ?`, name[T]()).Scan(&raw, &secret)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, err
	}
	if p, ok := any(&v).(*Pulse); ok {
		p.Credentials, p.ClearCredentials, p.HasCredentials = "", false, secret
	}
	return v, nil
}

// Put replaces a section. check sees the current value in the same
// transaction.
func Put[T Section](ctx context.Context, st *store.Store, v T, check func(T) error) (T, error) {
	if p, ok := any(&v).(*Containers); ok && p.ClaudeCode == "" {
		p.ClaudeCode = claudecode.Default
	}
	if err := validate(v); err != nil {
		return v, err
	}
	// A secret is sealed apart; the section's value never holds it.
	var secret []byte
	clear := false
	if p, ok := any(&v).(*Pulse); ok {
		if p.Credentials != "" {
			sealed, err := st.Keys.Seal(store.KeySecret, sealContext("pulse"), []byte(p.Credentials))
			if err != nil {
				return v, err
			}
			secret = sealed
		}
		clear = p.ClearCredentials
		p.Credentials, p.ClearCredentials, p.HasCredentials = "", false, false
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
		if secret != nil || clear {
			if _, err := tx.ExecContext(ctx, `UPDATE settings SET secret = ? WHERE section = ?`, secret, name[T]()); err != nil {
				return err
			}
		}
		return st.Record(ctx, tx, store.Change{Kind: "settings", Action: "update", ID: name[T](), Name: name[T]()})
	})
	if err != nil {
		return v, err
	}
	return Get[T](ctx, st.Read())
}

// Stored says whether a section was ever set; one that was not has its
// defaults.
func Stored[T Section](ctx context.Context, q querier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM settings WHERE section = ?`, name[T]()).Scan(&n)
	return n > 0, err
}

// Reset puts a section's defaults back, its secret included.
func Reset[T Section](ctx context.Context, st *store.Store) error {
	return st.Tx(ctx, "settings.reset", func(tx *sqlitedb.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE section = ?`, name[T]())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return st.Record(ctx, tx, store.Change{Kind: "settings", Action: "reset", ID: name[T](), Name: name[T]()})
	})
}

func validate(in any) error {
	var v apperr.Validation
	switch s := in.(type) {
	case General:
		v.Check(utf8.RuneCountInString(s.DefaultModel) <= spec.MaxModelName, "default_model", "must be at most %d characters", spec.MaxModelName)
	case Containers:
		v.Check(claudecode.Valid(s.ClaudeCode), "claude_code", "%q is not stable, latest, image or a version such as 2.1.351", s.ClaudeCode)
		v.Check(claudecode.Valid(s.ClaudeCode), "claude_code", "%q is not stable, latest, image or a version such as 2.1.351", s.ClaudeCode)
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
		if s.Credentials != "" {
			v.Check(credsProblem(s.Credentials) == "", "credentials", "%s", credsProblem(s.Credentials))
		}
		v.Check(s.Credentials == "" || !s.ClearCredentials, "clear_credentials", "give new credentials or remove them, not both")
		v.Check(s.CA == "" || strings.Contains(s.CA, "-----BEGIN CERTIFICATE-----"), "ca", "must be a PEM certificate")
	}
	return v.Err()
}
