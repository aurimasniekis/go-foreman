# Changelog

All notable changes are recorded here, following [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions
follow [Semantic Versioning](https://semver.org/). A release needs a `## [x.y.z] - YYYY-MM-DD` section; the release
workflow copies it into the release notes.

## [Unreleased]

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
- `foreman backup`, server and agent container images, a Compose example and release archives with SBOMs.
- Memory and storage between runs: a task may keep Claude Code's auto memory (`/memory`) and a `/storage` directory.
  Both are stored on the server as zstd-compressed versions, the newest 10 kept, and can be browsed, downloaded,
  restored and cleared.
