-- A section's sealed secret, such as the NATS credentials of Pulse. It never
-- appears in value, which the API returns.
ALTER TABLE settings ADD COLUMN secret BLOB;

-- Positions of readers that go through a table in order, such as the
-- publisher of run events to Pulse.
CREATE TABLE cursors (
    name  TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;
CREATE INDEX runs_started ON runs (started_at, id) WHERE started_at > 0;
CREATE INDEX runs_finished ON runs (finished_at, id) WHERE finished_at > 0;
