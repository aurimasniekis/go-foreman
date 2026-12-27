# Backup and restore

Everything Foreman knows is in its data directory (`data.dir`):

| Path | Contents | Back up |
|---|---|---|
| `foreman.db` (and `-wal`, `-shm`) | Tasks, runs, triggers, settings, users, tokens, the audit log, encrypted secrets | With `foreman backup`, not by copying |
| `runs/` | Run events, terminal recordings, transcripts, results, logs and workspace archives | Copy (`rsync`, `restic`, snapshots) |
| `tasks/` | Versions of what tasks keep between runs ([memory and storage](memory.md)) | Copy, together with `runs/` |
| `master.key` | The key that decrypts stored secrets, unless it is set in the configuration | **Separately**, somewhere safe |
| `snapshots/` | Copies of the database taken before migrations | Not needed |
| `backups/` | Where `foreman backup` writes by default | Move them off the machine |

Execution hosts keep nothing that needs a backup: containers and their files are removed when runs end.

## Back up

`foreman backup` writes a consistent copy of the database (SQLite's `VACUUM INTO`) while the server keeps running:

```sh
foreman backup -config foreman.yaml -o /backups/foreman-$(date +%F).db
docker compose exec foreman foreman backup        # to backups/ in the data volume
```

Without `-o` the copy goes to `backups/foreman-<time>.db` in the data directory. Copy `runs/` and `tasks/` after it.
A run that ends between the two copies may have files without a database row, or the other way round; both are
harmless.

Without the master key, a backup restores everything except stored secrets: credentials, MCP server headers, Pulse
credentials, webhook secrets and two-factor enrolments would have to be set again.

## Restore

1. Stop the server.
2. Move `foreman.db` and, if they exist, `foreman.db-wal` and `foreman.db-shm` aside **together**, then put the copy in place as
   `foreman.db`. Keep the moved files until you have confirmed the restore: after a crash the newest data can be in the
   `-wal` file.
3. Restore `runs/`, `tasks/` and the master key.
4. Start the server. It brings the schema up to date by itself.

Runs that were active in the copy are found without an agent and are retried or marked `lost` when their lease ends.
Execution agents keep their tokens, which are in the database.
