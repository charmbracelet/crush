---
title: Client/Server Mode
summary: Run one backend for multiple Crush windows and external tools.
description: Enable client/server mode with CRUSH_CLIENT_SERVER, share workspaces and session state, route prompts between windows, understand reconnect and close behavior, and connect to the HTTP API.
tags: Client/Server Mode, local mode, workspaces, clients
---

Normally, each `crush` you start runs on its own. The TUI, the agent, your LSPs
and MCP servers, and the session database all live in that one process, and they
all go away when you quit. This page calls that local mode.

Client/server mode splits Crush in two. A background `crush server` process runs
the agent and everything around it, and the TUI becomes a client that talks to
the server over HTTP. You get two things out of that:

- Several Crush windows can work in the same project at once. They see the same
  sessions, and the LSPs and MCP servers only start once.
- Other programs, like an editor plugin or a script, can talk to Crush too. See
  [API.md](/server/api).

Client/server mode is off by default.

## Turning it on

Set `CRUSH_CLIENT_SERVER` and run Crush like you normally would:

```bash
export CRUSH_CLIENT_SERVER=1
crush
```

`1` and `true` both work, but `yes` and `on` don't. Add the `export` to your
shell profile to keep it on, or turn it on in your config instead:

<code-group>

```bash title="crushrc"
# crushrc
option experimental client-server true
```

```json title="crush.json"
{
  "options": {
    "experimental": { "client_server": true }
  }
}
```

</code-group>

When `CRUSH_CLIENT_SERVER` is set, it wins over the config, so
`CRUSH_CLIENT_SERVER=0` runs a single Crush in local mode even when your config
turns client/server mode on.

The first time, there's no server yet, so Crush starts one in the background,
waits for it to come up, and connects to it. After that, every `crush` you run
connects to the same server. You don't have to look after it: it shuts itself
down a minute after you close your last Crush window.

## How it works

There are three parts:

1. The server runs in the background. It listens on a Unix socket, or on a named
   pipe on Windows.
2. A workspace is one project directory that is open on the server. A directory
   never has more than one workspace, even when several windows have it open.
3. A client is anything that talks to the server, like a Crush window.

When you start the TUI, it asks the server for a workspace for the current
directory. If another window already has that directory open, the TUI joins that
workspace. If not, the server opens a new one.

### Sharing a workspace

Everyone in a workspace sees the same sessions and messages. Each window tells
the server which session it's showing, and permission requests and questions
from the agent only go to the windows showing the session that asked. If two
windows show that session, both get the prompt. The first answer counts, and the
other window's dialog goes away.

Settings are shared, too. A workspace keeps the settings of the window that
opened it, so a second window in the same project ignores its own `-y`,
`--debug`, and `--data-dir` flags. A second window started with `-yy` or
`--sysadmin` still prints the sysadmin warning, but the mode doesn't change.
And if you switch permission modes from inside the TUI, the change applies to
every window in the workspace.

The environment isn't shared. The agent runs commands with the environment of the
window you sent the prompt from. See
[The server's environment](/server/configuration#the-servers-environment).

### When a workspace closes

A workspace stays open while at least one client is connected to it. When the
last one leaves, the server closes it: it stops whatever the agent is still
doing, stops the LSPs and MCP servers, and closes the database. That's what
happens when you quit Crush in local mode, too.

A client that quits normally leaves right away. If a client disappears without
saying goodbye, because it crashed or its terminal was killed, the server holds
its place for 10 seconds in case it comes back.

The TUI reconnects by itself when it loses its connection. If it reconnects and
finds its workspace gone, for instance because the server restarted, it opens
the workspace again and carries on. Sessions are stored on disk, so none of them
are lost. If the server itself dies, the TUI starts a new one, as it does when you
open Crush. If it can't, for instance because the server was on another machine,
it keeps trying until the server is back.

