-- Retention: runs that ended and have no deadlines yet, and files that are due.
CREATE INDEX runs_unplanned ON runs (finished_at) WHERE finished_at > 0 AND logs_until = 0;
CREATE INDEX runs_ended ON runs (finished_at) WHERE finished_at > 0;
CREATE INDEX artifacts_due ON artifacts (expires_at) WHERE deleted_at = 0 AND expires_at > 0;
