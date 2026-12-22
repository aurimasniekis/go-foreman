// Package app wires the server together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/audit"
	"github.com/aurimasniekis/go-x/auth/password"
	"github.com/aurimasniekis/go-x/auth/rbac"
	"github.com/aurimasniekis/go-x/auth/session"
	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/changefeed"
	"github.com/aurimasniekis/go-x/health"
	"github.com/aurimasniekis/go-x/httpmw"
	"github.com/aurimasniekis/go-x/httpserver"
	"github.com/aurimasniekis/go-x/jobs"
	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/metrics"
	"github.com/aurimasniekis/go-x/ratelimit"
	"github.com/aurimasniekis/go-x/sse"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/broker"
	"github.com/aurimasniekis/go-foreman/internal/config"
	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/drain"
	"github.com/aurimasniekis/go-foreman/internal/gateway"
	"github.com/aurimasniekis/go-foreman/internal/httpapi"
	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/images"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
	"github.com/aurimasniekis/go-foreman/internal/pulsebus"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/task"
	"github.com/aurimasniekis/go-foreman/internal/terralink"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
	"github.com/aurimasniekis/go-foreman/internal/webui"
)

const (
	maxBody         = 4 << 20
	minFreeBytes    = 512 << 20
	housekeeping    = time.Hour
	sweepEvery      = 10 * time.Second
	changesKept     = 50_000
	sessionLifetime = 30 * 24 * time.Hour
	sessionIdle     = 7 * 24 * time.Hour
)

// App is the wired server.
type App struct {
	Store    *store.Store
	Users    *identity.Users
	Tasks    *task.Service
	Images   *images.Service
	Runs     *runs.Service
	Agents   *agents.Service
	Creds    *credentials.Service
	MCP      *mcpservers.Service
	Triggers *triggers.Service
	Pulse    *pulsebus.Bus
	// API gives the OpenAPI document.
	API huma.API

	cfg      config.Config
	log      *slog.Logger
	sessions *session.Manager
	auth     *webapi.API
	health   *health.Checker
	metrics  *metrics.Metrics
	handler  http.Handler
	listener net.Listener
}

// Options tune New for tests.
type Options struct {
	Info buildinfo.Info
	Log  *slog.Logger
	// PasswordParams replaces the cost of password hashing.
	PasswordParams *password.Params
	// Listener, when set, is what Run serves on instead of listening at
	// http.listen. Run closes it once it serves on it.
	Listener net.Listener
}

// New opens the database and wires every service. Close releases it.
func New(ctx context.Context, cfg config.Config, o Options) (*App, error) {
	kek, err := masterKey(cfg, o.Log)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, cfg.DatabasePath(), kek, o.Log)
	if err != nil {
		return nil, err
	}
	a := &App{Store: st, cfg: cfg, log: o.Log, listener: o.Listener, Tasks: task.New(st), Images: images.New(st),
		Runs: runs.New(st, cfg.Data.Dir, o.Log), Agents: agents.New(st), Creds: credentials.New(st)}
	a.Triggers = triggers.New(st, a.Runs, o.Log)
	a.Triggers.ExternalURL = cfg.HTTP.ExternalURL
	a.Pulse = pulsebus.New(st, a.Triggers, o.Log)
	a.Pulse.BaseURL = cfg.PublicURL()
	a.Triggers.Changed = a.Pulse.Wake
	if a.MCP, err = mcpservers.New(st, o.Info.Version, o.Log); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	if err := a.wire(ctx, o); err != nil {
		a.MCP.Close()
		return nil, errors.Join(err, st.Close())
	}
	return a, nil
}

