---
title: Commands
summary: See which Crush CLI behaviors change when client/server mode is enabled.
description: Compare crush, login, run, logout, logs, acp, session, stats, and projects behavior, including local fallbacks, startup timing, and direct database reads.
tags: Commands, crush run, crush logout, crush session, crush stats, crush projects
---

Most commands work the same with or without client/server mode. These are the
ones that don't:

| Command        | With `CRUSH_CLIENT_SERVER=1`                                                                                          |
| -------------- | --------------------------------------------------------------------------------------------------------------------- |
| `crush`        | Connects to the server, and starts one if needed.                                                                     |
| `crush login`  | Same as `crush`.                                                                                                      |
| `crush run`    | Uses the server only if one is already running. Otherwise it runs locally, so a one-off prompt leaves nothing behind. |
| `crush logout` | Always goes through a server, even without `CRUSH_CLIENT_SERVER`, and starts one if needed.                           |
| `crush logs`   | Shows the project log, which client/server mode doesn't write to. Read the server's `crush.log` instead.              |
| `crush acp`    | Always runs locally, in the process the editor starts, even when a server is running.                                 |

`crush run` waits half a second for a running server to answer. If it's slower
than that, `crush run` works locally instead. If the running server is an old
version with nothing open, `crush run` replaces it with a new one.

`crush logout` opens the current directory as a workspace while it runs, so it
can create a `.crush` folder there.

`crush session` and `crush stats` read the project database straight from disk,
so they work whether a server is running or not. `crush projects` only lists
projects that were opened in local mode at least once.

