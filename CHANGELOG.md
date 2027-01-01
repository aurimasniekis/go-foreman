# Changelog

All notable changes are recorded here, following [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions
follow [Semantic Versioning](https://semver.org/). A release needs a `## [x.y.z] - YYYY-MM-DD` section; the release
workflow copies it into the release notes.

## [Unreleased]

## [0.6.0] - 2027-01-01

### Added

- **Select all**, **Select read-only** and **Clear** for each MCP server's tools in the task editor, with a count of the
  selected tools.

## [0.5.0] - 2026-12-31

### Upgrading

- This release changes the database when the server first starts: a migration adds a column to `runs` and a built-in
  task that holds one-off runs. Before the migration, the server keeps a copy of the database in `snapshots/`.
- Going back to 0.4.2 needs that copy. 0.4.2 does not start on the migrated database. Stop the server and restore the
  copy made before the upgrade, as [backup and
  restore](https://github.com/aurimasniekis/go-foreman/blob/main/docs/guides/backup.md#restore) describes. Everything
  stored since the upgrade is lost, one-off runs and their results included.

### Added

- One-off runs: a run without a task, from its own definition. `POST /runs` starts one and needs `tasks:write` and
  `tasks:run`. The web app starts one with **One-off run** on Runs and Tasks; a finished one can be run again, edited
  and run again, or saved as a task. One-off runs keep no memory, storage or workspace, are listed with the other runs,
  are one row in usage, **One-off runs**, and are published to Pulse with the task `one_off`.
- `POST /runs` takes an `Idempotency-Key` header: a retry with the same key and definition within 24 hours starts no
  second run. The keys are kept in memory, so a restart of the server forgets them.

### Changed

- A model name (`runtime.model`, and the default model in the settings) may be at most 200 characters.

### Fixed

- Saving a task in the web app keeps empty parts of its result and input schema, such as a property without keywords or
  an empty default. They were dropped, which could leave a result that no run can deliver.
- Changing the environment variables of a task in the web app no longer changes the others: empty values are kept, a
  variable keeps its exact value while its line is unchanged, and a value of several lines is shown on one line, with
  `⏎` for each line break.

## [0.4.2] - 2026-12-31

### Fixed

- The agent stops everything it runs for an attempt before it removes the attempt's container. Before, it could go on
  asking Docker to run a command in the removed container several times a second until the agent restarted.

## [0.4.1] - 2026-12-28

### Changed

- Creating or revoking your own API token is stored only while the session that asks for it is live and the account
  is enabled.
- The restore guide moves `foreman.db`, `-wal` and `-shm` aside together and keeps them until the restore is confirmed.

## [0.4.0] - 2026-12-27

### Upgrading

- No database migration and no new configuration.
- Scripts, Terraform and MCP clients need a new API token after an administrator disables the account, sets its
  password or resets its two-factor authentication.

### Changed

- Disabling or enabling an account, setting its password or resetting its two-factor authentication revokes the
  account's API tokens for good, and the audit entry says how many. Changing your own password under **Settings →
  Authentication**, or an account's name or roles, keeps them.
- A two-factor reset signs the user out everywhere, also an administrator who resets their own.
- A change is stored only while its caller may make it, through the API, the admin MCP server and Terraform alike. If
  access ends or a permission is lost while the request is under way, the answer is `401` or `403`, nothing is stored and
  the audit log has a `denied` entry whose action is the name of the change, without a target.
- A change to your own password, two-factor authentication or single sign-on identities is stored only while the
  session that asks for it is live.
- Live views (the change feed, a run's events and its terminal) end when access ends or permissions change, for a
  revoked API token within 30 seconds. The web app connects again if access remains; other clients have to connect
  again themselves.
- A webhook call is stored only while the trigger is enabled and has the secret the caller used. An execution agent's
  token is checked again when its sync is stored: after you rotate it, the agent needs the new one. To keep its runs, stop
  the agent, rotate the token and start it with the new one within about a minute.
- Linking a single sign-on identity to an account with two-factor authentication needs a session that has passed it.
- Unlinking an identity also ends older single sign-on sessions whose provider is no longer configured.
- A new or changed role takes effect once it is stored, also when the request ends early.

## [0.3.1] - 2026-12-27

### Fixed

- Saving an edit no longer fails with 412 Precondition Failed behind a proxy or CDN that marks the `ETag` weak
  (`W/"…"`) when it compresses an answer. `If-Match` now accepts such a tag for the version it names.
- Requests no longer fail with an internal error after another request was cancelled at the wrong moment.

## [0.3.0] - 2026-12-26

### Changed

- On desktop the sidebar and page headers are roomier, and the Home, Runs, Tasks, Usage, task and run pages show their
  section's icon beside the title.
- The task, new task, history and memory pages are as wide as the Runs and Tasks lists. On the task page, Description
  and Labels sit side by side under Name and Slug, and a single-line field on a line of its own ends where the left
  column does; other text areas and code editors use the whole width.

### Fixed

- A long failure message no longer stretches the Runs table and cuts off its right-hand columns; it ends with an
  ellipsis, and pointing at it or opening the run shows the full text. Long names, file names and notes in other tables
  no longer widen them either.
- The account button of the collapsed sidebar now has the initials it shows in its accessible name, so voice control
  finds it by them.

## [0.2.2] - 2026-12-22

### Security

- OpenTelemetry, which the Docker client pulls in, is now 1.47.0 (GHSA-q7gw-24fr-5p69), with the matching `otelhttp`
  0.72.0.

### Fixed

- The server no longer waits out its 15 s shutdown deadline, and logs `context deadline exceeded`, while something is
  listening. The web interface's event streams, MCP `subscriptions/listen` streams and agents' long polls end as soon as
  shutdown begins; other requests in progress still finish.
- Shutting down no longer takes about 5 s longer while a browser or client holds a connection open on which it has sent
  nothing yet. Such a connection is closed 1 s after shutdown begins.
- The MCP server form explains that someone else changed the server when a save is refused for that reason.

## [0.2.1] - 2026-12-22

### Fixed

- Changing an execution agent no longer fails with `412 Precondition Failed` once the agent has synced since the edit
  was opened. The agent's ETag now covers its settings, not what its syncs report or how many runs it has.
- The execution agent form explains that someone else changed the agent when a save is refused for that reason.
- Changing a provider credential no longer fails with `412 Precondition Failed` once a run has used it, or its health or
  cooldown has changed, since the edit was opened. The credential's ETag now covers its settings only.
- Changing an MCP server no longer fails with `412 Precondition Failed` once its tools have been read again since the
  edit was opened.
- The credential form explains that someone else changed the credential when a save is refused for that reason.

## [0.2.0] - 2026-12-20

### Added

- Execution agents: `-cgroup-parent` / `FOREMAN_AGENT_CGROUP_PARENT` creates every run container under a cgroup, such
  as a systemd slice, so all runs of an agent can be capped together.

## [0.1.0] - 2026-12-17

The first version.

### Added

- Tasks: a prompt with templated inputs, an input JSON Schema, allowed tools and MCP grants, container limits, budgets
  and the result a run must produce. Every change is a revision that can be restored.
- Runs in disposable Docker containers with interactive Claude Code under herdr-core, fully autonomous: tools are
  allowed or denied before the run, never asked about.
- Results submitted through Foreman's tools and validated twice; reports, JSON and files as artifacts.
- Triggers: schedules with time zones and missed-run handling, webhooks with secrets, and Pulse (NATS) events.
  Webhooks and Pulse triggers may have an expr-lang condition, such as `event.data.value >= 30` for a Pulse state;
  deliveries that do not meet it are kept as filtered and start nothing.
- Execution agents on any number of Docker hosts, with leases, retries, draining and recovery after restarts.
- Claude Code kept current by the agents: they download each release of the chosen channel (`stable` by default,
  `latest`, or one version) from Anthropic, check it against its release manifest and lend it to the runs read-only.
  A release that does not start is passed over. The run image `foreman-claude` is published without Claude Code.
- Container network policies (none, an allowlist through an egress proxy, full), limits and image policies.
- A provider broker so API keys stay on the server; credential pools with priorities, health and run limits; model
  prices, cost and token budgets.
- An MCP gateway that authorizes every tool call against the run's grants.
- The web app: Home dashboard, runs with live and recorded terminal, transcript, tool calls with diffs and events;
  tasks, triggers and settings; installable as a PWA; desktop, laptop and phone layouts.
- Sign-in with passwords, two-factor authentication and OpenID Connect providers, with account creation rules and
  identity linking; roles and API tokens; a tamper-evident audit log.
- A REST API with an OpenAPI document, an MCP server for administrators, and Terraform resources through TerraLink.
- Retention of runs and their files; Prometheus metrics and health checks.
- `foreman backup`, server, agent and run images on Docker Hub, a Compose example and release archives with SBOMs.
- Memory and storage between runs: a task may keep Claude Code's auto memory (`/memory`) and a `/storage` directory.
  Both are stored on the server as zstd-compressed versions, the newest 10 kept, and can be browsed, downloaded,
  restored and cleared.
- A documentation website (VitePress, `site/`, published to GitHub Pages by the `pages` workflow): guides in
  `docs/guides/` that also read on GitHub, the HTTP API and admin MCP tool references generated from the OpenAPI
  document, the configuration reference generated by `make gen`, and screenshots of the real web app taken by
  `site/scripts/take-shots.mjs`.
