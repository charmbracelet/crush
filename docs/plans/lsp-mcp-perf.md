# LSP/MCP lifecycle and per-workspace scoping

Status: **Implemented** on branch `perf/lsp-mcp-lifecycle` (commits `9d4602ab`,
`b9ddd754`, `86480b23`), with the remaining items listed in
[Backlog](#backlog).

This plan covers the LSP/MCP lifecycle work that followed the investigation in
[`docs/perf/findings.md`](../perf/findings.md). The investigation quantified
startup and prompt-assembly costs; the user also reported that LSPs/MCPs
"seem to load an instance each client/session". That report was checked and
the actual behavior is **per workspace**, not per session: workspaces dedupe
by resolved path and share an `app.App`/LSP manager at the same path, while
different directories get separate managers. MCP sessions/states/tools/broker
are process-global with refcounting.

## Goal

1. Remove the obvious repeated work in the LSP request path: every read/edit/
   write iterated the entire ~365-server powernap catalog.
2. Stop MCP servers from being torn down and restarted when a second workspace
   opens, and stop later workspaces' `WaitForInit` from returning on a stale
   process-wide one-shot gate.
3. Scope MCP tools and configuration writes to the workspace that owns them,
   without breaking servers shared by other workspaces.

## Decisions

### LSP: index candidates, reuse cached defaults

- `internal/lsp/candidates.go` builds a `candidateIndex` from the manager's
  configured servers: suffix/kind maps plus an `always` list for servers with
  no declared file types. `Manager.Start` iterates
  `idx.forFile(path)` instead of `manager.GetServers()`.
- `forFile` is deliberately a **superset** of `handles`: it adds every
  dot-delimited suffix of the base name and the detected language kind, so a
  false positive only costs one extra `startServer` check while a false
  negative would skip a valid server.
- `config.CloneLSPDefaults()` (`internal/config/load.go`) clones the cached
  embedded catalog (`sync.Once` + `LoadDefaults`) instead of parsing
  `lsps.json` again for every `NewManager`. Server configs are shallow-copied
  because the clone only reads them after construction.

### MCP: idempotent init and a per-round gate

- `Initialize` calls `beginInit()`/`endInit()` instead of relying on a
  process-global `sync.Once`. `initInFlight` counts active passes; `initDone`
  is closed when the count reaches zero and reopened for the next round, so
  a second workspace's waiters block on its own initialization.
- `hasReusableSession` adopts a connected session whose config and channel
  opt-in match (or a starting attempt with a matching `PendingConfig`) instead
  of tearing it down. A config change still forces a reconnect.
- `WaitForInit` copies the gate channel under `initMu`; `ArmInit` only reopens
  an already-closed gate so an in-flight round keeps its channel.

### MCP scoping: filter tools, union config for reconciliation

- `GetMCPTools` (`internal/agent/tools/mcp-tools.go`) only exposes tools for
  servers declared in the calling workspace's config, so another workspace's
  tools do not leak into the tool palette.
- `reconcile(current, desired, running)` uses `desired` — the union of every
  hosted workspace's MCP config — to decide removals and disables. `current`
  (the triggering workspace's config) still decides what to start/restart.
  This keeps a shared server alive when one workspace drops or disables it.
- When the same name is declared enabled in one workspace and disabled in
  another, enabled wins in the union.
- `Backend.mcpConfigUnion()` computes the union; `Backend.publishConfigChanged`
  passes it to `mcptools.Reinitialize`. `Reinitialize` stores the latest
  `(cfg, desired)` under `reinitMu` so a write arriving mid-run replaces the
  pending args and the single-flight loop reconciles against the newest state.
- `ReloadConfig` now publishes after **all** workspaces have reloaded, so the
  union reflects a complete set of configs rather than a half-reloaded one.
- This is deliberately pragmatic scoping, not full isolation: sessions stay
  process-global keyed by server name. See [Backlog](#backlog).

## Files changed

- `internal/lsp/candidates.go`, `internal/lsp/candidates_test.go` (new)
- `internal/lsp/manager.go`
- `internal/config/load.go` (`CloneLSPDefaults`)
- `internal/agent/tools/mcp/init.go`
- `internal/agent/tools/mcp/reuse_test.go` (new)
- `internal/agent/tools/mcp/lifecycle.go`, `internal/agent/tools/mcp/init_test.go`
- `internal/agent/tools/mcp-tools.go`
- `internal/backend/config.go`, `internal/backend/config_test.go`
- `internal/backend/mcp_teardown_test.go`

## Verification

- `go build ./...` passes.
- `go vet` clean for `internal/lsp`, `internal/config`,
  `internal/agent/tools/...`, `internal/backend`, `internal/app`.
- `go test -count=1` passes for `internal/lsp/...`, `internal/config`,
  `internal/agent/tools/...`, `internal/backend/...`, `internal/app`.
- New tests cover candidate indexing (including superset-of-`handles`), init
  gate re-arm, session reuse/config mismatch, union reconciliation cases
  (kept-by-another-workspace, disable skipped when wanted elsewhere, disabled
  everywhere), and `mcpConfigUnion` enabled-wins behavior.
- `TestTeardown_KeepsOtherWorkspacesMCP` now asserts session reuse rather than
  restart, matching the idempotent-init contract.
- Not runnable in this environment: `-race` (unsupported on android/arm64)
  and the full `internal/agent` suite (`testEnv` hardcodes `/tmp/crush-test`,
  which is not writable in the Termux sandbox). Both are unrelated to the
  changes but need a normal CI runner.

## Backlog

1. **~~Full MCP session isolation.~~ Done** (`86480b23`): registry keys are
   workspace-scoped and sessions are shared only when the effective config is
   identical. Follow-ups: decide whether `GetState`/`GetTools` name-only
   lookups should be removed once all callers pass a workspace, and whether
   the `sessionMus` map should be pruned to avoid one mutex per session key
   living for the process lifetime.
2. **Measure the speedup.** Add a benchmark for candidate indexing versus
   iterating the whole catalog, and (with a real MCP server) an init-reuse
   timing check. The current claims are structural, not measured.
3. **Compute the MCP union once in `ReloadConfig`.** It currently calls
   `publishConfigChanged` per reloaded workspace, which recomputes the union
   and spawns N goroutines each time. Single-flight coalesces the reconciles
   but the duplicate scans/events remain.
4. **CI/race parity.** Run `task test:race` and the full suite on a supported
   runner; the concurrency changes (init gate, `reinitCfg`/`reinitDesired`,
   catalog clone) have not been race-tested here.
5. **~~Prompt-cache stability~~ Prefix churn fixed** (agent.go): the
   `<mcp-instructions>` block was built by iterating a map, so its byte order
   changed per request and invalidated the provider's prompt cache for every
   following message, on every provider (not just DeepSeek/Hyper). Servers are
   now sorted by name before their instructions are appended. Explicit
   `cache_control` breakpoints remain limited to Anthropic/Bedrock/Vercel,
   which is correct: OpenAI-compatible providers (Zen, Groq, Hyper, ...) have
   no such API and rely on automatic prefix caching, so a stable prefix is the
   only lever. Remaining: MCP servers connecting mid-session still change the
   prefix once; a longer-lived fix would pin the instructions block.
