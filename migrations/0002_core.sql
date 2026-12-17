-- Times are Unix milliseconds; 0 means never. Money is in units of 1e-10 USD.

CREATE TABLE settings (
    section    TEXT PRIMARY KEY,
    value      TEXT NOT NULL CHECK (json_valid(value)),
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE tasks (
    id              TEXT PRIMARY KEY,
    slug            TEXT NOT NULL,
    name            TEXT NOT NULL,
    enabled         INTEGER NOT NULL DEFAULT 1,
    revision        INTEGER NOT NULL,
    next_run_number INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    created_by      TEXT NOT NULL,
    updated_at      INTEGER NOT NULL,
    updated_by      TEXT NOT NULL,
    deleted_at      INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX tasks_slug ON tasks (slug) WHERE deleted_at = 0;

CREATE TABLE task_revisions (
    task_id    TEXT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    revision   INTEGER NOT NULL,
    spec       TEXT NOT NULL CHECK (json_valid(spec)),
    note       TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    created_by TEXT NOT NULL,
    PRIMARY KEY (task_id, revision)
) STRICT, WITHOUT ROWID;

CREATE TABLE agents (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    labels       TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(labels)),
    max_runs     INTEGER NOT NULL DEFAULT 2,
    enabled      INTEGER NOT NULL DEFAULT 1,
    draining     INTEGER NOT NULL DEFAULT 0,
    token_id     TEXT NOT NULL DEFAULT '',
    host         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(host)),
    version      TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE images (
    id          TEXT PRIMARY KEY,
    ref         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    is_default  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE registries (
    id         TEXT PRIMARY KEY,
    host       TEXT NOT NULL UNIQUE,
    username   TEXT NOT NULL,
    password   BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE credentials (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    kind           TEXT NOT NULL CHECK (kind IN ('api_key', 'oauth_token')),
    base_url       TEXT NOT NULL DEFAULT '',
    secret         BLOB NOT NULL,
    hint           TEXT NOT NULL,
    enabled        INTEGER NOT NULL DEFAULT 1,
    models         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(models)),
    max_runs       INTEGER NOT NULL DEFAULT 0,
    health         TEXT NOT NULL DEFAULT 'unknown' CHECK (health IN ('unknown', 'ok', 'cooldown', 'rejected')),
    health_reason  TEXT NOT NULL DEFAULT '',
    cooldown_until INTEGER NOT NULL DEFAULT 0,
    last_used_at   INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT;

CREATE TABLE pools (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    strategy   TEXT NOT NULL CHECK (strategy IN ('round_robin', 'priority')),
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX pools_default ON pools (is_default) WHERE is_default = 1;

CREATE TABLE pool_members (
    pool_id       TEXT NOT NULL REFERENCES pools (id) ON DELETE CASCADE,
    credential_id TEXT NOT NULL REFERENCES credentials (id) ON DELETE CASCADE,
    priority      INTEGER NOT NULL DEFAULT 0,
    weight        INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (pool_id, credential_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE prices (
    model          TEXT PRIMARY KEY,
    input          TEXT NOT NULL,
    output         TEXT NOT NULL,
    cache_read     TEXT NOT NULL,
    cache_write    TEXT NOT NULL,
    cache_write_1h TEXT NOT NULL,
    updated_at     INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE TABLE mcp_servers (
    id            TEXT PRIMARY KEY,
    slug          TEXT NOT NULL UNIQUE,
    name          TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    url           TEXT NOT NULL,
    headers       BLOB,
    header_names  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(header_names)),
    enabled       INTEGER NOT NULL DEFAULT 1,
    allow_private INTEGER NOT NULL DEFAULT 0,
    tools         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tools)),
    checked_at    INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE triggers (
    id         TEXT PRIMARY KEY,
    task_id    TEXT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('pulse', 'webhook', 'schedule')),
    name       TEXT NOT NULL,
    enabled    INTEGER NOT NULL DEFAULT 1,
    config     TEXT NOT NULL CHECK (json_valid(config)),
    secret     BLOB,
    next_at    INTEGER NOT NULL DEFAULT 0,
    last_at    INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX triggers_task ON triggers (task_id);
CREATE INDEX triggers_next ON triggers (next_at) WHERE kind = 'schedule' AND enabled = 1 AND next_at > 0;

CREATE TABLE deliveries (
    id          TEXT PRIMARY KEY,
    trigger_id  TEXT NOT NULL REFERENCES triggers (id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('started', 'skipped', 'rejected')),
    run_id      TEXT NOT NULL DEFAULT '',
    reason      TEXT NOT NULL DEFAULT '',
    payload     TEXT NOT NULL DEFAULT '',
    received_at INTEGER NOT NULL,
    UNIQUE (trigger_id, external_id)
) STRICT;
CREATE INDEX deliveries_recent ON deliveries (trigger_id, received_at DESC);

CREATE TABLE runs (
    id             TEXT PRIMARY KEY,
    task_id        TEXT NOT NULL REFERENCES tasks (id),
    number         INTEGER NOT NULL,
    revision       INTEGER NOT NULL,
    state          TEXT NOT NULL,
    reason         TEXT NOT NULL DEFAULT '',
    message        TEXT NOT NULL DEFAULT '',
    trigger_kind   TEXT NOT NULL,
    trigger_id     TEXT NOT NULL DEFAULT '',
    trigger_info   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(trigger_info)),
    created_by     TEXT NOT NULL DEFAULT '',
    rerun_of       TEXT NOT NULL DEFAULT '',
    spec           TEXT NOT NULL CHECK (json_valid(spec)),
    policy         TEXT NOT NULL CHECK (json_valid(policy)),
    model          TEXT NOT NULL DEFAULT '',
    attempt        INTEGER NOT NULL DEFAULT 0,
    attempt_id     TEXT NOT NULL DEFAULT '',
    agent_id       TEXT NOT NULL DEFAULT '',
    stop           TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    available_at   INTEGER NOT NULL,
    started_at     INTEGER NOT NULL DEFAULT 0,
    finished_at    INTEGER NOT NULL DEFAULT 0,
    usage          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(usage)),
    tokens         INTEGER NOT NULL DEFAULT 0,
    cost           INTEGER NOT NULL DEFAULT 0,
    cost_complete  INTEGER NOT NULL DEFAULT 1,
    turns          INTEGER NOT NULL DEFAULT 0,
    mcp_calls      INTEGER NOT NULL DEFAULT 0,
    last_seq       INTEGER NOT NULL DEFAULT 0,
    events_size    INTEGER NOT NULL DEFAULT 0,
    logs_until     INTEGER NOT NULL DEFAULT 0,
    logs_deleted   INTEGER NOT NULL DEFAULT 0,
    UNIQUE (task_id, number)
) STRICT;
CREATE INDEX runs_recent ON runs (created_at DESC, id DESC);
CREATE INDEX runs_task ON runs (task_id, created_at DESC);
CREATE INDEX runs_active ON runs (state, available_at) WHERE finished_at = 0;
CREATE INDEX runs_logs ON runs (logs_until) WHERE logs_deleted = 0 AND logs_until > 0;

CREATE TABLE run_attempts (
    id            TEXT PRIMARY KEY,
    run_id        TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    number        INTEGER NOT NULL,
    agent_id      TEXT NOT NULL,
    agent_name    TEXT NOT NULL,
    credential_id TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL,
    lease_until   INTEGER NOT NULL,
    last_event    INTEGER NOT NULL DEFAULT 0,
    environment   TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(environment)),
    outcome       TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    message       TEXT NOT NULL DEFAULT '',
    usage         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(usage)),
    assigned_at   INTEGER NOT NULL,
    started_at    INTEGER NOT NULL DEFAULT 0,
    finished_at   INTEGER NOT NULL DEFAULT 0,
    UNIQUE (run_id, number)
) STRICT;
CREATE INDEX run_attempts_active ON run_attempts (agent_id, lease_until) WHERE finished_at = 0;

-- Where every n-th event of a run starts in its file.
CREATE TABLE run_event_index (
    run_id TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    seq    INTEGER NOT NULL,
    offset INTEGER NOT NULL,
    PRIMARY KEY (run_id, seq)
) STRICT, WITHOUT ROWID;

CREATE TABLE artifacts (
    id          TEXT PRIMARY KEY,
    run_id      TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    attempt_id  TEXT NOT NULL,
    category    TEXT NOT NULL CHECK (category IN ('result', 'log', 'workspace')),
    kind        TEXT NOT NULL,
    name        TEXT NOT NULL,
    media_type  TEXT NOT NULL,
    size        INTEGER NOT NULL,
    sha256      TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    path        TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL DEFAULT 0,
    deleted_at  INTEGER NOT NULL DEFAULT 0,
    UNIQUE (attempt_id, category, name)
) STRICT;
CREATE INDEX artifacts_run ON artifacts (run_id);
CREATE INDEX artifacts_expiry ON artifacts (expires_at) WHERE deleted_at = 0 AND expires_at > 0;

CREATE TABLE mcp_calls (
    id          INTEGER PRIMARY KEY,
    run_id      TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    attempt_id  TEXT NOT NULL,
    server      TEXT NOT NULL,
    tool        TEXT NOT NULL,
    allowed     INTEGER NOT NULL,
    status      TEXT NOT NULL,
    message     TEXT NOT NULL DEFAULT '',
    arguments   TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL,
    at          INTEGER NOT NULL
) STRICT;
CREATE INDEX mcp_calls_run ON mcp_calls (run_id, id);
CREATE INDEX mcp_calls_server ON mcp_calls (server, at DESC);
