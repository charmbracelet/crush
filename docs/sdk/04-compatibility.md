---
title: Compatibility
summary: How SDK versions line up with Crush, and what happens when they don't.
description: SDK release tags, using an SDK with an older or newer Crush server, features that are skipped on servers without them, and the errors the SDK returns.
tags: SDK, versions, compatibility, errors
---

## Versions

The SDK is released with Crush. Crush `vX.Y.Z` and SDK `sdk/vX.Y.Z` come from
the same commit, and CI tests the SDK against the server beside it.
Use the SDK version that matches your `crush`:

```bash
crush --version            # crush version v1.0.0
go get charm.land/crush/sdk@v1.0.0
```

With `StartServer` you choose the binary, so you can keep the two in step. With
`Connect` you get whatever server is running. `client.Version` tells you which
one that is.

## Older and newer servers

You don't have to match versions exactly. The SDK is built to keep working
when the server is older or newer than it:

- **Features the server doesn't have are skipped.** If a server predates a
  feature, the SDK leaves it out instead of failing. Your program keeps going,
  and the SDK logs it at debug level through `log/slog`. After that the client
  doesn't send the call again until a workspace reconnects, maybe to a newer
  server. This applies to
  `ViewSession`, `SetHostContext`, `AddNote`, `SetTheme`, `AutoApprove`, and to
  letting the server know the client is gone on `Close`.
- **Permission requests go back as they came.** `AnswerPermission` returns the
  request exactly as the server sent it, including fields a newer server added.
- **Things the SDK doesn't know are passed through.** Events from a newer
  server arrive as `UnknownEvent`, and message parts the SDK doesn't model, such
  as images, as `UnknownPart`.
- **Runs are matched either way.** Older servers don't echo run IDs, so the SDK
  matches a run's end by its session there.

To see what was skipped, turn on debug logging:

```go
slog.SetLogLoggerLevel(slog.LevelDebug)
```

You can also check for it yourself: a call the server doesn't support returns
an error that matches `sdk.ErrUnsupported`, which the SDK only does for calls
it can't skip.

## Errors

Errors from the server come back as `*sdk.APIError`, with the HTTP status and
the server's message. Match the common cases with `errors.Is`:

| Error                  | Meaning                                                                  |
| ---------------------- | ------------------------------------------------------------------------ |
| `sdk.ErrNotFound`      | The workspace is gone from the server.                                   |
| `sdk.ErrUnsupported`   | The server doesn't support this call.                                   |
| `sdk.ErrAgentNotReady` | The agent couldn't start, usually because no provider is set up.       |
| `sdk.ErrRunCancelled`  | The run was cancelled before it finished.                               |
| `sdk.ErrStreamClosed`  | The connection dropped before the run finished. The run may still go on. |
| `sdk.ErrClosed`        | You used a client or workspace after closing it.                         |

```go
reply, err := ws.Prompt(ctx, sess.ID, prompt)
switch {
case errors.Is(err, sdk.ErrAgentNotReady):
	// Ask the user to set up a provider.
case errors.Is(err, sdk.ErrRunCancelled):
	// Someone stopped the run.
case err != nil:
	return err
}
```
