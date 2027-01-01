# MCP servers for tasks

Tasks can use tools of outside [MCP](https://modelcontextprotocol.io) servers: an issue tracker, a search index, a
company API. Foreman talks to those servers, not the run: their credentials stay on the server, and a run sees only
the tools its task was granted, one by one.

This page is about MCP servers that **tasks** use. Foreman's own MCP server, for managing Foreman, is the
[admin MCP server](admin-mcp.md).

## Add a server

Under **Settings → MCP Servers** (`mcp:manage`):

| Field | |
|---|---|
| Slug | The name tasks and runs use, such as `issues`. The model sees the server's tools as `mcp__issues__<tool>` |
| URL | The server's streamable HTTP endpoint |
| Headers | Sent with every request, such as `Authorization: Bearer …`. Stored encrypted with the master key; only their names are shown again |
| Private network | The server is on this machine or a private network. Off, the address must be `https` and private addresses are refused; on, plain `http` is allowed too |

When saved, Foreman connects, reads the server's tools and shows them with their descriptions and whether the server
marks them read-only. **Refresh** reads them again after the server changes.

![MCP Servers: the Issue tracker server, reachable, with its five tools and the name of its stored header](../../site/public/screenshots/settings-mcp.png "MCP servers")

## Grant tools to a task

On a task's **Tools & MCP** tab, pick a server and tick the tools the task may use. A one-off run has the same list.

Each server that lists tools has buttons for many tools at once, and shows how many of its tools are selected:

- **Select all** grants every tool the server lists.
- **Select read-only** also grants every tool the server marks as read-only. It takes nothing out. The mark is what the
  server says about itself; Foreman does not check it.
- **Clear** takes out all of this server's tools, those marked **Not listed** included.

The task stores the names of the tools. Tools a server adds later are not granted by themselves, also after **Select
all**. In the specification:

```json
"tools": {
  "mcp": [{ "server": "issues", "tools": ["list_issues", "get_issue", "add_label"] }]
}
```

![The Tools & MCP tab of Triage issues: three of the Issue tracker's five tools granted](../../site/public/screenshots/task-tools.png "Granting MCP tools")

## What happens in a run

1. The runner gives Claude Code an MCP server for each granted server, at Foreman's gateway, with a token for that run.
2. Claude Code's permission settings allow exactly the granted tools. Others are not offered.
3. Every call goes through the agent to Foreman's **MCP gateway**, which checks it against the grants again, counts it
   against the run's `limits.mcp_calls`, adds the stored headers and calls the server.
4. Every call is recorded with the run: tool, arguments, outcome and duration. The run's Activity tab counts them.

A call to a tool that was not granted is refused with `not_allowed` and recorded as denied. When a run reaches its MCP
call budget, the call is refused and the run ends as `budget_exceeded`.

The run's container never has the server's address or headers, and with the `gateway` network policy it has no network
at all: the gateway is its only way to the server.
