---
title: Sending a prompt
summary: Create sessions, submit runs, and answer interactive agent requests over HTTP.
description: Send prompts with run IDs and attachments, follow asynchronous events, cancel work, inspect agent state, and resolve permission, question, GPG, and SSH prompts.
tags: Sending a prompt, Waiting prompts, Answering prompts, Permissions, Questions, Passwords and passphrases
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
cancelled it.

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
in the order the prompts will run. `count` can be higher, because it includes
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
    "run_in_background": false,
    "auto_background_after": 0
  },
  "path": "/home/me/src/app"
}
```

When a command looks risky, there's also a `danger` field that says why.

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
