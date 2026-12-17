---
title: MCPs
summary: Connect local and remote tools to Crush over stdio, HTTP, and SSE.
description: Configure MCP transport, headers, tool filters, OAuth and pre-registered clients, dynamic registration, sessionless servers, and experimental channels for real-time events.
tags: MCPs, stdio, http, sse, OAuth, Sessionless servers
---

Crush also supports Model Context Protocol (MCP) servers through three transport
types: `stdio` for command-line servers, `http` for HTTP endpoints, and `sse`
for Server-Sent Events.

<code-group>

```bash title="crushrc"
# crushrc

# Add a local MCP server that runs a Node.js script.
mcp add filesystem --command node --args /path/to/mcp-server.js \
  --timeout 10 --disabled-tools some-tool-name --env NODE_ENV production

# Add a GitHub MCP server that uses an API token.
mcp add github --type http --url https://api.github.com/mcp/ \
  --timeout 10 --header Authorization "Bearer $GH_PAT" \
  --disabled-tools create_issue --disabled-tools create_pull_request

# Add a streaming MCP server that uses SSE.
mcp add streaming-service --type sse --url "https://example.com/mcp/sse" \
  --timeout 10 --header API-Key "$API_KEY"
```

```json title="crush.json"
{
  "mcp": {
    "filesystem": {
      "type": "stdio",
      "command": "node",
      "args": ["/path/to/mcp-server.js"],
      "timeout": 10,
      "disabled_tools": ["some-tool-name"],
      "env": { "NODE_ENV": "production" }
    },
    "github": {
      "type": "http",
      "url": "https://api.github.com/mcp/",
      "timeout": 10,
      "headers": { "Authorization": "Bearer $GH_PAT" },
      "disabled_tools": ["create_issue", "create_pull_request"]
    },
    "streaming-service": {
      "type": "sse",
      "url": "https://example.com/mcp/sse",
      "timeout": 10,
      "headers": { "API-Key": "$API_KEY" }
    }
  }
}
```

</code-group>

The type defaults to `stdio`, which runs `--command` with its `--args` and
`--env`. `http` and `sse` servers connect to `--url` and send any `--header`s.
A server gets 10 seconds to start unless you set `--timeout`.

To limit which of a server's tools the agent sees, `--disabled-tools` hides the
ones you name, and `--enabled-tools` hides everything except the ones you name.
Both are repeatable. `--disabled true` keeps a server in your config without
starting it.

#### Lazy MCP tools

MCP servers connect at startup, but their tool schemas stay out of the
model's context until the agent asks for them. Every server counts here,
including the built-in Docker catalog.

Without laziness a few servers cost tens of thousands of input tokens on
every step of every turn, whether or not the conversation uses them. With
it the model sees a one-line index instead:

```text
<available_mcp>
MCP servers are connected, but their tool schemas are hidden to save context.
Call mcp_search with what you need, e.g. "create a pull request".
Loaded tools are callable on your next step, so continue the task rather than asking the user to proceed.
- github: 28 tools hidden, use mcp_search to load them
</available_mcp>
```

`mcp_search` returns the best matches and makes them callable on the next
step. Loaded tools stay available for the rest of the session, up to 32 at a
time, and a tool the model calls by an exact name still runs even if it was
never listed.

##### Controlling laziness

Laziness is on by default. Switch it from the command palette:

- **Disable Lazy MCP Tools** / **Enable Lazy MCP Tools** flips the global
  default for every server that has no override of its own.
- **Toggle MCPs** lists each server with its state, rendered as
  `connected · lazy` or `connected · pinned`; press `l` to pin or unpin the
  selected server.

The same settings in config:

```bash
option lazy-mcp false                       # show every tool again
mcp add github --type http --lazy false      # pin one server into context
```

Pinning suits tools needed in nearly every turn: it trades context for one
fewer round trip. Either change only decides what the model is shown, so a
server is never reconnected and its prompts, resources, and `/mcp` status are
unaffected. Both take effect on the next prompt.

#### MCP OAuth

HTTP and SSE MCP servers that require OAuth can use Crush's built-in
authorization-code flow instead of a static `Authorization` header. Set
`"oauth": true` to enable it:

```json
{
  "mcp": {
    "linear": {
      "type": "http",
      "url": "https://mcp.linear.app/mcp",
      "oauth": true
    }
  }
}
```

##### Pre-registered clients

Some servers (GitHub, Slack) don't support dynamic client registration.
For those, register an OAuth app with the provider and supply the
credentials directly. All values support shell expansion:

```json
{
  "mcp": {
    "github": {
      "type": "http",
      "url": "https://api.github.com/mcp/",
      "oauth": true,
      "oauth_client_id": "Iv1.abc123def456",
      "oauth_client_secret": "$GITHUB_MCP_SECRET",
      "oauth_callback_port": 40704
    }
  }
}
```

When `oauth_client_id` is set, Crush skips dynamic client registration
and authenticates as the specified client. When omitted, Crush attempts
dynamic registration automatically (works with Linear, Notion, and other
servers that support RFC 7591).

#### Sessionless servers

Some HTTP MCP servers are sessionless — they never issue a
`Mcp-Session-Id` and reject the `subscriptions/listen` stream Crush opens
for list-changed notifications, which would otherwise break the
connection. Crush auto-detects known sessionless servers (GitHub MCP,
`api.githubcopilot.com/mcp`), so those need no extra configuration.

For other sessionless servers, mark them explicitly with
`"sessionless": true` (or `--sessionless true` in `crushrc`); set it to
`false` to force the default behavior for an auto-detected URL. The
tradeoff is that a sessionless server won't push live
tool/prompt/resource list-changed notifications.

#### Channels (experimental)

MCP servers can also act as channels, pushing events like webhooks, CI
failures, or chat messages straight into your session. For details, see
[the channels guide](/integrations/channels).

