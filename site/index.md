---
layout: home

hero:
  name: Foreman
  text: AI agents that run unattended, in containers.
  tagline: Describe a task once, and Foreman runs Claude Code on it in a fresh Docker container, by hand, on a schedule, from a webhook or a Pulse event, and checks the result it must hand back. One Go server with a web app, execution agents on your Docker hosts, budgets, an audit log, and an MCP server of its own.
  image:
    src: /logo.svg
    alt: Foreman logo, a hard hat
  actions:
    - theme: brand
      text: Try it locally
      link: /guide/try-locally
    - theme: alt
      text: What is Foreman?
      link: /guide/what-is-foreman
    - theme: alt
      text: Known limits
      link: /reference/limits

features:
  - title: The real Claude Code, interactive
    details: Not a headless prompt. Claude Code runs as the interactive program inside a terminal that Foreman records, so you can watch it live and replay it afterwards, and a session that waits for a person is ended rather than left hanging.
    link: /guide/what-is-foreman
  - title: Tasks with typed results
    details: A prompt with placeholders, an input schema that becomes the Run form, and a result it must submit through Foreman's tools (text, Markdown, JSON with a schema, a report or files), checked when submitted and again on the server.
    link: /guide/tasks
  - title: Started by anything
    details: By hand, on a cron schedule in any time zone, from a webhook with a secret or a signature, or from a Pulse event, with an input mapping, a condition, and duplicates recognised.
    link: /guide/triggers
  - title: Isolated, and kept that way
    details: Every run gets a fresh container with no network, no host mounts and no capabilities. Model requests go through Foreman's broker, which adds the API key on the server; MCP calls go through a gateway that allows only the granted tools.
    link: /operators/security-model
  - title: No approval prompts
    details: What a task may do is decided before it starts, as allowed tools, granted MCP tools, a network policy and budgets. Everything else is refused at once, so nobody has to watch.
    link: /guide/tasks#tools-and-mcp
  - title: Budgets and cost
    details: Token, cost, turn, MCP call and time limits per task, enforced outside the model. Usage and estimated cost by task, credential, model, agent and trigger, at the prices of the time.
    link: /guide/usage
  - title: Agents on your hosts
    details: foreman-agent runs next to Docker on as many machines as you like, dials out to the server, and takes runs by labels. Credential pools spread runs over several keys.
    link: /operators/execution-agents
  - title: Run by people and programs
    details: Single sign-on, two-factor authentication, four roles, scoped API tokens, a tamper-evident audit log, an admin MCP server and a Terraform provider, all on the same permissions.
    link: /operators/security
---

<div class="foreman-home">

## A look at the web app

Real screenshots of the web app running `foreman demo`: real containers with the real Claude Code, driven by the
demo's scripted model, which is not an AI. Nothing in them is real data. Foreman has a dark theme, the default, and a
light one.

<div class="foreman-gallery">
<Shot name="home" alt="Home: two runs at work, a run that used up its token budget under Needs attention, the execution agents, the next scheduled start and the last 14 days" caption="Home: what runs, what needs you, what comes next" />
<Shot name="run" alt="A run of Parse feed that succeeded: duration, tokens, cost, turns, model and agent, the report it submitted and the start of its transcript" caption="A run with its result and transcript" />
<Shot name="run-terminal" alt="The Container tab of a run: the recording of Claude Code's terminal in the run's container, with replay controls" caption="Claude Code's terminal, recorded" />
<Shot name="task-tools" alt="The Tools & MCP tab of a task: allowed Claude Code tools, and three of five tools of an MCP server granted" caption="Allowed tools and MCP grants" />
<Shot name="task-triggers" alt="The Triggers tab of Parse feed: a webhook that accepted a delivery, and a schedule on weekday mornings with its next times" caption="Webhook and schedule triggers" />
<Shot name="usage" alt="Usage for the last 7 days: tokens and estimated cost, tokens per day by task, and a table by task" caption="Usage and cost" />
</div>

<div class="foreman-phones">
<Shot name="phone-home" alt="Home in a phone-sized window, with the tab bar at the bottom" caption="Home at phone width" />
<Shot name="phone-runs" alt="The Runs list in a phone-sized window" caption="Runs at phone width" />
<Shot name="phone-run" alt="A run of Parse feed in a phone-sized window, with its numbers in two columns and its report" caption="A run at phone width" />
</div>

The phone pictures are a 390 px wide browser window, not a phone. More pictures are in [the web app](/guide/web-app).

</div>
