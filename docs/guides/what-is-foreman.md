# What is Foreman?

Foreman runs autonomous AI agents in disposable Docker containers. You describe a task once (a prompt, the input it
takes, the tools it may use and the result it must produce) and Foreman runs it by hand, on a schedule, from a webhook
or from a Pulse event. Each run gets a fresh container and runs [Claude Code](https://code.claude.com) inside it,
**interactively and with nobody watching**, and ends with a checked result.

Nobody approves anything in the middle of a run. What a task may do is decided before it starts and enforced outside
the model: by the container, by Claude Code's permission settings, and by Foreman's own gateways.

![Home: two runs at work, one run that used up its token budget, the execution agents, the next scheduled start and the runs and cost of the last 14 days](../../site/public/screenshots/home.png "Home: what runs now, what needs you, what comes next")

## How a run works

```mermaid
flowchart TD
    T["Trigger: by hand, schedule, webhook or Pulse"] --> Q["Run queued; input checked against the schema"]
    Q --> A["An execution agent takes it"]
    A --> C["Fresh container: no network, no credentials"]
    C --> CC["Claude Code, interactive, allowed tools only"]
    CC -- "model requests" --> B["Provider broker adds the API key"]
    CC -- "MCP calls" --> G["MCP gateway checks the grants"]
    CC -- "submit_result" --> R["Result checked in the container and on the server"]
    R --> S["Kept: result, transcript, terminal recording, usage and cost"]
```

1. **A trigger starts a run.** Its input is checked against the task's JSON Schema before anything else happens.
2. **An execution agent takes it.** `foreman-agent` runs next to Docker on any number of hosts and dials out to the
   server; it needs no open port.
3. **The agent starts a container** from an approved image: no network by default, no host mounts but the Claude Code
   it lends the run read-only, no capabilities, a non-root user, CPU, memory, process and disk limits.
4. **Claude Code runs inside it**, the full interactive program, started by `foreman-runner`, the container's main process.
   Tools the task allows run; everything else is refused at once. A session that waits for a person is ended.
5. **Model requests go through Foreman's provider broker**, which adds the API key on the server, counts tokens and
   cost and stops the run at its budget. (A Claude subscription token is the exception: it is given to the run, which
   reaches only Anthropic's API through the agent.) MCP tool calls go through the **MCP gateway**, which allows only
   the tools the task was granted.
6. **The run submits its result** with Foreman's tools (`submit_result`, `submit_file`, `submit_report`). The runner
   checks it against the task's result type and schema at once, and the server checks it again. A run that ends without
   the required result fails.
7. **Everything is kept**: the result, the transcript, every tool call with its diff, the container's terminal as a
   recording, events, tokens and cost, and an audit entry for every change anyone made.

## The parts

| Concept | What it is | Read more |
|---|---|---|
| **Task** | A prompt with `{{ input.name }}` placeholders, an input schema, the image and its limits, the allowed tools and MCP grants, the result it must produce, budgets, concurrency and retries. Every change is a revision. | [Tasks](tasks.md) |
| **Run** | One execution of a task, named like `parse-feed/12`. It moves through `queued`, `running`, `finalizing` to `succeeded`, `failed`, `cancelled`, `timed_out`, `budget_exceeded` or `lost`. | [Runs](runs.md) |
| **Trigger** | What starts runs without a person: a schedule (cron with a time zone), a webhook with a secret, or a Pulse event. | [Triggers](triggers.md) |
| **Execution agent** | `foreman-agent` on a Docker host. It takes runs from the server, starts their containers and relays everything back. | [Execution agents](execution-agents.md) |
| **Credential and pool** | An Anthropic API key or a Claude subscription token, stored encrypted. A pool spreads runs over several credentials. A run gets one credential, never the pool, and an API key never enters the container. | [Credentials and pools](credentials.md) |
| **MCP server** | An outside MCP server whose tools tasks may be granted, one by one. Foreman calls it for the run with headers stored on the server. | [MCP servers for tasks](mcp-servers.md) |
| **Memory and storage** | What a task keeps between runs: Claude Code's auto memory (`/memory`) and a `/storage` directory, stored on the server as versions. | [Memory and storage](memory.md) |
| **Usage** | Tokens and estimated cost by task, credential, model, agent and trigger, at the model prices of the time. | [Usage and cost](usage.md) |

People sign in with a password and an authenticator app or with OpenID Connect, and have one of four roles: viewer,
operator, editor or admin. API tokens act for their owner with all or some of the owner's permissions. Everything the
web app does is in the [HTTP API](../../api/openapi.yaml), the [admin MCP server](admin-mcp.md) and
[Terraform](../terraform.md), with the same permissions and the same audit log
([sign-in, roles and tokens](security.md)).

## What Foreman is not

- **Not headless.** Foreman does not use `claude -p`. Claude Code runs as the interactive program, inside a terminal
  that Foreman records, so what you replay is what the program showed ([decision D1](../architecture.md#d1-claude-code-runs-interactively-under-herdr-core-inside-the-container)).
- **Not an approval queue.** There is no state, screen or API for approving a tool call. A task allows a tool or it
  does not ([decision D5](../architecture.md#d5-permissions-are-allow-or-deny-decided-outside-the-model)).
- **Not exactly-once.** A run whose host disappears is retried only when its failure class allows it, because the work
  may already have had outside effects ([decision D7](../architecture.md#d7-agents-poll-desired-state-leases-and-attempt-ids-prevent-duplicates)).
- **Not multi-tenant.** One installation is one team: there are roles, but no tenants.

## Where to go next

- [Try it locally](try-locally.md) with `make demo`: real containers and the real Claude Code, with a scripted model
  that costs nothing.
- [The web app](web-app.md), page by page.
- [Install](install.md) it for real.
- [Known limits](../../README.md#known-limits): what has not been run or verified yet.
