# The web app

The web app is built into the `foreman` binary and served at its address. It has the same permissions as the API:
someone who may not change tasks sees them read-only, and pages they may not open are not offered. It works at desktop,
laptop and phone widths and can be installed as an app (a PWA).

The pictures on this page are real screenshots of the web app running [`foreman demo`](try-locally.md), with runs in
real containers and the real Claude Code, driven by the demo's scripted model. They show the dark theme, the
default; the [light theme](#themes) is at the end. They are taken by `site/scripts/take-shots.mjs`.

## Home

What runs now, what needs you and what comes next: running and queued runs, runs that finished in the last 24 hours and
what they cost, runs that failed or went over budget, the state of the execution agents and credentials, the next
scheduled starts and the last 14 days of runs and cost.

![Home with two runs at work, a run that used up its token budget under Needs attention, one agent online and one disabled, and the next scheduled start of Parse feed](../../site/public/screenshots/home.png "Home")

## Runs

Every run of every task, newest first, with its state, how it was started, how long it took, its tokens and cost. Filter
by state (active, succeeded, failed, cancelled) and by task. Runs of no task are the **One-off runs**, marked
**One-off**; **One-off run** starts one ([runs](runs.md#one-off-runs)).

![The Runs list: runs of four tasks, one cancelled, one over its token budget, one started by a webhook, with durations, tokens and cost](../../site/public/screenshots/runs.png "Runs")

## A run

A run's page shows its state, duration, tokens, cost, turns, model and agent, and its result, rendered: a report or
Markdown as text, JSON as data, files to download. Below it are six tabs:

| Tab | Shows |
|---|---|
| **Execution** | The run's states and the transcript as it happens: what the model wrote, every tool call with its input and result, and Foreman's own events |
| **Activity** | When the run was queued, started and finished, who or what started it, the task revision, its MCP calls, and each attempt with its agent and outcome |
| **File Changes** | Every file the run wrote or edited, as a diff |
| **Container** | Claude Code's terminal: live while the run works, a recording afterwards that you can replay at up to 8× speed and download for asciinema. Needs `runs:sensitive` |
| **Raw Logs** | The log files the agent uploaded for each attempt, such as Claude Code's transcript, to open or download. Needs `runs:sensitive` |
| **Configuration** | What the run was resolved to: image, limits, network, tools, the rendered prompt |

**Run again** starts a new run with the same input; a one-off run starts again from its own definition. A finished
one-off run also has **Edit and run again** and **Save as a task**, which on a phone are in a menu. An active run has
**Cancel** instead.

![A run of Parse feed that succeeded: duration, tokens, cost, turns, model and agent, the report it submitted, and the Execution tab with the run's states and the first steps of the transcript](../../site/public/screenshots/run.png "A run, with its result and transcript")

![The Container tab: the recording of Claude Code's terminal in the run's container, with the replay controls](../../site/public/screenshots/run-terminal.png "The container's terminal, recorded")

![The File Changes tab: a file in /storage changed by one line, and the report written as a new file](../../site/public/screenshots/run-files.png "File changes as diffs")

## Tasks

The task list shows each task with its slug, labels, model, revision and when it last changed, and finds tasks by
name, slug or label. A task's page is its editor,
in tabs: **General**, **Input & Prompt**, **Agent & Docker**, **Tools & MCP**, **Results**, **Budgets & Limits**,
**Advanced** (memory and storage, retention, placement) and **Triggers**. Saving makes a new revision; **History**
compares revisions and restores an old one. **Memory** opens what the task keeps between runs. The fields are explained
in [Tasks](tasks.md).

![The task list: Parse feed, Dependency audit, Release notes, Triage issues and the disabled Nightly cleanup, with their labels](../../site/public/screenshots/tasks.png "Tasks")

![The Input & Prompt tab of Parse feed: the input JSON Schema in an editor, and the prompt with input placeholders](../../site/public/screenshots/task-prompt.png "A task's input schema and prompt")

![The Tools & MCP tab of Triage issues: Read and Write allowed among Claude Code's tools, and three of five tools of the Issue tracker MCP server granted](../../site/public/screenshots/task-tools.png "Allowed tools and MCP grants")

![The Triggers tab of Parse feed: a webhook that starts runs only when the payload's URL is https, with its last delivery accepted, and a schedule on weekday mornings with its next three times](../../site/public/screenshots/task-triggers.png "Triggers")

![Memory and storage of Parse feed: four versions of its memory, each saved by a run, the newest selected, with its files and MEMORY.md shown as text](../../site/public/screenshots/task-memory.png "What a task keeps between runs")

## Usage

Tokens and estimated cost over the last 24 hours, 7, 30 or 90 days, grouped by task, credential, model, agent or
trigger. Selecting a row filters by it. Costs are estimates at the model prices of the time, not a bill
([Usage and cost](usage.md)).

![Usage for the last 7 days: totals for tokens, input and output, cache and estimated cost, tokens per day by task, and a table by task](../../site/public/screenshots/usage.png "Usage")

## Settings

| Section | Pages |
|---|---|
| General | **General**: version, health, the default model, a limit on runs at once, instructions added to every run, and this browser's theme |
| Execution | **Execution Agents**, **Credentials** (and pools), **MCP Servers**, **Pulse**, **Docker Images**, **Container Policies**, **Run Defaults**, **Model Prices** |
| Access | **Users & Access**, **Authentication** (your password, two-factor authentication, single sign-on identities, sessions), **API Tokens** |
| System | **Audit Logs**, **Storage & Retention**, **System Health** |

![Execution Agents: this-computer online with two run slots, and build-02, added but disabled and never seen, with its labels](../../site/public/screenshots/settings-agents.png "Execution agents")

![Credentials: the demo's API key credential, healthy, showing only the end of its secret, and the Team pool](../../site/public/screenshots/settings-credentials.png "Credentials and pools")

![MCP Servers: the Issue tracker, reachable, with five tools and a stored Authorization header](../../site/public/screenshots/settings-mcp.png "MCP servers")

![Docker Images: foreman-claude:dev as the default image and a team image built from it](../../site/public/screenshots/settings-images.png "Approved images")

![Audit Logs: sign-in, MCP server, task, trigger and run changes, newest first, each with its actor, target, address and outcome](../../site/public/screenshots/audit-log.png "The audit log")

## Search

**Search** in the sidebar (⌘K or Ctrl+K) is a command palette: it opens any page or settings section and runs actions
such as **New task** or switching the theme. `?` lists the keyboard shortcuts.

## Themes

Foreman has a dark theme, the default, and a light one. Choose under **Settings → General → Appearance**: dark, light,
or the system's. The choice is kept in the browser.

![Home in the light theme](../../site/public/screenshots/home-light.png "Home, light theme")

![A run of Parse feed in the light theme](../../site/public/screenshots/run-light.png "A run, light theme")

## On a phone

At phone width the sidebar becomes a tab bar and long pages scroll under a compact title. These are 390 px wide browser
windows, not a phone.

<div class="foreman-phones">
  <img src="../../site/public/screenshots/phone-home.png" alt="Home in a phone-sized window, with the tab bar at the bottom" title="Home" width="260">
  <img src="../../site/public/screenshots/phone-runs.png" alt="The Runs list in a phone-sized window" title="Runs" width="260">
  <img src="../../site/public/screenshots/phone-run.png" alt="A run of Parse feed in a phone-sized window, with its numbers in two columns and its report" title="A run" width="260">
</div>
