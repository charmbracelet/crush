---
title: MCPs
summary: Crush supports Model Context Protocol servers over stdio, HTTP, and Server-Sent Events transports.
description: Add local and remote MCP servers to Crush over stdio, HTTP, or SSE, including OAuth, client registration, and sessionless server setup.
tags: mcps, integrations, oauth, transports, configuration
---

Servers are configured in your `crushrc`:

<code-group>

```bash title="crushrc"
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

## MCP OAuth

HTTP MCP servers that require OAuth can use Crush's built-in
authorization-code flow instead of a static `Authorization` header. Set
`--oauth true` (`"oauth": true` in `crush.json`) to enable it:

<code-group>

```bash title="crushrc"
mcp add linear --type http --url "https://mcp.linear.app/mcp" --oauth true
```

```json title="crush.json"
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

</code-group>

### Pre-registered clients

Some servers (GitHub, Slack) don't support dynamic client registration.
For those, register an OAuth app with the provider and supply the
credentials directly. All values support shell expansion:

<code-group>

```bash title="crushrc"
mcp add github --type http --url "https://api.github.com/mcp/" \
  --oauth true \
  --oauth-client-id Iv1.abc123def456 \
  --oauth-client-secret "$GITHUB_MCP_SECRET" \
  --oauth-callback-port 40704
```

```json title="crush.json"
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

</code-group>

When `oauth_client_id` is set, Crush skips dynamic client registration
and authenticates as the specified client. When omitted, Crush attempts
dynamic registration automatically (works with Linear, Notion, and other
servers that support RFC 7591).

### Client ID Metadata Documents

Some servers (Home Assistant and similar) don't support dynamic
registration either; they register clients by fetching a Client ID
Metadata Document (SEP-991) — a public JSON file that names the client
and lists its redirect URIs. Host the document on any HTTPS URL that
returns 200 directly (no redirects), and point `oauth_client_id_metadata`
at it. The `client_id` inside the document must equal its hosting URL
exactly:

<code-group>

```json title="crush.json"
{
  "mcp": {
    "home-assistant": {
      "type": "http",
      "url": "https://home.example.dev/api/mcp",
      "oauth": true,
      "oauth_client_id_metadata": "https://example.com/oauth-client.json"
    }
  }
}
```

The document should look like this; it lists Crush's loopback callback,
and the server may redirect to any localhost port because Crush always
sends PKCE S256:

```json
{
  "client_id": "https://example.com/oauth-client.json",
  "client_name": "Crush",
  "redirect_uris": ["http://localhost:40704/callback"],
  "grant_types": ["authorization_code", "refresh_token"],
  "response_types": ["code"],
  "token_endpoint_auth_method": "none"
}
```

</code-group>

When the server does not advertise the Client ID Metadata Document
method, the option is ignored and other registration methods apply.

### Sessionless servers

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

## Command Reference

Manage Model Context Protocol servers.

```text
Usage:
  mcp [command]

Available Commands:
  add       Add or update an MCP server
  remove    Remove an MCP server
  rm        Alias for remove
```

### `mcp add`

Add an MCP server, or update an existing server with the same name.

```text
Usage:
  mcp add <name> [flags]

Flags:
      --type string              stdio, sse, or http (default "stdio")
      --command string           executable for stdio servers
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --url string               URL for HTTP/SSE servers
      --header key value         HTTP header (repeatable)
      --timeout int              startup timeout in seconds (default 10)
      --disabled bool            disable without removing
      --disabled-tools string       deny a server tool (repeatable)
      --enabled-tools string        allow only these server tools (repeatable)
      --sessionless bool            mark a server that never issues a session ID
      --channel bool                enable the server as a channel
      --channel-reply JSON          route channel replies through a server tool
      --oauth bool                  enable OAuth 2.1 flow (HTTP only)
      --oauth-client-id string      pre-registered OAuth client ID
      --oauth-client-secret string  pre-registered OAuth client secret
      --oauth-callback-port int     fixed localhost port for the OAuth callback
```

<code-group>

```bash title="crushrc"
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"
```

```json title="crush.json"
{
  "mcp": {
    "github": {
      "type": "http",
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer $GH_PAT" }
    }
  }
}
```

</code-group>

`--channel` and `--channel-reply` are covered in
[Channels](/integrations/channels).

As with providers, a header whose value resolves to the empty string is
dropped from the outgoing request.

### `mcp remove`

Remove an MCP server.

```text
Usage:
  mcp remove <name>
  mcp rm <name>
```
