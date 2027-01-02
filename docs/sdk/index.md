---
title: Go SDK
summary: Drive Crush from Go programs, or embed it in your own application.
description: Install the charm.land/crush/sdk module, pick the SDK version that matches your crush, start or connect to a server, and send a first prompt.
tags: SDK, Go, embedding, client/server
---

The Go SDK lets your program use Crush the way the TUI does. It talks to a
Crush server over the [server API](/server/api), so you get the same agent,
tools, sessions, LSPs and MCP servers, without importing any of Crush itself.

Use it to:

- embed Crush in an application, such as an editor or a desktop app,
- script the agent from Go, for example in a CI job or a bot,
- build your own front end for sessions the TUI also has open.

## Installing

```bash
go get charm.land/crush/sdk@v1.0.0
```

The SDK needs Go 1.26 or later. Its only dependencies are `golang.org/x/sys`
and, on Windows, `github.com/Microsoft/go-winio`.

### Picking a version

Every Crush release `vX.Y.Z` comes with an SDK release tagged `sdk/vX.Y.Z` on
the same commit. In `go get` and `go.mod` you write it without the prefix:

```bash
# For crush v1.0.0
go get charm.land/crush/sdk@v1.0.0
```

Use the SDK version that matches the `crush` you talk to. A different version
mostly works too (see [Compatibility](/sdk/compatibility)), but only the
matching one is tested against that server.

## A first prompt

This starts a private Crush server, opens a project, and asks the agent a
question:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"charm.land/crush/sdk"
)

func main() {
	ctx := context.Background()

	client, err := sdk.StartServer(ctx, sdk.ServerOptions{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	ws, err := client.OpenWorkspace(ctx, ".", sdk.WorkspaceOptions{
		// Allow ordinary actions without asking, and block dangerous ones.
		PermissionMode: sdk.PermissionModeYolo,
	})
	if err != nil {
		log.Fatal(err)
	}

	sess, err := ws.NewSession(ctx, "")
	if err != nil {
		log.Fatal(err)
	}

	reply, err := ws.Prompt(ctx, sess.ID, "What does this project do?")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply)
}
```

`StartServer` runs `crush server` from your `PATH`, so Crush needs to be
installed, with a provider set up. `client.Close` stops the server again.

## How it fits together

- A **client** is your connection to a server. Get one with `sdk.StartServer`
  or `sdk.Connect`. See [Servers](/sdk/servers).
- A **workspace** is a project directory the server hosts. Several clients,
  including the TUI, can share one.
- A **session** is one conversation with the agent. A workspace has many.
- A **run** is the agent's whole turn in reply to one prompt, with all its tool
  calls. It ends with a `RunCompleteEvent`.

`Prompt` sends a prompt and waits for the run to end. To show the agent's work
as it happens, or to answer its permission requests and questions, read the
workspace's events. See [Events and prompts](/sdk/events).

The full Go reference lives on
[pkg.go.dev](https://pkg.go.dev/charm.land/crush/sdk).
