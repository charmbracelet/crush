---
title: Events
summary: Consume workspace activity as structured Server-Sent Events.
description: Understand SSE envelopes, event IDs, event types, whole-message updates, resuming a dropped stream with Last-Event-ID, resync events, active session selection, and permission or question routing across clients.
tags: Events, Event types, Shell commands, Messages from plugins, When you connect, Heartbeats, Resuming a stream, Prompts and sessions
---

The event stream uses Server-Sent Events. Each event is an `id:` line and a
single `data:` line, followed by a blank line. The server sends no `event:`
lines. When a workspace is quiet, all it sends is a [heartbeat](#heartbeats).

This is what the server sent when a session was created:

```json
id: 3f9a1c07b2e4-42
data: {"type":"session","payload":{"type":"created","payload":{"id":"bdc714a6-84b5-4c51-af63-4bf598e526ac","parent_session_id":"","title":"Fix the flaky test","message_count":0,"prompt_tokens":0,"completion_tokens":0,"summary_message_id":"","cost":0,"created_at":1794904807,"updated_at":1794904807,"is_busy":false,"attached_clients":0}}}
```

There are two layers. The outer `type` says what the event is about, and the
inner `type` says what happened to it: `created`, `updated`, or `deleted`. The
inner `payload` is the thing itself, in the same shape the matching endpoint
returns. A `session` event, for example, carries the same object as
`GET /v1/workspaces/{id}/sessions/{sid}`. The one difference is that in a
`session` event, `is_busy` is always `false` and `attached_clients` is always
`0`. Fetch the session to get the real values.

### Event types

| Type                           | What it's about                                                                                                                                                                                                                                             |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session`                      | A session was created, changed, or deleted.                                                                                                                                                                                                                 |
| `message`                      | A message was created, changed, or deleted.                                                                                                                                                                                                                 |
| `shell_progress`               | A shell command a user ran printed something. See [Shell commands](#shell-commands).                                                                                                                                                                        |
| `run_complete`                 | The agent finished a turn. See [Sending a prompt](/server/api/prompts).                                                                                                                                                                                     |
| `prompt_queue_changed`         | The prompts waiting in a session changed. See [Waiting prompts](/server/api/prompts#waiting-prompts).                                                                                                                                                       |
| `agent_event`                  | Notices from the agent, like errors, retries, finished turns, and login requests.                                                                                                                                                                           |
| `plugin_notice`                | A plugin has something to say. See [Messages from plugins](#messages-from-plugins).                                                                                                                                                                         |
| `permission_request`           | A tool call needs permission. See [Permissions](/server/api/prompts#permissions).                                                                                                                                                                           |
| `permission_notification`      | A permission request was granted, denied, or cancelled. `reason` explains a denial, and `classifying` brackets the auto-mode classifier instead of a decision: `true` while it decides, `false` when it stops, with nothing else about the request changed. |
| `permission_mode_changed`      | Someone switched the workspace's permission mode.                                                                                                                                                                                                           |
| `question_batch_request`       | The agent has questions for the user. See [Questions](/server/api/prompts#questions).                                                                                                                                                                       |
| `question_batch_notification`  | A batch of questions was answered or cancelled.                                                                                                                                                                                                             |
| `pinentry_prompt_request`      | A command the agent ran needs a GPG passphrase, or a security key's PIN or touch.                                                                                                                                                                           |
| `pinentry_prompt_notification` | That prompt was answered or cancelled, or the touch is over.                                                                                                                                                                                                |
| `ssh_prompt_request`           | A command the agent ran needs an SSH password or passphrase, or a yes or no.                                                                                                                                                                                |
| `ssh_prompt_notification`      | That prompt was answered or cancelled.                                                                                                                                                                                                                      |
| `terminal`                     | A terminal on the server opened, changed, or is gone. See [Terminals](/server/api/prompts#terminals).                                                                                                                                                       |
| `file`                         | A file the agent changed has a new version in the session's file history.                                                                                                                                                                                   |
| `lsp_event`                    | An LSP server changed state, or its diagnostics changed.                                                                                                                                                                                                    |
| `mcp_event`                    | An MCP server changed state, or its tools, prompts, or resources changed.                                                                                                                                                                                   |
| `skills_event`                 | The set of available skills changed.                                                                                                                                                                                                                        |
| `config_changed`               | The workspace config changed. Fetch the workspace again to see the new config.                                                                                                                                                                              |
| `client_session`               | A client switched to another session.                                                                                                                                                                                                                       |
| `host_theme`                   | A host application set or cleared the theme. See [Theme](/server/api/host-applications#theme).                                                                                                                                                              |
| `update_available`             | A newer version of Crush is out.                                                                                                                                                                                                                            |
| `resync`                       | A resumed stream couldn't replay what you missed. See [Resuming a stream](#resuming-a-stream).                                                                                                                                                              |

A `message` event always carries the whole message, not just what changed. While
the agent is writing, you'll get one `created` event and then a stream of
`updated` events for the same message ID, so replace your copy each time. A
message has a `role` (`user`, `assistant`, `tool`, or `system`) and a list of
`parts`. Each part has a `type`, such as `text`, `reasoning`, `tool_call`,
`tool_result`, or `finish`, and its content under `data`.

### Shell commands

`POST {id}/agent/sessions/{sid}/shell` runs a shell command like `!` in the TUI,
and answers once the command is done. Until then, clients looking at the session
get a `shell_progress` event whenever it has printed something. Its payload
looks like this:

```json
{
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "run_id": "5d0c6a7e-0f2b-4a39-9d53-8a1c2e4f7b60",
  "command": "go test ./...",
  "output": "ok  \texample.com/app/api\t0.412s\nok  \texample.com/app/store\t1.037s"
}
```

`output` is everything the command printed so far, not just what's new, so
replace what you show each time. If it's long, you only get the last 64 KB. It
can contain color codes. `run_id` is the one you put in the request, so you can
tell your command from someone else's. Without one, it's left out.

There are at most five of these events a second, and a command that's done right
away sends none. When the command is done, a `message` event with its result
follows, and no more progress. As in that message, secrets in `command` and
`output` are hidden.

### Messages from plugins

[Lua plugins](/plugins/lua) run on the server. When one wants to tell the user
something, or didn't load, you get a `plugin_notice` event. Its payload looks like
this:

```json
{
  "plugin": "deploy",
  "text": "The site is live.",
  "level": "success",
  "duration_ms": 5000,
  "desktop": true
}
```

`level` is `info`, `success`, `warn`, or `error`. `duration_ms` is how long to show
the message. If it's missing, that's up to you. `desktop` asks for a desktop
notification too. `plugin` is missing when the message is about more than one.

### When you connect

Right after you connect, the server sends the current theme, if a host has set
one, a `client_session` event for each client that's looking at a session, and
the prompts that are still waiting: permission requests, questions, password or
passphrase prompts, and security keys to touch. You only get the prompts
[meant for you](#prompts-and-sessions). These events tell you how things stand
now. They didn't happen just now, so they have no `id:` line.

On a fresh connection, you also hear which plugins didn't load, and what plugins
said in the last few minutes if no client was there to hear it. Nothing else is
sent from before you connected. To get what you missed after a dropped
connection, resume the stream.

### Heartbeats

Every 15 seconds the server sends `: ping` on a line of its own, followed by a
blank line. SSE clients skip lines that start with a colon, so there's nothing
to handle. It only tells you that the connection still works. After a laptop
sleeps or a phone changes networks, a dead connection can look like a quiet one
for minutes. If nothing at all arrives for 45 seconds, drop the stream and
reconnect.

### Resuming a stream

An event ID has two parts, like `3f9a1c07b2e4-42`. The part before the dash is
the workspace's epoch. It changes when the server restarts or the workspace is
opened again. The number after it goes up by one with each workspace event. You
won't see every number, because some events, like permission requests for
another session, aren't sent to you. Treat the whole ID as an opaque string and
keep the last one you got.

When your stream drops, reconnect with that ID in the `Last-Event-ID` header:

```bash
curl -N --unix-socket "$sock" \
  -H "Last-Event-ID: $last_id" \
  "http://crush/v1/workspaces/$ws/events?client_id=$client_id"
```

If you can't set headers, put it in the `last_event_id` query parameter instead.
Browser `EventSource` sends the header for you when it reconnects.

The server sends the events you missed, then the snapshots from
[When you connect](#when-you-connect), and then live events as usual. Nothing is
missing and nothing is sent twice, so you can keep the state you have.

The server only keeps recent events: the last 1000, from the last 5 minutes, up
to 16 MB in total. When it can't replay what you missed, the first event is a
`resync` instead:

```json
id: 3f9a1c07b2e4-1207
data: {"type":"resync","payload":{"reason":"expired","last_event_id":"3f9a1c07b2e4-1207"}}
```

This means you've lost events and need to fetch whatever you show again, like
the session list or the messages in the open session. Live events follow, and
the `resync` has the ID of the latest event, so you can resume from it if the
stream drops again right away. `last_event_id` is empty if the workspace hasn't
had any events yet. The `reason` says why:

| Reason           | What happened                                                              |
| ---------------- | -------------------------------------------------------------------------- |
| `expired`        | The events after your ID are too old, or there were too many of them.      |
| `epoch_mismatch` | Your ID is from before the server restarted or the workspace was reopened. |
| `unknown_id`     | Your ID is newer than any event the workspace has had.                     |
| `invalid_id`     | Your ID isn't an event ID.                                                 |
| `gap`            | The server lost events after your ID.                                      |

The server also ends your stream if you read so slowly that it can't keep up
with you. Resume as you would after any other drop.

### Prompts and sessions

Permission requests and questions, and the events that say how they ended, only
go to clients looking at the session that raised them. Prompts from a subagent
count as coming from the session that started the subagent. Password and
passphrase prompts are different: they go to every client of the workspace
whose command raised them, whatever session it's looking at, and never to
clients of another workspace. The server checks answers against the workspace
too, so answering or cancelling another workspace's prompt returns
`{"resolved": false}` and does nothing. A prompt that's still waiting is sent
again to each client of its workspace that connects, so a TUI that reconnects
shows it again.

A password or passphrase prompt needs a client that can answer it, which means
an event stream opened with `terminal_host=1`, as the TUI does. If no such
client is connected when the prompt comes up, Crush doesn't wait for one: the
prompt fails right away, so SSH gives up on that way of authenticating and GPG
fails or runs without Crush's prompt. A GPG command that waits for a security key
to be touched waits anyway, so the next such client to connect is still told.

`terminal_host=1` also says that you can run terminals for the agent. If you
can't, add `terminal_view=1`, and the server runs them for you. See
[Terminals](/server/api/prompts#terminals).

To tell the server which session you're looking at:

```bash
curl --unix-socket "$sock" \
  "http://crush/v1/workspaces/$ws/current-session?client_id=$client_id" \
  -d "{\"session_id\": \"$sid\"}"
```

An empty `session_id` means you aren't looking at any session, and you'll get no
permission requests or questions. A client that never names a session gets all of
them, which is usually what a script wants.

If you want the prompts of one session only, also put `session_id` in the query
string when you open the event stream. Otherwise you'll first get the waiting
prompts of every session, before you have a chance to name yours.

You need an open event stream before you can call this endpoint. Without one, it
returns `409`. When you pick a session that has a prompt waiting, the server
sends that prompt out again. Other clients get a copy too, and a waiting prompt
is also sent each time you connect, so use the prompt's `id` to skip ones you
already have. To find out which of the prompts you show were answered while you
were away, ask `GET /v1/workspaces/{id}/prompts/pending` for the `id`s of those
still waiting.
