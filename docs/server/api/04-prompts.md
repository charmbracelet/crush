---
title: Sending a prompt
summary: Create sessions, submit runs, and answer interactive agent requests over HTTP.
description: Send prompts with run IDs and attachments, follow asynchronous events, cancel work, inspect agent state, and resolve permission, question, GPG, and SSH prompts, and show and open terminals.
tags: Sending a prompt, Waiting prompts, Answering prompts, Permissions, Questions, Passwords and passphrases, Terminals, Opening a terminal, Showing the screen, Typing, When a terminal ends
---

If you don't have a session to add to, create one:

```bash
curl --unix-socket "$sock" "http://crush/v1/workspaces/$ws/sessions" \
  -d '{"title": "Fix the flaky test"}'
```

Crush keeps a title you set. Leave `title` out, and Crush names the session
after your first prompt.

The response is the new session. Put its `id` in `$sid` and send the prompt:

```bash
curl --unix-socket "$sock" "http://crush/v1/workspaces/$ws/agent" \
  -d "{\"session_id\": \"$sid\", \"run_id\": \"run-1\", \"prompt\": \"Why does TestLogin fail on CI?\"}"
```

The server answers `202` right away, and the agent works in the background. You
follow along on the event stream. The reply comes in as `message` events, and
when the turn is over you get a `run_complete` event. Its payload looks like
this:

```json
{
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "run_id": "run-1",
  "message_id": "4f6f2b8e-0d1c-4a57-9d3e-2a7c1b9e8f10",
  "text": "TestLogin compares timestamps from two different clocks..."
}
```

`error` is set when the turn failed, and `cancelled` is `true` when someone
cancelled it. A turn that failed also sends an `agent_event` with the type
`error` and the same `run_id`.

Set `run_id` to something unique, and match `run_complete` events against it. If
the session is busy when you send your prompt, the prompt waits in line, and the
first `run_complete` you see may belong to the turn ahead of yours.

When a request to the provider fails with an error worth another try, like a
rate limit or a server error, Crush waits a few seconds and sends it again. You
get an `agent_event` before each wait, so you can tell the user why nothing is
happening. Its payload looks like this, plus an empty `message`:

```json
{
  "type": "retrying",
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "session_title": "Fix the flaky test",
  "run_id": "run-1",
  "progress": "Internal Server Error. Retrying in 10s."
}
```

No event marks the end of the wait. It's over once the reply has text or the
turn ends.

To attach files, add an `attachments` list. Each attachment has `file_path`,
`file_name`, `mime_type`, and `content`, with the content base64-encoded.

The run belongs to the workspace, not to your HTTP request, so hanging up
doesn't stop it. To stop it, cancel it:

```bash
curl --unix-socket "$sock" -X POST \
  "http://crush/v1/workspaces/$ws/agent/sessions/$sid/cancel"
```

The agent can't do anything until a provider is configured.
`GET /v1/workspaces/{id}/agent` tells you where things stand: `is_ready` is
`true` once the agent is set up, `is_busy` is `true` while it's working, and
`model` is the model it uses. If you configure a provider through the API while
the workspace is open, call `POST /v1/workspaces/{id}/agent/init` to set the
agent up.

## Waiting prompts

A session works on one prompt at a time, so a prompt you send while it's busy
waits in line. Whenever that line changes, clients looking at the session get a
`prompt_queue_changed` event with the prompts that are waiting now, so you don't
have to poll for them. Its payload looks like this:

```json
{
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "count": 2,
  "prompts": ["Now fix the other test"]
}
```

`prompts` is the same list `GET {id}/agent/sessions/{sid}/prompts/list` returns,
in the order the prompts will run. A prompt that is only attachments is listed by
their names. To tell text from attachments, use
`GET {id}/agent/sessions/{sid}/prompts/details`, which lists each prompt's `text`
and the `name` and `mime_type` of its `attachments`. `count` can be higher, because it includes
prompts Crush queues for itself, like the one that picks a turn up again after a
compaction. Once nothing is waiting, `prompts` is empty and `count` is `0`.

You only hear about changes, so fetch the list once when you open a session.

## Answering prompts

