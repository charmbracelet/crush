---
title: Server Configuration
summary: Configure addresses, flags, inherited environment, cache files, and server security.
description: Choose Unix sockets, named pipes, or loopback TCP; understand server environment capture, first-client flags, timeouts, logs, locks, and the risks of unauthenticated remote access.
tags: The server's environment, Addresses, Options, Files, Security
---

## The server's environment

The server gets its environment from the terminal that started it, and it reads
that environment once. Everything that runs inside the server uses it: your
config (including any `$VARIABLES` in your [`crushrc`](/configuration)),
LSPs, MCP servers, and the commands the agent runs.

That has a catch. Say you start Crush in one terminal, then open a second
terminal, activate a Python virtualenv, and start Crush there too. The agent in
the second window still runs commands with the first terminal's `PATH`. In the
same way, an API key you export after the server started won't reach the server.
The same goes for `CRUSH_DATA_DIR`: the server uses its own value, not the one
in your terminal. Use `--data-dir` if you need a different data directory for
one project.

So when you change an environment variable Crush depends on, restart the server.
Close your Crush windows and wait for it to exit, or stop it yourself.

The one exception is shell commands you run from the TUI prompt with `!`. They
get the environment of the window that opened the workspace, on top of the
server's.

### Addresses

`--host` takes a URL. The part before `://` decides how clients connect:

