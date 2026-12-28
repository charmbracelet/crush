---
title: Server Configuration
summary: Configure addresses, flags, inherited environment, cache files, and server security.
description: Choose Unix sockets, named pipes, or loopback TCP; understand whose environment commands get, first-client flags, timeouts, logs, locks, and optional tokens for TCP.
tags: The server's environment, Addresses, Options, Files, Security
---

## The server's environment

Every Crush window brings the environment of the terminal it runs in, and the
server keeps them apart:

- The commands and hooks the agent runs for a prompt get the environment of the
  window you sent it from. So do the commands you run with `!`. When you carry
  on with a session in another window, it switches to that window's environment.
  If the agent is still busy with another window's prompt, yours waits its turn.
- Your config (including any `$VARIABLES` in your [`crushrc`](/configuration)),
  LSPs, and MCP servers get the environment of the window that opened the
  project, because all of its windows share them.

So if you activate a Python virtualenv in one terminal but not in another, the
agent uses the right `PATH` in both. And when you export an API key, the next
project you open from that terminal can use it, even if the server was already
running.

Variables that your config sets win over a window's own. They're worked out once,
when the project opens, so they're the same in all of its windows.

The server itself keeps the environment of the terminal that started it. It reads
its own settings there (see [Environment variables](#environment-variables)), and
so does the AWS SDK for its credentials.

A window on [another machine](#other-machines) keeps its environment to itself,
since its paths would mean nothing to the server. Its commands get the environment
of the window that opened the project, or the server's if that window was on
another machine too.

### Addresses

`--host` takes a URL. The part before `://` decides how clients connect:

| Scheme     | Example                       | Notes                                         |
| ---------- | ----------------------------- | --------------------------------------------- |
| `unix://`  | `unix:///tmp/crush.sock`      | The default on macOS and Linux                |
| `npipe://` | `npipe:////./pipe/crush.sock` | The default on Windows                        |
| `tcp://`   | `tcp://127.0.0.1:8080`        | Open unless you set a [token](#tokens)        |
| `http://`  | `http://127.0.0.1:8080`       | Same as `tcp://`                              |

Clients start servers on their own for Unix sockets and named pipes. They also do
it for a TCP address on this machine, like `127.0.0.1` or `localhost`, but only
if you've set a [token](#tokens), since without one anyone on the machine could
use the server. If you're fine with that, start the server yourself.

A client can't start a server on another machine. When an address last led to one,
as an SSH tunnel does, the client doesn't start one here either, so a tunnel that
is down won't leave you working on the wrong machine.

Clients always connect to a TCP address directly, whatever `HTTP_PROXY` says.

The default socket is called `crush-<uid>.sock`, where `<uid>` is your user ID.
Every terminal you open has to find the same one, so where it goes doesn't
depend on `$TMPDIR` or `$HOME`, which an SSH login, tmux, or `sudo` can set
differently. It goes in `$XDG_RUNTIME_DIR` if that's set, or else in
`/run/user/<uid>`, as long as the directory belongs to you, has mode `0700`, and
the socket path fits in 104 bytes, the longest a Unix socket can be on macOS.
Otherwise, which is the usual case on macOS, it goes in `/tmp/crush-<uid>`.
Crush creates `/tmp/crush-<uid>` with mode `0700`, and the server won't start if
it already exists but isn't a directory of yours with mode `0700`. On Windows,
the default is the named pipe `\\.\pipe\crush-<user SID>.sock`.

Older versions put the socket in `$TMPDIR` on macOS, so the first time you run
an upgraded Crush there, it starts a new server rather than reusing one an older
version started. The old one exits once its windows close.

`crush server --help` shows the default address. To get the default socket path
in a shell:

```bash
uid=$(id -u)
sock="/tmp/crush-$uid/crush-$uid.sock"
for dir in "$XDG_RUNTIME_DIR" "/run/user/$uid"; do
  case "$dir" in /*) ;; *) continue ;; esac
  mode=$(stat -c %a "$dir" 2>/dev/null || stat -f %Lp "$dir" 2>/dev/null)
  cand="${dir%/}/crush-$uid.sock"
  if [ -d "$dir" ] && [ -O "$dir" ] && [ "$mode" = 700 ] && [ ${#cand} -le 104 ]; then
    sock="$cand"
    break
  fi
done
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
| `--yolo`, `-y`, `--sysadmin` | The workspace's permission mode: `-y` for yolo, `-yy` or `--sysadmin` for sysadmin. Only the first window counts. | Not used. |

`crush server` also takes `--allow-remote`, which lets it listen on a TCP
address that isn't loopback. Read [Security](#security) first. With `--dial`,
it connects out to a bridge instead of listening. See
[Dialing out to a bridge](/server/operations#dialing-out-to-a-bridge).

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
| `CRUSH_SERVER_AUTH_TOKEN`    | not set          | both    | Makes a TCP server require this token, and clients send it. See [Tokens](#tokens).         |
| `CRUSH_SERVER_DIAL_TOKEN`    | not set          | server  | The token `crush server --dial` sends to the bridge. Required with `--dial`.               |
| `CRUSH_DATA_DIR`             | `.crush`         | client  | Where project data goes when you don't pass `--data-dir`. Only the first window counts.    |
| `CRUSH_SKIP_DATADIR_LOCK`    | off              | server  | Turns off the project lock file. Only for filesystems that don't support file locks.       |
| `CRUSH_CACHE_DIR`            | `~/.cache/crush` | both    | Where the server folders go. See [Files](#files).                                          |
| `XDG_CACHE_HOME`             | not set          | both    | When `CRUSH_CACHE_DIR` isn't set, the cache goes in `$XDG_CACHE_HOME/crush`.               |
| `XDG_RUNTIME_DIR`            | not set          | both    | Where the default socket goes. See [Addresses](#addresses).                                |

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
| `elsewhere`                | Says that a TCP address last led to a server on another machine.            |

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

Anyone the server lets in can do anything you can do in Crush: read your config,
talk to the agent, and run commands on your machine as you.

With a Unix socket, only you can connect. On Linux, macOS and FreeBSD the server
checks which user is on the other end of each connection and drops it unless
it's you. The socket file is also created so only you can open it, which is all
the protection there is on other systems.

On Linux, `unix://@name` is an abstract socket. It has no file, so anyone on the
machine (in the same network namespace) can reach it, and the user check is what
keeps them out. On other systems `@name` is just a file name in the current
directory.

TCP has no such protection. Unless you set a token, any process that can reach
the port can connect, including other people's processes on the same machine.

### Tokens

A token is a password for a TCP server. It's optional: there is none until you
set `CRUSH_SERVER_AUTH_TOKEN`. Once you do, the server turns away every client
that doesn't send the same token.

Make a token once:

```bash
openssl rand -hex 32
```

Then set it wherever you run the server or a client:

```bash
export CRUSH_SERVER_AUTH_TOKEN=<your token>

# In one terminal
crush server --host tcp://127.0.0.1:8080

# In another
crush --host tcp://127.0.0.1:8080
```

A token has to be at least 16 characters. The server won't start with a shorter
or empty one, so a mistake in a script can't leave it open. To change the token,
restart the server with a new one.

Set the variable in your shell, not in your Crush config. Clients don't look for
it there, and the config's variables reach every command the agent runs. If a
TCP server finds the token only in the config, it won't start.

Even with a token, the health check and the API reference (`/v1/docs/`) are open
to everyone. Unix sockets and named pipes don't use tokens.

### Other machines

Nothing sent over TCP is encrypted, not even the token, so anyone who can watch
the network can read it. The safest way to reach a server on another
machine is to leave it on `127.0.0.1` and use an SSH tunnel:

```bash
ssh -L 8080:127.0.0.1:8080 devbox
crush --host tcp://127.0.0.1:8080 --cwd /home/me/app
```

`--cwd` is the project's directory on that machine. Without it, Crush asks for the
directory you're in, which may not exist there.

`crush server` refuses a TCP address that isn't loopback, like `0.0.0.0`,
`:8080`, or a LAN address, unless you pass `--allow-remote`. Only do that with
a token, and on a network you trust, such as a VPN. With a token you can also use
the machine's name in `--host`. Without one, the server only answers to
`localhost`, an IP address, or the exact host it listens on, so that no web page
can reach it under a name of its own.

A client can't tell whether a TCP server is really yours, so it prints a warning
when it connects over TCP. It sends its environment, including any API keys you
exported, only to a server that says it runs on the same machine as the same user.

