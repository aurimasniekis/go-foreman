-- What a one-off run was started from. Empty for the runs of a task, whose
-- definition is in task_revisions.
ALTER TABLE runs ADD COLUMN definition TEXT NOT NULL DEFAULT ''
    CHECK (definition = '' OR json_valid(definition));

-- One-off runs belong to this built-in task. It is stored as deleted and has
-- no revision, so nothing lists, opens, changes or triggers it. No other task
-- can have its slug: slugs have no underscore.
INSERT INTO tasks (id, slug, name, enabled, revision, created_at, created_by, updated_at, updated_by, deleted_at)
VALUES ('tsk_one_off', 'one_off', 'One-off runs', 0, 0, 0, '', 0, '', 1);