| Scheme     | Example                       | Notes                                         |
| ---------- | ----------------------------- | --------------------------------------------- |
| `unix://`  | `unix:///tmp/crush.sock`      | The default on macOS and Linux                |
| `npipe://` | `npipe:////./pipe/crush.sock` | The default on Windows                        |
| `tcp://`   | `tcp://127.0.0.1:8080`        | Set a token; read [Security](#security)       |
| `http://`  | `http://127.0.0.1:8080`       | Same as `tcp://`                              |

Clients only start servers on their own for Unix sockets and named pipes. With
TCP, start the server yourself before you connect. Clients also skip the version
check from [Upgrading](/server/operations#upgrading) on TCP.

The default socket is called `crush-<uid>.sock`, where `<uid>` is your user ID.
It goes in `$XDG_RUNTIME_DIR` if that's set, which on Linux is usually
`/run/user/<uid>`. Otherwise it goes in `$TMPDIR`, a private per-user directory
on macOS, and if that isn't set either, in `/tmp`.

If the full path comes out longer than 104 bytes, which is too long for a Unix
socket on macOS, Crush uses `/tmp/crush-<uid>.sock` instead. On Windows, the
default is the named pipe `\\.\pipe\crush-<user SID>.sock`.

To get the default socket path in a shell:

```bash
dir="${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}"
sock="${dir%/}/crush-$(id -u).sock"
[ ${#sock} -gt 104 ] && sock="/tmp/crush-$(id -u).sock"
echo "$sock"
```

## Options

The mode itself and its three timeouts can also go in your config:

<code-group>

```bash title="crushrc"
# crushrc
option experimental client-server true
option experimental server-ready-timeout 30
option experimental server-idle-timeout 60
option experimental server-detach-grace 10
```

```json title="crush.json"
{
  "options": {
    "experimental": {
      "client_server": true,
      "server_ready_timeout": 30,
      "server_idle_timeout": 60,
      "server_detach_grace": 10
    }
  }
}
```

</code-group>

Each option stands in for the matching environment variable below, and the
variable wins when both are set. All three timeouts take a plain number of
seconds in the config.

### Flags

These flags work on `crush`, `crush run`, `crush login`, and `crush logout`. The
last column says what they do on `crush server`.

| Flag               | On a client                                                                                         | On `crush server`                              |
| ------------------ | --------------------------------------------------------------------------------------------------- | ---------------------------------------------- |
| `--host`, `-H`     | Which server to use. See [Addresses](#addresses). A server the client starts gets the same address. | Where to listen.                               |
| `--debug`, `-d`    | Turns on debug logging for the workspace and for this client. Only the first window counts.         | Turns on debug logging for the server.         |
| `--data-dir`, `-D` | Where the project's data goes. Only the first window counts.                                        | Doesn't change where projects keep their data. |
| `--cwd`, `-c`      | The project directory to open.                                                                      | Not used.                                      |
| `--yolo`, `-y`     | The workspace's permission mode: `-y` for yolo, `-yy` for sysadmin. Only the first window counts.   | Not used.                                      |

"Only the first window counts" means that when a project is already open, the
workspace keeps the settings it was opened with. See
[Sharing a workspace](/server#sharing-a-workspace).

### Environment variables

| Variable                     | Default          | Read by | What it does                                                                               |
| ---------------------------- | ---------------- | ------- | ------------------------------------------------------------------------------------------ |
| `CRUSH_CLIENT_SERVER`        | off              | client  | Turns client/server mode on. Takes `1` or `true`.                                          |
| `CRUSH_SERVER_READY_TIMEOUT` | `2m`, or `10s`   | client  | How long a client waits for a server: `2m` for one it just started, `10s` for one already running. Takes a duration like `30s` or `2m`. |
| `CRUSH_SERVER_IDLE_TIMEOUT`  | `60`             | server  | Seconds the server stays up after its last workspace closes. `0` means exit right away.    |
| `CRUSH_SERVER_DETACH_GRACE`  | `10`             | server  | Seconds the server waits for a client that dropped off to come back. `0` means don't wait. |
| `CRUSH_SERVER_AUTH_TOKEN`    | not set          | both    | A token the server requires on every request, and clients send. See [Security](#security). |
| `CRUSH_DATA_DIR`             | `.crush`         | server  | Where project data goes when the client doesn't pass `--data-dir`.                         |
| `CRUSH_SKIP_DATADIR_LOCK`    | off              | server  | Turns off the project lock file. Only for filesystems that don't support file locks.       |
| `CRUSH_CACHE_DIR`            | `~/.cache/crush` | both    | Where the server folders go. See [Files](#files).                                          |
| `XDG_CACHE_HOME`             | not set          | both    | When `CRUSH_CACHE_DIR` isn't set, the cache goes in `$XDG_CACHE_HOME/crush`.               |
| `XDG_RUNTIME_DIR`, `TMPDIR`  | not set          | both    | Where the default socket goes. See [Addresses](#addresses).                                |

If a value doesn't make sense, Crush quietly uses the default. Watch the units:
`CRUSH_SERVER_READY_TIMEOUT` needs one, like `30s`, but the other two timeouts
take a plain number of seconds, like `30`.

The server reads its variables once, when it starts. When a client starts the
server for you, the server gets them from the client's terminal, so set them
there before the server is running.

## Files

Each server address gets its own folder in Crush's cache directory. The cache
directory is `~/.cache/crush`, or `%LOCALAPPDATA%\crush\cache` on Windows. Set
`$CRUSH_CACHE_DIR` to use a different folder. If that isn't set but
`$XDG_CACHE_HOME` is, the cache goes in `$XDG_CACHE_HOME/crush`. The folder is
named after the address, like `server-unix____tmp_crush-dev.sock`, and holds:

| File                       | What it is                                                                  |
| -------------------------- | --------------------------------------------------------------------------- |
| `crush.log`                | The server's log.                                                           |
| `client.log`               | What clients log while they connect. After that, they log to the project.   |
| `stdout.log`, `stderr.log` | Output of a server that a client started. Check these if it fails to start. |
| `start.lock`               | Keeps two clients from starting two servers at once.                        |

The log is JSON, one entry per line. When it reaches 10 MB, Crush starts a new
file. To follow it:

```bash
tail -F ~/.cache/crush/server-*/crush.log
```

If you changed the cache directory, use that path instead.

While a project is open, the server also holds a lock file, `crush.lock`, in the
project's data directory (`.crush` by default). It stops a second server from
opening the same project. Crush in local mode doesn't use this lock.

## Security

By default the server doesn't check who's connecting. Anyone who can reach it
can do anything you can do in Crush: read your config, talk to the agent, and
run commands on your machine as you.

With a Unix socket, file permissions decide who can connect. The default socket
goes in a per-user directory when there is one: `$XDG_RUNTIME_DIR` on Linux,
`$TMPDIR` on macOS. If it ends up in `/tmp` on a machine you share with other
people, check the socket's permissions.

TCP has no such protection. Any process that can reach the port can connect,
including other people's processes on the same machine. If you use TCP, set a
token, and bind to `127.0.0.1` rather than `0.0.0.0` or a public address unless
something else protects the port.

### Requiring a token

Set `CRUSH_SERVER_AUTH_TOKEN` and the server answers `401` to any request that
doesn't carry it as `Authorization: Bearer <token>`. The exception is
`GET /v1/health`, which only says whether the server is up. Clients send the
token when the variable is set for them too:

```bash
export CRUSH_SERVER_AUTH_TOKEN="$(openssl rand -base64 32)"

# On the machine that hosts the server
crush server --host tcp://127.0.0.1:8080

# On a client, with the same value
crush --host tcp://127.0.0.1:8080
```

A client that starts a server for you passes the variable on to it. The token
works on Unix sockets and named pipes as well, though those don't need one.

The token is sent as is, and plain HTTP doesn't encrypt it. Anyone who can see
the traffic can read it. Keep it on a network you trust, such as loopback, an
SSH tunnel, or a VPN like Tailscale, or put a reverse proxy with TLS in front
of the server.

