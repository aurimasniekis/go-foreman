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
| `-cgroup-parent` | `FOREMAN_AGENT_CGROUP_PARENT` | The cgroup every run container is created under, to [cap all runs together](#capping-all-runs-together); default: Docker's |
| `-claude-code-dir` | `FOREMAN_AGENT_CLAUDE_CODE_DIR` | Where the agent keeps the [Claude Code](#claude-code) it downloads; default: the user's cache directory |
| `-claude-code-mount` | `FOREMAN_AGENT_CLAUDE_CODE_MOUNT` | How Docker reaches that directory when the agent runs in a container: the volume that holds it, or its path on the Docker host |
| `-log.level`, `-log.format` | `FOREMAN_LOG_LEVEL`, `FOREMAN_LOG_FORMAT` | |

In a container, use the `foreman-agent` image with the Docker socket mounted, as `deploy/compose.yaml` does. **Rotate
token** on the agent's menu makes a new token and ends the old one at once, also for a sync that is waiting for work.

To keep an agent's runs when you rotate its token, stop the agent, rotate, and start it with the new token within about
a minute. A running agent whose token is refused stops, and may remove a run's container first.

> **One name per Docker engine.** When it starts, an agent removes containers with its own name's mark that its server
> does not know. Two agents with the same `-name` on one engine, for example two installations, remove each other's
> containers. Give every agent on a shared engine its own name.

## Capping all runs together

Each run has its own CPU, memory and process limits. To also cap every run of an agent together, on a host the agent
shares with other applications, create a systemd slice and name it as the agents' cgroup parent. Docker's own
`cgroup-parent` setting would capture every container on the engine; this one applies to the agent's run containers
only.

```ini
# /etc/systemd/system/foremanruns.slice
[Slice]
CPUQuota=400%
MemoryMax=16G
```

Write the unit file, then run `systemctl daemon-reload` so systemd knows the slice.

```sh
FOREMAN_AGENT_CGROUP_PARENT=foremanruns.slice foreman-agent run
```

This needs Docker's systemd cgroup driver (`docker info` prints it as `Cgroup Driver`), where the value is a slice name
ending in `.slice`. With that driver, Docker only rejects a malformed value, one not ending in `.slice`. It does not check
that the slice exists, and systemd accepts a slice with no unit file and gives it no limits. A typo in the name or a
forgotten unit file therefore lets runs start **uncapped, with no error**. Check the slice once it is set up:

```sh
systemctl show foremanruns.slice -p FragmentPath -p MemoryMax -p CPUQuotaPerSecUSec
```

An empty `FragmentPath` means systemd found no unit file, and `infinity` for a limit means no cap. For rootless Docker,
add `--user`.

With the cgroupfs driver, give a cgroup path such as `/foremanruns`. Nothing sets limits on that path for you: the
operator has to set them on it.

Rootless Docker runs under the user's own systemd. Put the slice in `~/.config/systemd/user/foremanruns.slice`, run
`systemctl --user daemon-reload`, and use the same value. For the limits to apply:

- Docker needs cgroup v2 and the systemd cgroup driver (`docker info` shows `Cgroup Driver: systemd`). With the `none`
  driver the setting is ignored.
- The `cpu` controller usually has to be delegated to the user's systemd first. As root, put
  `Delegate=cpu cpuset io memory pids` under `[Service]` in `/etc/systemd/system/user@.service.d/delegate.conf`, run
  `systemctl daemon-reload`, then have the user log in again (see Docker's rootless tips).

See [Docker's rootless tips](https://docs.docker.com/engine/security/rootless/tips/) for setting up delegation.

## Claude Code

No image Foreman publishes contains Claude Code: the agents download it from Anthropic's release host
(`downloads.claude.ai`), check each download against its release manifest's SHA-256, and lend it to every run,
mounted read-only at `/opt/foreman/claude-code`. **Container Policies → Claude Code** chooses what they lend:

| Setting | |
|---|---|
| **Stable** (the default) | Each release of Claude Code's stable channel. The agent looks for a new one every 15 minutes and downloads it before a run asks for it |
| **Latest** | The same with every new release |
| **One version** | That version, such as `2.1.351`, for every run |
| **The image's** | The `claude` in the run image; the agents download nothing |

A run never waits for a new release: while it downloads, runs take the one before it. A release that twice fails to
start Claude Code is passed over for the one before it until the agent restarts; pin **one version** to stop following
the channel. The agent keeps the newest three releases (about 340 MB each) and those in use. Each attempt's page shows
which Claude Code it ran, and why when it is not the newest.

The agent needs HTTPS to `downloads.claude.ai`. Run containers see only the agent's run copies, never the download
cache. When the agent runs in a container, give the directory a volume and name it in `-claude-code-mount`, as
`deploy/compose.yaml` does with `foreman-claude-code`: Docker resolves the mount on its host, not in the agent's
container, and an agent in a container without it refuses to lend Claude Code. The Claude Code it lends is the
glibc build for the Docker host's architecture, so run images must be glibc-based, as `foreman-claude` is.

## Placement

A run goes to an agent that is enabled, online, not draining, has a free slot, and matches the task's
`placement.agents` (by ID) and `placement.labels`. A run waits in the queue until one does, and its page says why. A one-off run asks for the placement it was started with; to change that, start a new one-off run with another placement.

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

- no host mounts but the agent's Claude Code, read-only; no capabilities, no privileges, `no-new-privileges`, a
  non-root user (10001);
- CPU, memory, process, `/tmp` and disk limits from the task, within the container policy's maximum;
- by default **no network at all**: the runner talks to the agent over `docker exec`, and the agent carries its model
  requests to the provider broker and its MCP calls to the MCP gateway, both on the server;
- with the `allowlist` policy, still no network: HTTP(S) to the listed hosts goes through a tunnel to the agent, which
  allows only those hosts; with `full`, a Docker network with outbound access, and only if an administrator allows it
  under **Container Policies**.

**Container Policies** (`settings:manage`) sets the images tasks may name, which network policies they may ask for,
whether private networks may be reached, the default limits and the largest limits a task may set, and which
[Claude Code](#claude-code) the agents lend.

Details of the boundaries are in the [security model](../../SECURITY.md) and the
[architecture](../architecture.md#trust-boundaries).
