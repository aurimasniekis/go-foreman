# The admin MCP server

Foreman is itself an MCP server, at `<external_url>/mcp`, so an AI assistant can manage it: list and change tasks, start
runs and follow them, look at agents, credentials and usage. Every tool is one operation of the
[HTTP API](../../api/openapi.yaml), named after it in snake case: `list-tasks` is `list_tasks`, `start-run` is
`start_run`. The [list of tools](https://aurimasniekis.github.io/go-foreman/reference/mcp-tools), with the permission each needs,
is generated from the same OpenAPI document.

This is for managing Foreman. The MCP servers that **runs** use are a different thing ([MCP servers for tasks](mcp-servers.md)).

## Connect

Make an API token under **Settings → API Tokens**, scoped to what the assistant should be able to do, and connect
over streamable HTTP with the token as a bearer token. For Claude Code:

```sh
claude mcp add --transport http foreman https://foreman.example.com/mcp \
  --header "Authorization: Bearer foreman_at_…"
```

Only API tokens are accepted: a browser session cannot call the tools.

## What a token sees

- **Its own tools.** `tools/list` shows only the operations the token's permissions allow. A token with `tasks:read`
  and `runs:read` sees tools that read tasks and runs, and no tool that changes anything.
- **The API's rules.** A tool call runs through the API's own handler with the token: the same validation, the same
  permission checks and the same answers. Nothing is reachable through MCP that is not reachable through the API.
- **Hints.** Each tool says whether it only reads, changes something, or removes something (MCP's read-only and
  destructive hints), so a client can ask before calling the destructive ones.
- **Audit.** Every change is in the audit log as made by the token's owner, marked as coming through MCP.

`start_one_off_run` needs `tasks:write` and `tasks:run`. The tool is listed to a token that has `tasks:write` alone, but a call without `tasks:run` is refused. Runs of a task are started with `start_run` and need `tasks:run`.

## Examples

What an assistant can do with a token of an operator:

- "Which runs failed today, and why?" (`list_runs`, `get_task_run`)
- "Run the dependency audit for github.com/acme/api." (`start_run`)
- "Show me what parse-feed/12 wrote." (`get_task_run`, `list_run_events`)

With an editor's token it can also change tasks and their triggers; with an administrator's, everything.