### Permissions

When a tool call needs permission, you get a `permission_request` event. This
one is for a shell command:

```json
{
  "id": "b8a6e1f2-6d0e-4c4b-9a39-1f0e7c2d5a44",
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "tool_call_id": "call_8f2b1c",
  "tool_name": "bash",
  "description": "Execute command: go test ./...",
  "action": "execute",
  "params": {
    "description": "Run the tests",
    "command": "go test ./...",
    "working_dir": "/home/me/src/app",
    "run_in_background": false
  },
  "path": "/home/me/src/app"
}
```

When a command looks risky, there's also a `danger` field that says why.

For an MCP tool, `server_claim` is `read_only` or `destructive` when the MCP
server says so about its own tool. Crush doesn't check the claim, so show it as
the server's word and don't approve anything because of it.

To answer, send the request back to
`POST /v1/workspaces/{id}/permissions/grant`, wrapped in an object with an
`action`. With the request (the event's inner `payload`) in `$req`, that's:

```bash
jq -n --argjson req "$req" '{permission: $req, action: "allow"}' |
  curl --unix-socket "$sock" -d @- \
    "http://crush/v1/workspaces/$ws/permissions/grant"
```

Send the whole request as you received it, not just its `id`. A request without
its `params` is rejected.

The action is `allow` for just this call, `allow_session` to allow calls like it
for the rest of the session, or `deny`. The response is `{"resolved": true}`, or
`{"resolved": false}` if another client answered first. Either way, the clients
looking at that session then get a `permission_notification` saying how it went.

### Questions

The agent can ask the user questions. They arrive in batches, as a
`question_batch_request`:

```json
{
  "id": "9b2f0c7e-3e4d-4b8a-8f61-0c5d2e7a1b93",
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "tool_call_id": "call_51d0ae",
  "questions": [
    {
      "id": "q1",
      "type": "single_choice",
      "question": "Which database should the tests use?",
      "choices": [
        { "id": "sqlite", "label": "SQLite" },
        { "id": "postgres", "label": "PostgreSQL" }
      ]
    }
  ]
}
```

A question's `type` is `yes_no`, `single_choice`, `multi_choice`, or
`free_text`. Answer the whole batch at once with
`POST /v1/workspaces/{id}/questions/answer`:

```json
{
  "batch_request_id": "9b2f0c7e-3e4d-4b8a-8f61-0c5d2e7a1b93",
  "responses": [{ "request_id": "q1", "selected_ids": ["sqlite"] }]
}
```

An MCP server can ask questions too. The request then has an `mcp_server` with
its name. Show that name, and show the questions' text as plain text, since the
server wrote it. Only the listed choices are valid, `selected` holds the IDs of the
ones to preselect, and questions with `optional` may be left out. If one of those
has a `default`, that's what is used then, so show it. There can be more questions
and choices than the agent may send. To decline, answer with an empty
`responses` list; to dismiss, cancel the batch.

Use `selected_ids` for choices, `fill_in_text` for free text, and `yes` for yes
or no questions. The server doesn't check `batch_request_id`. Your answer goes
to whatever batch is waiting at that moment, so don't answer a batch that's
already over. To dismiss a batch instead, call
`POST /v1/workspaces/{id}/questions/cancel` with no body. Both calls return
`{"resolved": true}`, or `false` if someone else got there first.

### Passwords and passphrases

When a command the agent runs asks for a GPG passphrase, a security key PIN, or
an SSH password, Crush catches the prompt and sends it to clients:

- `pinentry_prompt_request` is for GPG. Its `kind` is `passphrase`, `pin`, or
  `touch`.
- `ssh_prompt_request` is for SSH. Its `kind` is `password`, `confirm`, or
  `touch`.

Answer with the prompt's `id`:

```bash
curl --unix-socket "$sock" "http://crush/v1/workspaces/$ws/ssh/answer" \
  -d '{"request_id": "<id>", "secret": "<password>"}'
```

GPG prompts go to `pinentry/answer` instead. To decline either kind, send
`{"request_id": "<id>"}` to `ssh/cancel` or `pinentry/cancel`.

A `confirm` prompt is a yes or no question, like whether to trust a new host
key. Send `yes` as the secret to accept it, or cancel to decline.

A `touch` prompt means the user needs to touch their security key, which is
plugged into the server's machine. There's nothing to answer. Show the user a
notice until a `pinentry_prompt_notification` or `ssh_prompt_notification` comes
with the prompt's `id` as its `request_id`. GPG doesn't say that it's waiting for
a touch, so Crush assumes it when a GPG command that has its passphrase or PIN
takes longer than 0.8 seconds. Signing or decrypting a very large file can look
the same.

### MCP logins

When a tool needs more OAuth scopes than the login of its MCP server has, the
call waits for the user to log in again, as long as someone can ask them. That's
a client with an event stream opened with `terminal_host=1`, or the client that
sent `sign_in` for the session:

```bash
curl --unix-socket "$sock" -X PUT \
  "http://crush/v1/workspaces/$ws/sessions/$sid/host" \
  -d "{\"client_id\": \"$client_id\", \"ops\": [\"sign_in\"]}"
```

Each call replaces the session's `ops`, so include `read`, `write`, or `run` if
you do those too. Without such a client, the call fails right away.

An `mcp_event` with the state `needs auth` tells you that a server wants a login.
`GET {id}/mcp/pending-auth` then says why:

- `scopes` are the added scopes. They're missing if the user isn't logged in yet.
- `callers` are the tools, prompts, and resources that need them.
- `session_ids` are the sessions whose calls wait for it, the latest first.
- `id` names the request. A later request has another one.

Start the login with `POST {id}/mcp/auth`, and send the user to the link that
`GET {id}/mcp/auth-url` returns. If they don't want to log in, call
`POST {id}/mcp/decline-auth`, with the request's `id` so you don't decline a later
one. Always do one or the other, because calls wait for up to five minutes.

If someone else is logging in already, `mcp/auth` fails with the code
`auth_in_progress`. Another `mcp_event` with the state `needs auth` means the
request changed. If none of your sessions wait for it any more, send `"release":
true` with the decline to stop your login but leave the request to other clients.
The request then gets a new `id`. `GET {id}/mcp/states` has the current one as
`sign_in_id`.

## Terminals

Some commands need a real terminal, like a login that asks for a code or a
program that fills the screen. The agent can open one, and either hands the user
the keyboard or types itself while the user watches. Who runs the terminal
depends on who's connected. The first of these that fits decides:

1. The TUI that ran the session's last terminal, or else a TUI that's looking at
   the session, runs it on its own machine.
2. If an editor runs the session's commands in its own terminals, which it does
   after sending `run` to `PUT {id}/sessions/{sid}/host`, there's no terminal.
3. If a client that shows terminals but can't run them is connected, the server
   runs it.
4. Otherwise, there's no terminal.

Without a terminal, the agent is told that none is attached, and falls back to
running the command without one. A terminal never moves: one that the server
runs stays there, even if a TUI opens the session later.

The third case is for clients like a phone or a web page. To be one of them,
open your event stream with `terminal_view=1`:

```bash
curl -N --unix-socket "$sock" \
  "http://crush/v1/workspaces/$ws/events?client_id=$client_id&terminal_view=1"
```

If you can also answer [password prompts](#passwords-and-passphrases), add
`terminal_host=1`. Don't send that one alone: it says that you run terminals
yourself, as the TUI does.

The agent can only open terminals once a client has set it up with
`{"interactive": true}`, which is the body of
`POST /v1/workspaces/{id}/agent/init`. The program gets the project's
[`env` settings](/configuration/options#environment-variables), like the agent's
other commands. The server runs one terminal at a time, for all its workspaces
together, so give the user a way to [end one](#typing).

You get a `terminal` event when the server opens a terminal (`created`), when
the keyboard changes hands or the program ends (`updated`), and when the server
forgets the terminal (`deleted`). Its payload looks like this:

```json
{
  "id": "001",
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "tool_call_id": "call_5d315f",
  "command": "gh auth login",
  "working_dir": "/home/me/src/app",
  "description": "Log in to GitHub",
  "user_opened": false,
  "private": false,
  "user_controlled": true,
  "exited": false,
  "exit_code": 0
}
```

`user_controlled` is `true` while the user holds the keyboard, and `false` while
the agent does. There's also a `title` once the program has set one. The event
goes to every client of the workspace, whatever session it's looking at. You
only hear about changes, so call `GET /v1/workspaces/{id}/terminals` once when
you connect to get the terminals that are already open.

### Opening a terminal

The user can also have a terminal of their own, like with `!!` in the TUI. Open
it in a session with `POST /v1/workspaces/{id}/terminals`:

```json
{
  "session_id": "bdc714a6-84b5-4c51-af63-4bf598e526ac",
  "command": "vim main.go",
  "cols": 100,
  "rows": 30
}
```

Without a `command`, you get the user's shell. Without `cols` and `rows`, the
size is 80 by 24. The answer is the terminal, just like in the event, with
`user_opened` set to `true`. The server runs it no matter who's connected, and
the user has the keyboard, so you can [show it](#showing-the-screen) and
[type into it](#typing) right away. While another terminal is running, you get a
`409`.

The agent of that session can read the terminal and ask the user for the
keyboard. To keep it out, send `"private": true`.

When the program ends, the server saves what the terminal showed as a message in
the session, like the output of a shell command. For a shell, the command in
that message is `interactive shell`. Nothing is saved if the terminal was
private, or if the agent had the keyboard, because then it has seen the output
already.

### Showing the screen

The server keeps track of the screen for you, so you don't have to understand
escape sequences. Ask for it with the terminal's `id` in `$tid`:

```bash
curl --unix-socket "$sock" \
  "http://crush/v1/workspaces/$ws/terminals/$tid/screen"
```

```json
{
  "terminal": { "id": "001", "command": "gh auth login" },
  "version": 1,
  "cols": 80,
  "rows": 24,
  "cursor": { "x": 31, "y": 0 },
  "lines": [
    [{ "text": "?", "fg": "2", "bold": true }, { "text": " Where do you use GitHub?" }],
    [{ "text": "> GitHub.com", "fg": "6" }],
    [{ "text": "  Other" }]
  ]
}
```

This one is shortened: `terminal` is the whole object from the event, and
`lines` has an entry for each row, even an empty one. A row is a list of pieces
that each have one style: a color for the text in `fg` and behind it in `bg`,
and `bold`, `faint`, `italic`, `underline`, `reverse`, or `strikethrough`. A
color is `#rrggbb` or a number from `0` to `255`. Draw the first 16 with your
theme's ANSI colors. The cursor's position counts from 0, and `hidden` is `true`
when the program hides it.

To follow the screen, send the `version` you have as `after`, and in `wait` how
many seconds you're willing to wait, up to 30:

```bash
curl --unix-socket "$sock" \
  "http://crush/v1/workspaces/$ws/terminals/$tid/screen?after=1&wait=25"
```

The server answers as soon as something changed after that version. If nothing
did, you get the same version again when the time is up. A busy program changes
its screen all the time, so take a short break between requests.

### Typing

While the user holds the keyboard, send what they type to
`POST /v1/workspaces/{id}/terminals/{tid}/input`:

```json
{ "text": "123456", "keys": ["enter"] }
```

The `text` goes first, and with `"paste": true` it arrives as a paste. Then come
the `keys`, by name: `enter`, `tab`, `esc`, `up`, `f5`, `ctrl+c`, and so on.
Wait for the answer before you send more, so everything arrives in order. While
the agent holds the keyboard, and once the program has ended, you get a `409`.

To change who holds it, send an `action` to `terminals/{tid}/control`:

- `user` takes the keyboard from the agent.
- `agent` hands it back. An agent that handed the terminal to the user usually
  waits for this, or for the program to end.
- `kill` ends the program.

`terminals/{tid}/resize` takes `cols`, from 20 to 500, and `rows`, from 5 to
200. Every client sees the terminal at the same size.

### When a terminal ends

Once its program has ended, a terminal stays in the list for 5 minutes, so you
can still show how it went. Deleting its session or closing its workspace ends
the program too, and then the terminal is gone right away. After that, asking
for it returns `404`.
