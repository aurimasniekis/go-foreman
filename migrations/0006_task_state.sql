-- What tasks keep between their runs: versions of their memory and storage,
-- each a file in data/tasks/<task-id>/<kind>/<version>.tar.zst. The newest
-- version is the one the next run starts from.
CREATE TABLE task_state (
    task_id    TEXT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('memory', 'storage')),
    version    INTEGER NOT NULL,
    format     TEXT NOT NULL DEFAULT 'tar+zstd',
    size       INTEGER NOT NULL,             -- bytes of the archive
    sha256     TEXT NOT NULL,
    files      INTEGER NOT NULL DEFAULT 0,
    bytes      INTEGER NOT NULL DEFAULT 0,   -- of the files, unpacked
    path       TEXT NOT NULL,                -- relative to the data directory
    run_id     TEXT NOT NULL DEFAULT '',     -- the run that left it; empty for a restore
    attempt_id TEXT NOT NULL DEFAULT '',
    restored_from INTEGER NOT NULL DEFAULT 0,
    created_by TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, kind, version)
) STRICT, WITHOUT ROWID;

-- The highest version each kind of a task ever had, so that a number is
-- never given twice, even after the versions were cleared.
CREATE TABLE task_state_counters (
    task_id TEXT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind    TEXT NOT NULL,
    last    INTEGER NOT NULL,
    PRIMARY KEY (task_id, kind)
) STRICT, WITHOUT ROWID;

-- The versions an attempt started from, by kind; 0: none. The attempt's
-- state is kept only if they are still the newest when it ends.
ALTER TABLE run_attempts ADD COLUMN state_base TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(state_base));