func masterKey(cfg config.Config, log *slog.Logger) (keyring.KeyWrapper, error) {
	var key []byte
	var err error
	if cfg.Secrets.MasterKey.IsSet() {
		key, err = keyring.ParseKEK(cfg.Secrets.MasterKey.Value())
	} else {
		path := cfg.MasterKeyPath()
		_, missing := os.Stat(path)
		if key, err = keyring.DevKEKFile(path); err == nil {
			msg := "the master key is kept next to the data it protects; set secrets.master_key to keep it elsewhere"
			if missing != nil {
				msg = "created a master key; back it up, stored secrets cannot be read without it"
			}
			log.Warn(msg, "path", path)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	return keyring.NewLocalWrapper(key)
}

func (a *App) wire(ctx context.Context, o Options) error {
	var opts []password.Option
	if o.PasswordParams != nil {
		opts = append(opts, password.WithParams(*o.PasswordParams))
	}
	hasher, err := password.New(opts...)
	if err != nil {
		return err
	}
	a.sessions, err = session.NewManager(sqlstore.Sessions(a.Store.DB),
		session.WithNamespace("foreman"), session.WithHasher(a.Store.Keys.Hasher(store.KeySession)),
		session.WithAbsolute(sessionLifetime), session.WithIdle(sessionIdle),
		session.WithRevocations(session.NewRevocations()))
	if err != nil {
		return err
	}
	tokens, err := token.NewManager[webapi.TokenScope](token.MustFormat("foreman", "at"), sqlstore.Tokens[webapi.TokenScope](a.Store.DB),
		token.WithHasher(a.Store.Keys.Hasher(store.KeyAPIToken)))
	if err != nil {
		return err
	}
	users := identity.NewStore(a.Store)
	engine, err := rbac.New(ctx, identity.Policy(), users, rbac.WithLogger(a.log))
	if err != nil {
		return err
	}
	a.Users = identity.NewUsers(users, hasher, a.sessions, tokens, engine)
	if err := a.bootstrap(ctx); err != nil {
		return err
	}
	recovery, err := a.Store.Keys.MAC(store.KeyRecovery, []byte("recovery-codes"))
	if err != nil {
		return err
	}
	sso, err := a.ssoOptions(users)
	if err != nil {
		return err
	}
	authOpts := append([]webapi.Option{
		webapi.WithPrefix(httpapi.Prefix + "/auth"), webapi.WithIssuer("Foreman"), webapi.WithLogger(a.log),
		webapi.WithRecorder(a.Store.Audit), webapi.WithSealer(a.Store.Keys.Sealer(store.KeyTOTP)),
		webapi.WithThrottle(ratelimit.NewBackoff(sqlstore.Backoff(a.Store.DB))),
		webapi.WithCookie(session.Cookie{Name: "foreman_session", Secure: strings.HasPrefix(a.cfg.PublicURL(), "https://"), MaxAge: sessionLifetime}),
		webapi.WithClientIP(func(r *http.Request) netip.Addr { return httpmw.ClientIPFrom(r.Context()) }),
		webapi.WithLoopbackAlias(true),
	}, sso...)
	a.auth, err = webapi.New(webapi.Config{
		PublicURL: a.cfg.PublicURL(), Users: users, Sessions: a.sessions, RBAC: engine, Domain: identity.Domain,
		RecoveryKey: recovery, Hasher: hasher, Tokens: tokens,
	}, authOpts...)
	if err != nil {
		return err
	}
	a.health = health.New(health.WithLogger(a.log))
	a.health.MustAdd(
		health.Check{Name: "database", Required: true, Func: a.Store.Read().PingContext},
		health.DirWritable("data", a.cfg.Data.Dir),
		health.DiskSpace("disk", a.cfg.Data.Dir, minFreeBytes, 2),
		// Optional: runs go on without Pulse; only its triggers wait.
		health.Check{Name: "pulse", Func: func(context.Context) error {
			if st := a.Pulse.Status(); st.State == pulsebus.StateError || st.State == pulsebus.StateConnecting || st.Error != "" {
				return errors.New(st.State + ": " + st.Error)
			}
			return nil
		}},
	)
	a.metrics, err = metrics.New("foreman", metrics.WithLogger(a.log))
	if err != nil {
		return err
	}
	if err := a.metrics.Register(runs.NewCollector(a.Runs, a.metrics.Namespace())); err != nil {
		return err
	}
	if err := a.metrics.RegisterStoreSizes(a.Store.Sizes); err != nil {
		return err
	}
	return a.routes(o.Info)
}

// bootstrap creates the first administrator from the configuration.
func (a *App) bootstrap(ctx context.Context) error {
	any, err := a.Users.Any(ctx)
	if err != nil || any {
		return err
	}
	if !a.cfg.Bootstrap.Password.IsSet() {
		a.log.Warn("no user exists; set bootstrap.password or run: foreman create-admin")
		return nil
	}
	u, err := a.Users.Create(System(ctx, "bootstrap"), identity.UserInput{
		Username: a.cfg.Bootstrap.Username, Roles: []rbac.Role{identity.RoleAdmin}, Password: a.cfg.Bootstrap.Password.Value(),
	})
	if err != nil {
		return fmt.Errorf("create first administrator: %w", err)
	}
	a.log.Info("created the first administrator", "username", u.Username)
	return nil
}

// URL is where browsers reach the server.
func (a *App) URL() string { return a.cfg.PublicURL() }

// Log is the server's logger.
func (a *App) Log() *slog.Logger { return a.log }

// System returns ctx with Foreman itself as the audit actor.
func System(ctx context.Context, name string) context.Context {
	return store.WithActor(ctx, audit.Actor{Kind: "system", ID: name, Name: name})
}

func (a *App) routes(info buildinfo.Info) error {
	proxies, err := httpmw.ParsePrefixes(a.cfg.HTTP.TrustedProxies...)
	if err != nil {
		return fmt.Errorf("http.trusted_proxies: %w", err)
	}
	ops := &httpapi.Operations{}
	httpapi.AddUsers(ops, a.Users)
	httpapi.AddTasks(ops, a.Tasks)
	httpapi.AddImages(ops, a.Images)
	httpapi.AddSettings(ops, a.Store)
	httpapi.AddRuns(ops, a.Runs)
	httpapi.AddTaskState(ops, a.Runs)
	httpapi.AddTerminal(ops, a.Runs)
	httpapi.AddAgents(ops, a.Agents, a.URL())
	httpapi.AddCredentials(ops, a.Creds)
	httpapi.AddPools(ops, a.Creds)
	httpapi.AddPrices(ops, a.Runs)
	httpapi.AddMCPServers(ops, a.MCP)
	httpapi.AddTriggers(ops, a.Triggers)
	httpapi.AddPulse(ops, a.Pulse)
	httpapi.AddSystem(ops, info, a.health, a.Store.Chain)

	api := http.NewServeMux()
	a.API = ops.Mount(api, info.Version)
	api.Handle("GET "+httpapi.Prefix+"/changes", httpapi.SignedIn().Guard(drained(changefeed.Handler(a.Store.Read(), a.Store.Changes,
		changefeed.WithFilter(func(ctx context.Context, c changefeed.Change) bool { return httpapi.MaySee(ctx, c.Type) }),
		changefeed.WithGuard(a.streamGuard)))))

	api.Handle("GET "+httpapi.Prefix+"/runs/{run}/stream", httpapi.Can(identity.RunsRead).Guard(drained(httpapi.RunStream(a.Runs, a.streamGuard, a.log))))
	api.Handle("GET "+httpapi.Prefix+"/runs/{run}/terminal/stream", httpapi.Can(identity.RunsSensitive).Guard(drained(httpapi.TerminalStream(a.Runs, a.streamGuard, a.log))))
	api.Handle("GET "+httpapi.Prefix+"/runs/{run}/terminal.cast", httpapi.Can(identity.RunsSensitive).Guard(httpapi.TerminalCast(a.Runs)))
	api.Handle("GET "+httpapi.Prefix+"/runs/{run}/artifacts/{artifact}/content", httpapi.SignedIn().Guard(httpapi.ArtifactContent(a.Runs)))
	api.Handle("GET "+httpapi.Prefix+"/tasks/{task}/state/{kind}/versions/{version}/files/{path...}", httpapi.Can(identity.RunsSensitive).Guard(httpapi.StateFileContent(a.Runs)))
	api.Handle("GET "+httpapi.Prefix+"/tasks/{task}/state/{kind}/versions/{version}/download", httpapi.Can(identity.RunsSensitive).Guard(httpapi.StateDownload(a.Runs)))
	agentAPI := &agentapi.Server{Agents: a.Agents, Runs: a.Runs, Creds: a.Creds, Log: a.log,
		ClaudeCode: func(ctx context.Context) (string, error) {
			c, err := settings.Get[settings.Containers](ctx, a.Store.Read())
			return c.ClaudeCode, err
		},
		MCP: &gateway.MCP{Runs: a.Runs, Servers: a.MCP, Log: a.log}, Broker: &broker.Broker{
			Runs: a.Runs, Creds: a.Creds, Log: a.log,
			Client: &http.Client{Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 15 * time.Minute, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
			}},
		}}

	authed := a.authenticate(api)
	mcpH, err := a.mcpHandler(authed, info.Version)
	if err != nil {
		return err
	}

	link, err := terralink.New(terralink.Services{
		Store: a.Store, Tasks: a.Tasks, Triggers: a.Triggers, MCP: a.MCP, Credentials: a.Creds, Images: a.Images, Log: a.log,
	})
	if err != nil {
		return err
	}
	linkH, err := terralink.Handler(link, a.log)
	if err != nil {
		return err
	}
	// Terraform sends a token and no cookies: without one the Link answers
	// in its own protocol, not with the browser's sign-in checks.
	bearer := a.auth.Bearer()(withActor(linkH))
	linkOpen := linkH
	linkH = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			linkOpen.ServeHTTP(w, r)
			return
		}
		bearer.ServeHTTP(w, r)
	})

	ui, err := webui.Handler("/api", terralink.Prefix, "/.well-known", MCPPath, strings.TrimSuffix(triggers.HookPrefix, "/"))
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle(a.auth.Prefix()+"/", a.auth.Handler())
	mux.Handle(httpapi.Prefix+"/", authed)
	mux.Handle(MCPPath, mcpH)
	mux.Handle(terralink.Prefix+"/", linkH)
	mux.Handle("GET "+terralink.Discovery, linkH)
	mux.Handle("POST "+triggers.HookPrefix+"{id}", a.Triggers.Webhook())
	mux.Handle(agentapi.Prefix+"/", agentAPI.Handler())
	mux.Handle("GET /healthz", a.health.Liveness())
	mux.Handle("GET /readyz", a.health.Readiness())
	mux.Handle("GET /metrics", a.authenticate(httpapi.Can(identity.SettingsRead).Guard(a.metrics.Handler())))
	mux.Handle("/", ui)

	a.handler = httpmw.Chain(
		httpmw.RequestID(httpmw.RequestIDConfig{}),
		httpmw.Resolver{Trusted: proxies}.Middleware,
		httpmw.AccessLog(httpmw.AccessLogConfig{Logger: a.log}),
		a.metrics.HTTPMiddleware,
		httpmw.Recover(a.log, nil),
		httpmw.SecurityHeaders(httpmw.SecurityConfig{CSP: func(*http.Request, string) string { return "" }}), // the UI sends its own
		httpmw.NoStore("/api"),
		httpmw.WriteProgress(),
		limitBody,
		a.auditMeta,
	)(mux)
	return nil
}

