---
title: MCPs
summary: Connect local and remote tools to Crush over stdio, HTTP, and SSE.
description: Configure MCP transport, headers, tool filters, OAuth and pre-registered clients, dynamic registration, sessionless servers, and experimental channels for real-time events.
tags: MCPs, stdio, http, sse, OAuth, Sessionless servers, Elicitation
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
A server gets 10 seconds to start, and to list its tools, unless you set
`--timeout`.

A tool call, resource read or prompt gets 10 minutes to answer. If a server's
tools need longer, or you want to give up sooner, set `--tool-timeout` in
seconds. `0` removes the limit.

To limit which of a server's tools the agent sees, `--disabled-tools` hides the
ones you name, and `--enabled-tools` hides everything except the ones you name.
Both are repeatable. `--disabled true` keeps a server in your config without
starting it.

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

When `oauth_client_id` is set, Crush signs in as the specified client. When
omitted, Crush identifies itself with the document at
`https://crush.charm.land/oauth/client.json`. Servers that don't support that
get a dynamic registration instead (RFC 7591). The same goes if
`oauth_callback_port` is not one of the ports 40704 to 40713, which the
document lists.

Crush only uses a client with the authorization server it first signed in
to. If the MCP server moves to another one, Crush registers again, or, when
`oauth_client_id` is set, asks you for the client ID of the new server.
If it asks for more access right after such a move, remove its saved
`oauth_token` and sign in from scratch.
A login with an `oauth_client_id` that an older version of Crush saved is not
tied to a server until the next time you sign in.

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

#### Questions from servers

A server can ask you for input while it works on a tool call or resource read
(MCP calls this elicitation). Crush shows its form where the agent's own
questions appear, headed by the name of the server. Lines that start with `>`
and titles in quotes are the server's words, not Crush's. If several questions
are waiting, they're shown one after the other, those of the session you're in
first. One from another session has that session's name above it.

If you skip a field that has a default, the default is sent. The last tab shows
everything that will be sent.

Press `esc` to dismiss the form, or `ctrl+x` to decline it. Either way the agent
carries on with whatever the server answers. Don't enter passwords or API keys:
servers aren't allowed to ask for them this way.

The time you take doesn't count against `--tool-timeout`. Crush cancels a
question right away if:

- nobody can answer it, as in `crush run`. Servers that can be told so aren't
  offered the feature.
- it can't tell which session the question is for, which can happen when an older
  server works for several at once.
- the server asks while it prepares an MCP prompt you picked.

It also cancels a question once no client is connected anymore. Switching to
another session keeps it waiting.

Crush supports forms only. Servers that need to send you to a web page (URL mode)
are told that it isn't available.

#### Channels (experimental)

MCP servers can also act as channels, pushing events like webhooks, CI
failures, or chat messages straight into your session. For details, see
[the channels guide](/integrations/channels).

