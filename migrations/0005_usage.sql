-- Model usage by hour, run, model and credential, for the Usage page. It is
-- kept apart from runs so it outlives run retention, and nothing references
-- it. Tokens and cost are added as the broker counts them or the runner
-- reports them; requests are the provider requests the broker saw.
CREATE TABLE usage_hours (
    hour          INTEGER NOT NULL, -- Unix milliseconds at the start of the UTC hour
    run_id        TEXT NOT NULL,
    task_id       TEXT NOT NULL,
    credential_id TEXT NOT NULL DEFAULT '',
    agent_id      TEXT NOT NULL DEFAULT '',
    trigger_kind  TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL,
    input         INTEGER NOT NULL DEFAULT 0,
    output        INTEGER NOT NULL DEFAULT 0,
    cache_read    INTEGER NOT NULL DEFAULT 0,
    cache_write   INTEGER NOT NULL DEFAULT 0,
    cost          INTEGER NOT NULL DEFAULT 0,
    unpriced      INTEGER NOT NULL DEFAULT 0, -- tokens that had no price
    requests      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (hour, run_id, model, credential_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX usage_hours_run ON usage_hours (run_id, model);

-- Runs from before: their whole usage in the hour they started, under the
-- run's model and its last attempt's credential.
INSERT INTO usage_hours (hour, run_id, task_id, credential_id, agent_id, trigger_kind, model, input, output, cache_read, cache_write, cost, unpriced)
SELECT (COALESCE(NULLIF(r.started_at, 0), r.created_at) / 3600000) * 3600000, r.id, r.task_id, COALESCE(a.credential_id, ''), r.agent_id,
       r.trigger_kind, r.model,
       COALESCE(json_extract(r.usage, '$.input'), 0), COALESCE(json_extract(r.usage, '$.output'), 0),
       COALESCE(json_extract(r.usage, '$.cache_read'), 0), COALESCE(json_extract(r.usage, '$.cache_write'), 0),
       r.cost, CASE WHEN r.cost_complete THEN 0 ELSE 1 END
FROM runs r LEFT JOIN run_attempts a ON a.id = r.attempt_id
WHERE r.tokens > 0 OR COALESCE(json_extract(r.usage, '$.cache_read'), 0) > 0;
