# Integrations

What discovery found in the neighbouring projects on 2026-12-17, what Foreman takes from each, and what is missing.

## Findings that changed the plan

| Expected | Found |
| --- | --- |
| Orbit and Playhead build on go-x | Neither imports any go-x module; they copy code from each other |
| go-x has Docker, Terralink and Pulse packages | It has none of the three |
| Services already integrate with Terralink | None did. The server SDK lives in the provider repository; Foreman was the first service, and its needs shaped SDK v0.2.0 |
| Spaceman has a structured agent view with tool cards | It streams the terminal to the browser. The structured view is new work |
| The concept screenshots are attached | Only their placeholders arrived, so layouts follow the written description and Orbit |

## go-x

**Rule: before building a feature, look for a go-x module.** Use the released modules
(`git ls-remote --tags https://github.com/aurimasniekis/go-x`), not a local checkout, which can be behind. What is
missing goes to the go-x Spaceman space as a request.

| Feature | Module |
| --- | --- |
| Claude Code | `claude/interactive`, `claude/settings`, `claude/hooks`, `claude/transcript`, `claude/dialog` |
| Claude Code in the image | `claude/dist`: download checked against the release manifest |
| Terminals and recordings | `herdr/core`, `term/recording` |
| Commands, configuration, logs | `cli`, `config`, `logger`, `redact`, `buildinfo`, `fsguard` |
| HTTP | `httpserver`, `httpmw`, `humakit`, `apperr`, `spa`, `sse`, `health`, `metrics` |
| Database, live updates | `sqlitedb`, `sqlmigrate`, `changefeed`, `pubsub` |
| Encryption of stored secrets | `keyring`, `sqlkeystore` |
| Sign-in, roles, API tokens | `auth/webapi`, `auth/sqlstore`, `auth/session`, `auth/token`, `auth/password`, `auth/otp`, `auth/oidc`, `auth/rbac`, `ratelimit` |
| Audit log | `audit` with `auditchain`: hash-chained, details encrypted |
| MCP gateway and result tools | `mcpclient`, `mcpserver`, `mcpbridge` |
| Schedules, leases, timeouts | `cron`, `deadline` |
| Background work, publishing to Pulse | `jobs`, `outbox` |
| Artifacts | `objstore` |
| Cost | `llm/core` `Pricing`: exact money |
| Outbound requests | `netpolicy`, `backoff` |

### Looked at and not used

| Module | Why |
| --- | --- |
| `claude/headless` | Foreman runs Claude Code interactively (decision D1) |
| `llm/router`, `llm/anthropic` | They decode requests into their own model. Claude Code's requests must reach the API unchanged, so the broker forwards bytes and chooses the credential itself |

### Gaps

| Gap | Handling |
| --- | --- |
| `auditchain` cannot page newest first by sequence number | Foreman pages by time and drops what was shown; to be requested |
| `humakit` has only an in-memory idempotency store | Foreman stores its keys in SQLite; to be requested |
| User administration on top of `auth/webapi` | Left to applications by design. Foreman's store passes `webapitest` |
| No Docker engine client | Docker's client, in the agent only |

Closed: `claude/transcript` 0.3.0 reads the `cost-state` record with its per-model usage, as requested on 2026-12-17.

## Claude Code and herdr-core

- herdr-core is Apache-2.0, with static Linux builds and SHA-256 sums in its release manifest. The reference image can
  include it with its licence and notices. The manifest itself is not signed, so the image pins version and checksum.
- Claude Code is Anthropic's proprietary software, so the published run image does not contain it. The agents
  download it from Anthropic's release host with go-x `claude/dist`, which checks every download against the release
  manifest's SHA-256 and keeps a cache that never removes a version in use. The manifest's signature is not checked.
- go-x `claude/dist` v0.1.0 cannot install on macOS, which refuses to rename a read-only directory; agents run on
  Linux. The fix (rename, then make read-only) is on go-x's branch `fix/dist-macos-read-only-rename`.
- With an unreachable API the session stays in `starting` without an error, so the runner has its own start timeout.
- Claude Code writes `cost-state` when it exits, so the runner ends the session before it reads the final usage.

## Orbit and Playhead

Taken from Orbit: `web/src/components/ui`, `styles`, the application shell, the API client, the watch and
query-invalidation code, the settings layout, and the CI, Makefile, Dockerfile and release setup. Both projects are dark
charcoal with an indigo accent, which wins over the specification's "dark navy".

API conventions also follow Orbit: huma operations with a mandatory permission, OpenAPI 3.1, cursor pages, ETag with
`If-Match`, prefixed ULIDs. Errors use go-x's problem+json instead of Orbit's envelope, because `auth/webapi` and `apperr`
already produce it.

## Spaceman and Wisp

| Taken | From |
| --- | --- |
| Interactive launch, isolated core, hook relay, per-session MCP toolkit | Wisp `internal/worker` |
| Terminal live view and replay, resume by sequence, tail first | Both, `features/terminal` |
| Account kinds, limit detection, cooldown until the reported reset | Spaceman `internal/accounts`, `internal/fleet` |
| "Steps" and "full" views of one session, gap markers, per-tool totals | Wisp `brain.sessions.$thread.tsx` |

Foreman adds what they lack: token and cost tracking for interactive sessions, Markdown, diffs, virtualized lists.

## Pulse

`github.com/aurimasniekis/go-pulse/pkg/pulse`, v0.1.9.

- Signs in with a NATS `.creds` file. Subscribing with a durable needs a `durable` grant; **a missing grant appears as a
  timeout**, so the connection test says so.
- `Subscribe(ctx, filter, handler, Durable(name), OnlyNew(), ...)`. `OnlyNew` applies only when the consumer is created.
- Returning nil acknowledges, `Terminal(err)` gives up, other errors retry with backoff.
- Delivery is at least once and consumers must deduplicate. Foreman records `(trigger, event ID)` in the transaction that
  creates the run, which also covers overlapping patterns of one trigger.
- Cancelling the subscribe context does not stop delivery; `Stop` does.

## Terralink

`github.com/aurimasniekis/terraform-provider-terralink/sdk`: `link`, `schema`, `gateway`, `linktest`.

- One Link, `foreman`, mounted behind Foreman's API tokens. Resources are `tl_foreman_task`, `tl_foreman_mcp_server` and
  so on.
- Any schema change, including its documentation, changes the contract digest that users pin. Link versions are
  therefore released deliberately.
- Handlers call the same services as the API. Secrets are write-only attributes (Terraform 1.11 or later).
- Foreman uses the SDK's release `sdk/v0.2.0` from the Go module proxy; nothing extra is needed to build.
- Discovery and the schema are open, as Terraform fetches them before it has a token. Every operation needs an API
  token and checks its own permission. A request without a token gets the protocol's `unauthenticated` answer, not
  the browser sign-in's CSRF refusal.
- Drift detection keeps what Foreman stored at the last apply in the instance's private state. A refresh shows the
  configuration's own JSON while the stored value is unchanged, and the server's when it changed elsewhere.
- Settings sections always exist. Destroying one deletes its stored row, which brings back the defaults, so a read
  after a destroy is `not_found`, as the protocol expects.
- Tested with `linktest.Conformance` over HTTP through the real mount (70 checks), with the `linktest` harness, and
  with a real `terraform apply` against a running Foreman (Terraform 1.17). That run covered every resource, a clean
  second plan, drift, a resource deleted elsewhere, `terraform import` and `destroy`. See [terraform.md](terraform.md).
- The conformance suite covers every resource, the credential's write-only secret included: it checks the secret is
  never planned, stored or returned.
