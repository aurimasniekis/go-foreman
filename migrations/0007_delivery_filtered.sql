-- A delivery may be filtered: its trigger's condition was not met.
CREATE TABLE deliveries_new (
    id          TEXT PRIMARY KEY,
    trigger_id  TEXT NOT NULL REFERENCES triggers (id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('started', 'skipped', 'rejected', 'filtered')),
    run_id      TEXT NOT NULL DEFAULT '',
    reason      TEXT NOT NULL DEFAULT '',
    payload     TEXT NOT NULL DEFAULT '',
    received_at INTEGER NOT NULL,
    UNIQUE (trigger_id, external_id)
) STRICT;
INSERT INTO deliveries_new SELECT id, trigger_id, external_id, status, run_id, reason, payload, received_at FROM deliveries;
DROP TABLE deliveries;
ALTER TABLE deliveries_new RENAME TO deliveries;
CREATE INDEX deliveries_recent ON deliveries (trigger_id, received_at DESC);
