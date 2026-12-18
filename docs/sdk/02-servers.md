---
title: Servers
summary: Start a private Crush server for your app, or connect to one that is already running.
description: Use sdk.StartServer to embed Crush with its own server, or sdk.Connect to join the server the crush CLI uses. Covers server options, hosts, workspaces, and cleanup.
tags: SDK, StartServer, Connect, workspaces, embedding
---

The SDK always talks to a Crush server. You can start one that belongs to your
program, or connect to one that is already running.

## Starting your own server

`sdk.StartServer` runs `crush server` and connects to it. This is the way to
embed Crush: the server only lives as long as your program needs it.

```go
client, err := sdk.StartServer(ctx, sdk.ServerOptions{
	Binary: "/usr/local/bin/crush",
	Env:    []string{"ANTHROPIC_API_KEY=" + key},
	Stderr: os.Stderr,
})
if err != nil {
	return err
}
defer client.Close()
```

All the options are optional:

| Option         | What it does                                                                                       |
| -------------- | -------------------------------------------------------------------------------------------------- |
| `Binary`       | The `crush` to run. Defaults to `crush` from `PATH`.                                               |
| `Host`         | Where the server listens. Defaults to a private socket (a named pipe on Windows) only you know.   |
| `DataDir`      | The server's global data directory. Defaults to Crush's usual one.                                |
| `Env`          | Extra environment variables for the server, such as API keys. It also inherits your environment. |
| `Stderr`       | Where the server's error output goes. Defaults to nowhere.                                        |
| `StartTimeout` | How long the server may take to come up. Defaults to 30 seconds.                                  |
| `IdleTimeout`  | How long the server keeps running while no workspace is open. Defaults to a minute.             |

`client.Close` closes your workspaces and stops the server. If your program
dies without calling it, the server notices and shuts itself down, like the
server the TUI starts.

That is because the server stops once it has had no workspace open for
`IdleTimeout`, a minute by default. Open a workspace soon after `StartServer`,
and keep one open while you use the client. If your program goes a while
without one, raise `IdleTimeout`.

When `Host` is set, `StartServer` refuses to start if a server already answers
there. Use `Connect` for that one instead.

The server reads the same config as the `crush` command: your global
`crushrc` or `crush.json`, and the project's config when you open a workspace.

## Connecting to a running server

`sdk.Connect` joins a server that is already running. With an empty host, it
connects to the one the `crush` CLI uses in
[client/server mode](/server), so you see the same sessions as your TUI:

```go
client, err := sdk.Connect(ctx, "")
```

You can also name a host, in the same form `crush server --host` takes:

```go
client, err := sdk.Connect(ctx, "unix:///tmp/crush.sock")
client, err := sdk.Connect(ctx, "http://127.0.0.1:8080")
```

`Connect` checks that the server answers. On Unix sockets and named pipes it
also refuses a server that runs as another user, since your prompts and
environment would go to it. TCP has no such check, so only use it on machines
you trust.

`client.Close` on a connected client leaves the server running.

`client.Host` returns the server's address. Hand it to `crush --host` to open
the TUI on the same server as your program.

## Workspaces

Everything happens in a workspace, a project directory the server hosts:

```go
ws, err := client.OpenWorkspace(ctx, "/path/to/project", sdk.WorkspaceOptions{
	PermissionMode: sdk.PermissionModeNormal,
	Env:            []string{"GITHUB_TOKEN=" + token},
})
if err != nil {
	return err
}
defer ws.Close()
```

| Option           | What it does                                                                                                       |
| ---------------- | ------------------------------------------------------------------------------------------------------------------ |
| `PermissionMode` | How tool requests are handled. Empty means the project's default. See [Permissions](/configuration/permissions). |
| `DataDir`        | Where the workspace keeps its database. Defaults to `.crush` in the project.                                      |
| `Env`            | Extra environment variables for the agent's tools and providers.                                                 |
| `Debug`          | Turns on debug logging for the workspace.                                                                         |
| `Interactive`    | Gives the agent tools that need a person, like asking questions. Leave it off unless you answer them.             |

If the server already hosts the project, for your program or for a TUI, you
join that workspace and the options it was opened with stay in place.

The permission modes are:

- `sdk.PermissionModeNormal` asks before every action that is not known to be
  safe.
- `sdk.PermissionModeYolo` never asks. It allows ordinary actions and blocks
  dangerous commands.
- `sdk.PermissionModeSysadmin` never asks and blocks nothing.

`ws.Close` releases your hold on the workspace. Closing the client closes all
its workspaces for you.

`ws.Info` returns the workspace's ID, path and permission mode, and
`ws.Config` decodes its resolved config into a struct of yours:

```go
var cfg struct {
	Permissions struct {
		AllowedTools []string `json:"allowed_tools"`
	} `json:"permissions"`
}
err := ws.Config(ctx, &cfg)
```

### Following someone else's workspace

An editor that runs the Crush TUI in a pane wants to follow the TUI's workspace,
not open one of its own. `client.Workspaces` lists what the server hosts, and
`client.AttachWorkspace` follows one by its ID:

```go
list, err := client.Workspaces(ctx)
if err != nil {
	return err
}
for _, info := range list {
	if info.Path == projectDir {
		ws, err := client.AttachWorkspace(ctx, info.ID)
		// ...
	}
}
```

An attached workspace works like an opened one, but it never creates the
workspace and doesn't keep it open. When the TUI closes it, its event stream
stops and calls fail with `sdk.ErrNotFound`.

## Sessions

```go
sess, err := ws.NewSession(ctx, "Refactor")   // An empty title is filled in after the first prompt.
sessions, err := ws.Sessions(ctx)             // Most recently updated first.
sess, err = ws.Session(ctx, id)
messages, err := ws.Messages(ctx, sess.ID)    // Oldest first.
err = ws.DeleteSession(ctx, sess.ID)
```

A `Message` is made of parts: `TextPart`, `ReasoningPart`, `ToolCallPart`,
`ToolResultPart` and `FinishPart`. `message.Text()` gives you just the visible
text.
