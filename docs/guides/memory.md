# Memory and storage

A run's container is thrown away when the run ends. A task that should remember something between its runs can keep
two things, each optional, set under **Advanced** in the task editor (`persistence` in the specification):

```json
"persistence": { "memory": true, "storage": true, "storage_mb": 256, "save": "success" }
```

| Kind | In the container | What it is |
|---|---|---|
| `memory` | `/memory` | Claude Code's own [auto memory](https://code.claude.com/docs/en/memory) (`MEMORY.md` and topic files). Claude Code reads it when a session starts and keeps it up to date; at most 16 MB and 1,000 files |
| `storage` | `/storage` | Files the task keeps for its later runs; the system prompt tells the model so. At most `storage_mb` (default 256, at most 1,024 and the container policy's disk limit) and 100,000 files |

A run starts from the newest version of each and, when it ends, saves what it left as a new version. A [one-off run](runs.md#one-off-runs) keeps neither.

![Memory of Parse feed: four versions, each saved by a run, the newest selected, with its files and MEMORY.md shown](../../site/public/screenshots/task-memory.png "Memory and storage of a task")

## How it behaves

- **Where it lives.** On the server, not on an execution host: `data/tasks/<task id>/<kind>/<version>.tar.zst`, a tar
  stream compressed with zstd. Every save is a new version; the newest 10 are kept. Any agent can run the task.
- **When it is saved.** `save: success` (the default) keeps what succeeded runs leave; `always` also what failed,
  timed-out and over-budget runs leave. Cancelled runs and attempts that are tried again never save. A run's events say
  what was kept and, if nothing was, why: the outcome, a directory over its limit, or a newer version saved meanwhile.
- **One writer.** A task with memory or storage runs one run at a time: `overlap: parallel` and `max_runs` above 1 are
  refused. A run saves only if the version it started from is still the newest, so a run that was overtaken by a
  restore never overwrites newer state.
- **The image.** It needs `/memory` and `/storage` owned by user 10001. `foreman-claude` has them, so build custom
  images `FROM foreman-claude`. A run without them fails with `image_incompatible`.
- **What is kept.** Files and directories only; links, devices and pipes are left out. Unpacking refuses absolute
  paths, `..`, links and anything over the limits.

## Managing it

The task's **Memory** page lists the versions of each kind, which run saved them and how large they are, and shows the
files of a version, with text files readable in place.

| Action | API | Needs |
|---|---|---|
| List the versions | `GET /api/v1/tasks/{task}/state` | `runs:read` |
| List a version's files | `GET /api/v1/tasks/{task}/state/{kind}/versions/{n}/files` | `runs:sensitive`, as runs wrote the contents |
| Read one file as plain text (text files up to 1 MB) | `GET …/versions/{n}/files/{path}` | `runs:sensitive` |
| Download a version as `<slug>-<kind>-v<n>.tar.zst` | `GET …/versions/{n}/download` | `runs:sensitive` |
| Make an old version the newest | `POST /api/v1/tasks/{task}/state/{kind}/versions/{n}/restore` | `tasks:write` |
| Remove every version of a kind | `DELETE /api/v1/tasks/{task}/state/{kind}` | `tasks:write` |

Inspect a download with `tar --zstd -tvf parse-feed-memory-v3.tar.zst`.

Back up `tasks/` in the data directory together with `runs/` ([backup and restore](backup.md)).