// limitBody caps request bodies, except for agents, whose uploads and model
// requests have their own limits.
func limitBody(next http.Handler) http.Handler {
	limited := httpmw.LimitBody(maxBody, nil)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, agentapi.Prefix+"/") {
			next.ServeHTTP(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	})
}

// authenticate uses the API token when one is sent and the session otherwise,
// and makes the caller the audit actor.
func (a *App) authenticate(next http.Handler) http.Handler {
	next = withActor(next)
	browser, bearer := a.auth.Browser()(next), a.auth.Bearer()(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			bearer.ServeHTTP(w, r)
			return
		}
		browser.ServeHTTP(w, r)
	})
}

func withActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := webapi.PrincipalFrom(r.Context()); ok {
			actor := audit.Actor{Kind: audit.KindUser, ID: p.UserID, Name: p.Username}
			if p.FromToken() {
				actor.Via = "token " + p.TokenID
			}
			r = r.WithContext(store.WithActor(r.Context(), actor))
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) auditMeta(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(audit.WithMeta(r.Context(), audit.Meta{
			RequestID: httpmw.RequestIDFrom(r.Context()), IP: httpmw.ClientIPFrom(r.Context()), UserAgent: r.UserAgent(), Via: "http",
		})))
	})
}

// streamGuard ends a stream when its session does.
func (a *App) streamGuard(r *http.Request) sse.Guard {
	s, ok := session.FromContext(r.Context())
	if !ok { // an API token: checked again when the client reconnects
		return sse.Guard{}
	}
	w := a.sessions.Watch(s)
	context.AfterFunc(r.Context(), w.Close)
	return sse.Guard{Signal: w.C, Every: time.Minute, Check: func(ctx context.Context) error {
		list, err := a.sessions.List(ctx, s.UserID)
		if err != nil {
			return err
		}
		for _, cur := range list {
			if cur.ID == s.ID {
				return nil
			}
		}
		return sse.ErrUnauthenticated
	}}
}

