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
| `crush logout` | Same as `crush`.                                                                                                      |
| `crush logs`   | Shows the logs of the server and its clients too, together with the project's.                                        |
| `crush acp`    | Same as `crush`, so the threads in your editor and your Crush windows share their projects.                           |

If a running server doesn't answer within a few seconds, `crush run` stops with
an error instead of working locally. If the running server is an old version
with nothing open, `crush run` replaces it with a new one.

`crush logout` opens the current directory as a workspace while it runs, so it
can create a `.crush` folder there.

`crush session` goes through the server if one is already running, like
`crush run`, and otherwise reads the project database straight from disk. Only
`crush session vacuum` doesn't work in client/server mode. `crush stats` always
reads the databases from disk, so it works whether a server is running or not.

