---
title: Starting and stopping
summary: Start, stop, reload, and upgrade a shared Crush server safely.
description: Learn automatic startup, startup locking, idle and ready timeouts, graceful termination, SIGHUP reload, version upgrades, and manual server commands with custom hosts and debug logging.
tags: Starting, Stopping, Reloading config, Upgrading, Running the server yourself
---

### Starting

When a client can't reach a server, it starts one:

1. If there's a socket file but nothing is listening on it (left over from a
   crash, for example), the client deletes it.
2. It runs `crush server` in the background, apart from your terminal, so
   closing the terminal doesn't close the server.
3. It waits for the server to answer. By default it gives up after 2 minutes,
   since a new server loads its config before it answers, and that can take a
   while on a slow network. A server that was already running gets 10 seconds.
   To change both, set `CRUSH_SERVER_READY_TIMEOUT` to something like `30s`.

If two terminals start Crush at the same moment, you still get one server. The
first terminal takes a lock while it starts the server, and the second one waits
for it and then uses that server.

With a TCP address, a client only starts a server on this machine, and only if
there's a token. See [Addresses](/server/configuration#addresses).

### Stopping

The server shuts itself down 60 seconds after its last workspace closes. If you
open Crush again before then, it reuses the running server. You can change the
delay with `CRUSH_SERVER_IDLE_TIMEOUT`, in seconds. Set it to `0` to have the
server exit as soon as its last workspace closes.

This timer only starts once a workspace has closed. A server that no client
ever uses shuts itself down the same way, counting from when it started.

To stop the server yourself, send it `SIGTERM`:

```bash
pkill -f 'crush server'
```

If it's running in your terminal, `ctrl+c` does the same. Either way, it closes
every workspace first, giving them up to 15 seconds, and then exits.

On Windows, end the process in Task Manager. That stops it right away, without
closing the workspaces first.

### Reloading config

`SIGHUP` doesn't stop the server. It reloads the server's config, and the config
of every open workspace, from disk:

```bash
pkill -HUP -f 'crush server'
```

If a config fails to load, the workspace keeps its old settings and the error
goes to the log.

### Upgrading

When a client starts, it checks the server's version. If you've upgraded Crush
and the server is still running the old version, the client asks it to shut down
so it can start a new one. The server only agrees when no workspaces are open,
so if you still have Crush open somewhere, the client keeps using the old server
for now. Once you close everything, the old server exits within a minute, and
the next `crush` you run starts the new version.

The check also looks at when the `crush` binary was built or installed. So a
rebuilt or reinstalled binary counts as new, even if the version number is the
same.

A client never stops a server on another machine, because it couldn't start it
again. If the versions differ, the window tells you and keeps using the server.

## Running the server yourself

You can start the server by hand. That's useful when you want to watch its logs
or run it somewhere other than the default socket:

```bash
crush server
```

Without flags, it listens where clients look by default. To use a different
address, pass `--host`, and give clients the same `--host` so they can find it:

```bash
# In one terminal
crush server --host unix:///tmp/crush-dev.sock

# In another
CRUSH_CLIENT_SERVER=1 crush --host unix:///tmp/crush-dev.sock
```

When the server runs in a terminal, it logs there as well as to its log file.
Add `--debug` for more detail. A server that a client starts always logs at the
normal level, so starting it yourself is how you get debug logs out of the
server.

A server you start by hand doesn't shut itself down. It keeps running until you
stop it, even with nothing open. Its workspaces stay open after their clients
disconnect or quit, too, so headless work a script started keeps going. A
workspace there closes only when the last client holding it releases it with
`DELETE /v1/workspaces/{id}` (see [Leaving](/server/api/workspaces#leaving)), or
when the server stops.

### Dialing out to a bridge

In a sandbox that accepts no incoming connections, the server can connect out
instead. It dials a bridge, a program you run elsewhere that passes API requests
back to it over websockets:

```bash
export CRUSH_SERVER_DIAL_TOKEN=<your token>
crush server --dial wss://bridge.example.com/tunnel/team/key
```

The bridge gets the token as a bearer token. Crush doesn't check who sends
requests through the tunnel, and whoever does can run commands as you, so the
bridge has to do that.

Crush only dials `ws://` addresses on your own machine, because nothing sent
over `ws://` is encrypted, not even the token. Use `wss://` for any other
machine. `--allow-remote` turns this check off.

If the connection drops, or the bridge doesn't answer a ping within 20 seconds,
Crush dials again, waiting up to 30 seconds between tries. The bridge has to
keep reading the control socket to answer those pings, which most websocket
libraries do by themselves. The server exits when the bridge tells it to, or
when another Crush takes over the tunnel.

You can't combine `--dial` with `--host`.