// Handler is the whole HTTP application.
func (a *App) Handler() http.Handler { return a.handler }

// Run serves until ctx ends, then drains.
func (a *App) Run(ctx context.Context) error {
	cfg := httpserver.Config{Addr: a.cfg.HTTP.Listen, Logger: a.log}
	if a.cfg.HTTP.TLSCert != "" {
		cert, err := httpserver.NewCertReloader(a.cfg.HTTP.TLSCert, a.cfg.HTTP.TLSKey, httpserver.WithCertLogger(a.log))
		if err != nil {
			return err
		}
		cfg.TLS = cert.TLSConfig()
	}
	group := &httpserver.Group{Logger: a.log}
	srv := httpserver.New(a.handler, cfg)
	drain.CloseSilent(srv)
	if a.listener != nil {
		group.AddListener("api", srv, a.listener)
	} else {
		group.Add("api", srv)
	}
	if err := group.Listen(ctx); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = jobs.Periodic(ctx, "housekeeping", housekeeping, a.housekeeping) }()
	go func() { _ = jobs.Periodic(ctx, "runs", sweepEvery, a.Runs.Sweep) }()
	go func() { _ = jobs.Periodic(ctx, "retention", 10*time.Minute, a.retain) }()
	go a.Triggers.Scheduler(ctx)
	go a.Pulse.Run(ctx)
	a.health.MarkReady()
	a.log.Info("foreman is ready", "url", a.cfg.PublicURL(), "listen", group.Addr("api").String())
	context.AfterFunc(ctx, a.health.MarkStopping)
	return group.Run(ctx)
}

func (a *App) housekeeping(ctx context.Context) error {
	_, err := sqlstore.Purge(ctx, a.Store.DB, time.Now(), sqlstore.PurgeOptions{})
	latest, lerr := changefeed.Latest(ctx, a.Store.Read())
	if lerr == nil && latest > changesKept {
		_, lerr = changefeed.Prune(ctx, a.Store.Write(), latest-changesKept)
	}
	return errors.Join(err, lerr)
}

// retain removes what retention says is due.
func (a *App) retain(ctx context.Context) error {
	keep, err := settings.Get[settings.Retention](ctx, a.Store.Read())
	if err != nil {
		return err
	}
	n, err := a.Runs.Retain(ctx, time.Now(), keep.RunsDays)
	if n != (runs.Retained{}) {
		a.log.Info("retention", "logs", n.Logs, "files", n.Files, "runs", n.Runs)
	}
	return err
}

// Close releases the database.
func (a *App) Close() error {
	a.MCP.Close()
	return a.Store.Close()
}

// ErrNoTerminal is returned when a password is needed but cannot be asked for.
var ErrNoTerminal = apperr.New(apperr.CodeInvalid, "no password given")
