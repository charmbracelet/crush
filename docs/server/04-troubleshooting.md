---
title: Troubleshooting
summary: Resolve startup failures, stale processes, project locks, and stale server environments.
description: Diagnose Crush server failures with startup logs, ready timeouts, version checks, data directory locks, environment restarts, and direct workspace or version HTTP queries.
tags: Troubleshooting, CRUSH_SERVER_READY_TIMEOUT, Upgrading, environment
---

**"failed to initialize crush server"**

The client couldn't reach a server in time. Usually it started one that didn't
come up. Look at `stderr.log` and `crush.log` in the server's folder (see
[Files](/server/configuration#files)). If the server was only slow to start, raise
`CRUSH_SERVER_READY_TIMEOUT`.

You can also get this when a server is already running but stops answering. In
that case, `stderr.log` may be from an older start. Stop the server and try
again.

**"missing or wrong token"**

The server was started with a [token](/server/configuration#tokens). Set
`CRUSH_SERVER_AUTH_TOKEN` to the same value in the terminal you run the client
from.

**"data directory already in use by another crush process"**

Another server already has this project open. The message usually says "this
project is open in another Crush process" with its process ID and, when it's a
server that says where it listens, the address to pass to `--host`. This mostly
happens when two servers are running on different addresses, because two
terminals worked out different default sockets (see
[Addresses](/server/configuration#addresses)), for example with different
`XDG_RUNTIME_DIR` values, or because a server from an older version is still
using its socket in `$TMPDIR`. Stop the one you don't need, or connect to it with
`--host`.

**The old version is still running after an upgrade**

The old server is waiting for its workspaces to close (see
[Upgrading](/server/operations#upgrading)). Close your Crush windows, or stop the server yourself.

**The agent doesn't see an environment variable you just set**

Restart the server (see [The server's environment](/server/configuration#the-servers-environment)).

**What is the server doing?**

Ask it. With the `$sock` variable from [Addresses](/server/configuration#addresses):

```bash
# Paths of open workspaces
curl -s --unix-socket "$sock" http://crush/v1/workspaces | jq -r '.[].path'

# Which version is running
curl -s --unix-socket "$sock" http://crush/v1/version
```

For more, see [API.md](/server/api).
