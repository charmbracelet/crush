# kernel

Public embedding surface over Crush's internal backend for a headless
control plane. It keeps the workspace lifecycle, ordered event sink,
prompt observers, and agent operations in one process without the TUI or
HTTP server.

The fork adds three hooks used by this package:

- `permission.PromptObserver` can be extended with `permission.AddPromptObserver`.
- `question.Observer` mirrors pending/resolved question batches.
- `backend.Backend.SetEventSink` receives ordered `SequencedEvent`s from the
  workspace event sequencer.

Typical use:

```go
k, err := kernel.New(ctx, kernel.Options{DataDir: dataDir})
k.SetPromptObserver(observer)
wsID, err := k.EnsureWorkspace(ctx, repoPath)
sessID, err := k.CreateSession(ctx, wsID, "title")
events, err := k.SubscribeEvents(ctx, wsID)
err = k.SubmitRun(ctx, wsID, sessID, "task-1", prompt)
```

`bs-coding-agent` (the separate control-plane project) embeds this package.
