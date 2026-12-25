---
title: Workspaces
summary: Open a workspace, keep its event stream alive, and release it cleanly.
description: Use workspace API requests with client IDs, permission and environment settings, connection grace periods, reconnection, attach and detach behavior, and idempotent release calls.
tags: Workspaces, Opening one, Staying connected, Leaving
---

### Opening one

```bash
client_id=$(uuidgen)

curl --unix-socket "$sock" http://crush/v1/workspaces \
  -d "{\"path\": \"$PWD\", \"client_id\": \"$client_id\"}"
```

`path` and `client_id` are required, and `path` must be an existing directory
on the server's machine, or the request fails with a `400`. To let the user pick
a project, list the ones Crush was used in with
[`GET /v1/projects`](/server/api/endpoints#workspaces).

The response is the workspace. Here's one without its `config` and `skills`
fields, which are long. API keys, tokens, headers, and environment values in
`config` read `[redacted]`, so they never leave the server:

```json
{
  "id": "87a8a3cb-354f-4372-a2cf-e1a2674da4fe",
  "path": "/home/me/src/app",
  "permission_mode": "normal",
  "data_dir": "/home/me/src/app/.crush",
  "version": "v0.101.0"
}
```

Hold on to the `id`, since every other workspace call needs it. The examples
below assume it's in `$ws`.

If the directory is already open, you get that workspace back as it is, and the
fields below are ignored, except for `channels`. If it isn't, these fields set
up the new workspace:

| Field             | What it does                                                                                                                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `permission_mode` | `normal` asks before anything risky. `auto` has a safety classifier decide each request the cheaper rules leave open, asking only when unsure. `yolo` never asks, but blocks dangerous commands. `sysadmin` never asks and blocks nothing. Anything else returns `400`. |
| `data_dir`        | Where the project's data goes. Defaults to the `data-directory` config option, or `.crush` in the project.                                                                                                                                                         |
| `debug`           | Turns on the workspace's `debug` option.                                                                                                                                                                                                                           |
| `env`             | A list of `KEY=value` strings for the `shell` endpoint and the terminals the user opens. The project's `env` config block overrides them.                                                                                                                          |
| `version`         | Your Crush version. The server logs a warning if it doesn't match its own.                                                                                                                                                                                         |
| `channels`        | MCP servers to use as channels. If the directory is already open, this must match its list, or the request fails with a `500`.                                                                                                                                     |
| `idle_plugins`    | Set it if you only look something up or change the config. The project's [Lua plugins](/plugins/lua) don't start until someone opens it without this.                                                                                                              |

### Staying connected

Right after opening a workspace, connect to its event stream:

```bash
curl -N --unix-socket "$sock" \
  "http://crush/v1/workspaces/$ws/events?client_id=$client_id"
```

Besides carrying events, the stream tells the server you're still around:

- After opening a workspace, you have 30 seconds to connect to the stream. If
  you don't, the server assumes you're gone.
- As long as your stream is open, the workspace stays open.
- If your stream drops, you have 10 seconds to reconnect before the server stops
  counting you. `CRUSH_SERVER_DETACH_GRACE` changes this (see
  [Options](/server/configuration#options)). Reconnect with the last event ID
  you got to pick up the events you missed (see
  [Resuming a stream](/server/api/events#resuming-a-stream)).
- Once nobody is left, the workspace closes, and that cancels whatever the agent
  is doing in it.

If a call returns `404` with the message `workspace not found`, your workspace
is gone. Maybe the server restarted. Send the same `POST /v1/workspaces` again
and switch to the ID you get back. That's what the Crush TUI does.

### Leaving

When you're done, tell the server. This releases every workspace your client has
open, and closes the ones nobody else is using:

```bash
curl --unix-socket "$sock" -X DELETE "http://crush/v1/clients/$client_id"
```

To let go of a single workspace instead, close its event stream and call
`DELETE /v1/workspaces/{id}?client_id=...`. Either way, you only give up your
own claim, so a workspace that other clients are using stays open. Both calls
are safe to repeat.
