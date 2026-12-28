---
title: Server API
summary: Connect programs to Crush through its local HTTP API.
description: Learn API transports, Unix socket curl examples, generated OpenAPI documentation, JSON conventions, status codes, and UUID client identity for workspaces and event streams.
tags: Server API, Connecting, Conventions, Client IDs
---

The Crush server has an HTTP API. In [client/server mode](/server), the TUI
talks to the server through it, and other programs can do the same: an editor
plugin that runs Crush in a side panel, a script that hands the agent a task, or
a status bar item that lights up while the agent is working.

This page explains how the API fits together. For the details of each endpoint,
the server has its own reference at `/v1/docs/` (see [Connecting](#connecting)).

## Connecting

The server speaks HTTP/1.1, and HTTP/2 without TLS. By default it listens on a
Unix socket, and [Addresses](/server/configuration#addresses) explains where. To reach it
with curl, use `--unix-socket`:

```bash
uid=$(id -u)
sock="/tmp/crush-$uid/crush-$uid.sock"
for dir in "$XDG_RUNTIME_DIR" "/run/user/$uid"; do
  case "$dir" in /*) ;; *) continue ;; esac
  mode=$(stat -c %a "$dir" 2>/dev/null || stat -f %Lp "$dir" 2>/dev/null)
  cand="${dir%/}/crush-$uid.sock"
  if [ -d "$dir" ] && [ -O "$dir" ] && [ "$mode" = 700 ] && [ ${#cand} -le 104 ]; then
    sock="$cand"
    break
  fi
done

curl --unix-socket "$sock" http://crush/v1/version
```

The host part of the URL doesn't matter when you go through a socket, so `crush`
is as good as anything. The examples throughout this API guide use `$sock`.

If you'd rather not depend on the default path, start a server at an address you
pick:

```bash
crush server --host unix:///tmp/crush-dev.sock
```

If a TCP server was started with a [token](/server/configuration#tokens), send
it with every request, including the event stream:

```bash
curl -H "Authorization: Bearer $CRUSH_SERVER_AUTH_TOKEN" http://127.0.0.1:8080/v1/version
```

For the exact body of every request and response, ask the server. `/v1/docs/`
returns an HTML reference, and `/v1/docs/openapi.json` returns an OpenAPI spec
you can feed to code generators. To read the HTML reference in a browser, save
it to a file and open that:

```bash
curl -s --unix-socket "$sock" http://crush/v1/docs/ > crush-api.html
```

If you want working code to read, `crush run` uses this API in client/server
mode. It lives in `internal/cmd/run.go`. The TUI's side is in
`internal/workspace/client_workspace.go`.

## Conventions

- Every route starts with `/v1`.
- Request and response bodies are JSON. The server doesn't look at
  `Content-Type`, so curl's `-d` works without extra headers.
- When a call has nothing to return, it answers `200` with an empty body.
  Sending a prompt answers `202`.
- Errors have a JSON body with a single field:

  ```json
  { "message": "workspace not found" }
  ```

  The one exception is a path or method the server doesn't know. Then you get a
  plain-text `404` or `405`.

These are the status codes you'll see:

| Status | Meaning                                                                                                                                                                                                   |
| ------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `400`  | Something is wrong with the request: bad JSON, a missing or malformed `client_id`, a prompt with no text, a skill that doesn't exist, or an agent that isn't set up yet.                                  |
| `401`  | The server was started with a token, and yours is missing or wrong.                                                                                                                                       |
| `404`  | No such workspace, session, terminal, LSP server, or host call; the message says which. If your workspace is gone, it closed or the server was replaced: open it again, don't retry.                      |
| `409`  | The request clashes with the current state: the agent is busy or holds a terminal's keyboard, an MCP server isn't connected, the workspace is closing, your stream isn't open, or your client is retired. |
| `413`  | The body is too big. Bodies are capped at 64 MiB, prompts (`POST /v1/workspaces/{id}/agent`) at 1 GiB, and the theme endpoint at 64 KiB.                                                                  |
| `503`  | The server is shutting down. Start a new one and try again.                                                                                                                                               |
| `500`  | Anything else. Some bad requests end up here too, like starting an MCP server that isn't configured.                                                                                                      |

## Versioning

`GET /v1/version` reports a `protocol_version` number alongside the Crush
version:

```json
{
  "version": "v0.101.0",
  "protocol_version": 1
}
```

The protocol version only goes up when a change would break existing
clients; new endpoints and events don't bump it. Servers from before
protocol versioning leave it out, so treat a missing `protocol_version` as
`0`. Workspaces the server returns carry it too, and Crush's own client
warns when the server speaks a newer protocol than it does, meaning you
should upgrade the client.

There's also a `host_id`, a hash that is the same for every Crush process one user
runs on one machine. Crush's own client compares it with its own to tell whether
it shares a machine with the server. It's missing if the server can't work it out.

## Client IDs

Pick a random UUID when your program starts, and use it for as long as the
program runs. The server uses it to keep track of who has which workspace open,
and which session each client is looking at. It goes in three places:

- the body of `POST /v1/workspaces`, as `client_id`
- the query string of the event stream, `current-session`, and
  `DELETE /v1/workspaces/{id}`, also as `client_id`
- the path of `DELETE /v1/clients/{client_id}`, when you leave

Prompts and `shell` calls take an optional `client_id` in their body, which says
whose environment their commands run with (see
[Opening one](/server/api/workspaces#opening-one)).

Don't share an ID between processes, and don't reuse one after you've retired
it. The server won't open workspaces for a retired ID.

