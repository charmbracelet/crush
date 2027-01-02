---
title: Sharing a workspace across clients
summary: Share live Crush sessions, messages, permissions, LSPs, and MCP state across client windows.
description: Learn how shared Crush workspaces key clients by working directory, start fresh sessions, reflect active state, enforce first-client flags, and expire after event streams close.
tags: Sharing a workspace, clients, workspaces, IsBusy, AttachedClients
---

When Crush is run against a shared backend (for example two TUIs talking to
the same `crush server`), clients are grouped into **workspaces** keyed by
their resolved `--cwd`. Two clients with the same `--cwd` join the same
underlying workspace, so they share the session list, message history,
permission queue, LSP, and MCP state.

Joining is implicit: pointing a second client at the same working directory
attaches it to the existing workspace. Each new invocation, however, starts
in its own fresh session by default. To pick up the conversation another
client already has open, use the session manager (the session picker) and
select it. Press <kbd>ctrl+s</kbd> any time to open the session manager and
pick up any conversation where you left off. A mark before the title says what
a session is doing:

- An orange dot and "needs you": it waits for your answer or approval. These go
  first.
- A spinner: it's running.
- A plain dot: it finished while you were elsewhere. Opening it clears the dot.

Through the API, sessions also surface these signals:

- `IsBusy` is set while an agent turn is in flight for that session.
- `NeedsUser` is set while it waits for an answer to a question or permission
  request.
- `AttachedClients` reports how many clients are currently viewing it.

A non-zero `AttachedClients` (often combined with `IsBusy`) is the cue that a
session is "in progress" on another client and joining it will mirror that
view live.

The first client to create a workspace fixes its process-wide flags. In
particular, `--yolo`, `--sysadmin`, `--debug`, and `--data-dir` follow a
**first-wins** rule: later clients that arrive at the same `--cwd` with
different values for those flags do not change the running workspace. A debug
log line is emitted recording the mismatch, and the workspace keeps the flags
it was created with.

A workspace lives as long as at least one client has an SSE event stream
open against it. When the last stream disconnects, the workspace is torn
down. There is a short grace window right after `POST /v1/workspaces` so a
client that has created the workspace but not yet opened its event stream
does not get reaped before it can attach. A client whose stream drops has a
few seconds to reconnect (`CRUSH_SERVER_DETACH_GRACE`). A server you start
yourself keeps its workspaces open instead; see
[When a workspace closes](/server/index#when-a-workspace-closes) for the
full rules.

