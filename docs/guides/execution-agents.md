# Execution agents

An execution agent is `foreman-agent` running next to a Docker engine. It asks the server for runs, starts their
containers, relays their model and MCP traffic to the server, ships their events, terminal and files back, and removes
the containers when they end. It dials out to the server, so the host needs no inbound port. Any number of agents can
serve one server.

![Execution Agents: this-computer online with two run slots, and build-02, disabled and never seen, with its labels](../../site/public/screenshots/settings-agents.png "Execution agents")

## Add one

Under **Settings → Execution Agents** (`agents:manage`), press **New agent** and give it:

| Field | |
|---|---|
| Name | Lowercase letters, digits and dashes |
| Max runs | Runs it takes at once, 1 to 256 |
| Labels | `key=value` pairs that tasks can require in `placement.labels`, such as `gpu=true` or `region=eu-west` |

Foreman shows a token **once** and keeps only its hash. Start the agent with it:

```sh
FOREMAN_SERVER=https://foreman.example.com \
FOREMAN_AGENT_TOKEN_FILE=/etc/foreman/agent-token \
foreman-agent run
```

| Flag | Environment | |
|---|---|---|
| `-server` | `FOREMAN_SERVER` | The server's address |
| `-token-file` | `FOREMAN_AGENT_TOKEN_FILE`, or the token itself in `FOREMAN_AGENT_TOKEN` | |
| `-name` | `FOREMAN_AGENT_NAME` | Marks this agent's containers; default: the host name |
| `-tmp` | `FOREMAN_AGENT_TMP` | Where logs wait to be uploaded |
| `-log.level`, `-log.format` | `FOREMAN_LOG_LEVEL`, `FOREMAN_LOG_FORMAT` | |

In a container, use the `foreman-agent` image with the Docker socket mounted, as `deploy/compose.yaml` does. **Rotate
token** on the agent's menu makes a new token and ends the old one at once.

> **One name per Docker engine.** When it starts, an agent removes containers with its own name's mark that its server
> does not know. Two agents with the same `-name` on one engine, for example two installations, remove each other's
> containers. Give every agent on a shared engine its own name.

## Placement

A run goes to an agent that is enabled, online, not draining, has a free slot, and matches the task's
`placement.agents` (by ID) and `placement.labels`. A run waits in the queue until one does; its page says why.

| State | |
|---|---|
| **Online** | It reported recently |
| **Offline** | It stopped reporting. Its runs continue if it comes back before their lease ends; after that they are `lost` and tried again elsewhere when retries allow |
| **Disabled** | It takes no new runs |
| **Draining** | It finishes its runs and takes no new ones, for maintenance |

The page also shows each agent's host: operating system, CPUs, memory, Docker version and the agent's version.

## What the agent controls

The agent needs the Docker socket, so whoever controls the agent controls the host's Docker. Run containers never get
it. Each container has:

- no host mounts, no capabilities, no privileges, `no-new-privileges`, a non-root user (10001);
- CPU, memory, process, `/tmp` and disk limits from the task, within the container policy's maximum;
- by default **no network at all**: the runner talks to the agent over `docker exec`, and the agent carries its model
  requests to the provider broker and its MCP calls to the MCP gateway, both on the server;
- with the `allowlist` policy, still no network: HTTP(S) to the listed hosts goes through a tunnel to the agent, which
  allows only those hosts; with `full`, a Docker network with outbound access, and only if an administrator allows it
  under **Container Policies**.

**Container Policies** (`settings:manage`) sets the images tasks may name, which network policies they may ask for,
whether private networks may be reached, the default limits and the largest limits a task may set.

Details of the boundaries are in the [security model](../../SECURITY.md) and the
[architecture](../architecture.md#trust-boundaries).
