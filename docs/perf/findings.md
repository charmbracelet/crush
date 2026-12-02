# Crush performance investigation

Read-only investigation. Findings appended by step. Every claim is backed by
`file:line` or a measured number; otherwise marked **unverified**.

Environment: Termux/Android, linux/arm64, `CGO_ENABLED=0`.

---

## Step 1 — Map: startup call order

Entry: `main.go:17` -> `cmd.Execute()` (`internal/cmd/root.go` `RunE`
`internal/cmd/root.go:145`).

`setupWorkspaceWithProgressBar` (`internal/cmd/root.go:414`)
-> `setupWorkspace` (`internal/cmd/root.go:433`)
-> `setupLocalWorkspace` (`internal/cmd/root.go:461`).

Blocking order inside `setupLocalWorkspace`:

1. `promptOverrides` — CLI flags (`internal/cmd/root.go:468`).
2. `loadLocalConfig` -> `config.Init` — read/merge config + shellconfig
   (`internal/cmd/root.go:402`, `:473`).
3. `os.MkdirAll` data dir + write `.gitignore` (`internal/cmd/root.go:492`).
4. `projects.Register` (`internal/cmd/root.go:501`).
5. `db.Connect` — open SQLite, run migrations (`internal/cmd/root.go:510`).
6. `crushlog.Setup` (`internal/cmd/root.go:515`).
7. **`skills.DiscoverFromConfig`** — blocking, synchronous
   (`internal/cmd/root.go:522` -> `internal/skills/manager.go:173`).
8. `skills.NewManager` (`internal/cmd/root.go:524`).
9. `app.New` (`internal/cmd/root.go:530`), which internally:
   - build DB services, hooks, permission, LSP manager (`internal/app/app.go:119`).
   - `setupEvents` (`internal/app/app.go:169`).
   - `Pinentry.Start` (`internal/app/app.go:176`).
   - `pinentry.StartIntegration` + `sshaskpass.StartIntegration`
     (`internal/app/app.go:184`, `:199`).
   - `clipboard.Init` (`internal/app/app.go:207`).
   - `go app.checkForUpdates` — async (`internal/app/app.go:213`).
   - `mcp.ArmInit()` (`internal/app/app.go:218`).
   - DB queries `MCPServersEnabled` / `MCPDisabledServers`
     (`internal/app/app.go:224`, `:233`).
   - `mcp.Acquire()` then **`go mcp.Initialize(...)`** — async
     (`internal/app/app.go:239-241`).
   - `herdr.Init` + `BridgeLocal` (`internal/app/app.go:244`).
   - `InitCoderAgent` — blocking (`internal/app/app.go:266` ->
     `:903`/`:909`). Builds coordinator -> `NewCoordinator`
     (`internal/agent/coordinator.go:249`), including two `buildAgent`
     calls (`:302`, `:321`) that spawn ready goroutines for system-prompt
     build and tool build (`internal/agent/coordinator.go:1057-1074`).
   - `go app.refreshCatalogs` — async network (catwalk 30s timeout)
     (`internal/app/app.go:273`, `internal/config/refresh.go:14`).
   - `go app.LSPManager.TrackConfigured` — async (`internal/app/app.go:287`).
10. `workspace.NewAppWorkspace`, return (`internal/cmd/root.go:537`).

MCP init code: `internal/agent/tools/mcp/init.go` (`Initialize` at
`internal/agent/tools/mcp/init.go:385`; `goInitClient` at `:791` runs one
goroutine per server; `wg.Wait()` at `:411`).
Skills code: `internal/skills/*.go`.

---

## Step 2 — Classify each startup task

| Task | file:line | blocking/async | sequential/concurrent | has timeout? |
|---|---|---|---|---|
| Config load (`config.Init`) | `internal/cmd/root.go:402` | blocking | sequential | no explicit timeout (unverified) |
| projects.Register | `internal/cmd/root.go:501` | blocking | sequential | no |
| db.Connect + migrations | `internal/cmd/root.go:510` | blocking | sequential | no |
| **Skills discovery** | `internal/cmd/root.go:522`, `internal/skills/manager.go:173`, `internal/skills/skills.go:222` | blocking | sequential over paths; `fastwalk` concurrent within a path | no |
| Skills builtin walk | `internal/skills/embed.go:35` | blocking | sequential | no |
| `app.New` service wiring | `internal/app/app.go:119` | blocking | sequential | no |
| pinentry/sshaskpass integration | `internal/app/app.go:184`, `:199` | blocking | sequential | no |
| clipboard.Init | `internal/app/app.go:207` | blocking | sequential | no |
| update check | `internal/app/app.go:213` | async (`go`) | concurrent | **unverified** |
| MCP forceStart/disabled DB reads | `internal/app/app.go:224`, `:233` | blocking | sequential | no |
| **MCP initialize** | `internal/app/app.go:241` -> `internal/agent/tools/mcp/init.go` `Initialize` | async from UI (`go`) | **concurrent per server** (`goInitClient`), `wg.Wait` joins them | per-server `mcpTimeout` = 10s default / 30s OAuth (`internal/agent/tools/mcp/init.go` `mcpTimeout`) |
| Coordinator build (`InitCoderAgent`) | `internal/app/app.go:266`, `internal/agent/coordinator.go:249` | blocking (constructor) | sequential for coder+plan; ready goroutines concurrent | no |
| System prompt build | `internal/agent/coordinator.go:1057` | async ready-goroutine, awaited at `coordinator.go:398` | concurrent with tool build | no; runs git status/context reads |
| Tool list build | `internal/agent/coordinator.go:1066`, `:1135` | async ready-goroutine, awaited at `:398` | concurrent with prompt | no |
| Catalog refresh (network) | `internal/app/app.go:273`, `internal/config/refresh.go:18` | async (`go`) | concurrent (two wg.Go) | 30s (`catalogRefreshTimeout`) |
| LSP TrackConfigured | `internal/app/app.go:287` | async (`go`) | concurrent | **unverified** |
| First-run MCP wait (non-interactive only) | `internal/agent/coordinator.go:419` | blocking | sequential | 10s `InitWaitBudget` |

Interactive runs do NOT wait for MCP init (`internal/agent/coordinator.go:402-418`).
Non-interactive runs wait up to `mcp.InitWaitBudget` = 10s
(`internal/agent/tools/mcp/init.go` `InitWaitBudget`, used at
`internal/agent/coordinator.go:419`).

---

## Step 3 — Measurements

Device: Termux/Android arm64. Built with
`env -u LD_PRELOAD go build -o .../crush .` (LD_PRELOAD must be unset; the
Termux `libresolvefix.so` preload breaks the Go toolchain). Build itself:
1m12s. Binary size 154,820,168 bytes (~148 MiB).

### Process / startup baseline

Measured with `date +%s%N` around the built binary:

| command | time | note |
|---|---|---|
| `crush --version` | 484 ms | floor: ELF page-in of 148 MiB binary |
| `crush --help` | 604–722 ms | cobra help, does not load config |
| `crush dirs` | 456–1438 ms | loads config, no network |
| `crush models` | 1260 ms | loads full config + provider catalog |

`--help` never enters `RunE`, so the 600 ms is pure process start. The 148 MiB
binary is a fixed per-invocation cost on this device.

### Config load (`config.Init`)

Measured with a temporary test in a scratch worktree
(`internal/config/perf_measure_test.go`), fresh data dir each iteration:

| scenario | time |
|---|---|
| first call, provider cache miss, auto-update on (network fetch) | **1.51 s** |
| first call, `CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1` (embedded catalog) | **173 ms** |
| subsequent calls in same process | 3–11 ms |

`config.Init` is blocking at `internal/cmd/root.go:473`. On a cold cache it
fetches provider catalogs over the network (30 s cap,
`internal/config/syncer.go` + `catalogRefreshTimeout`). Warm cache/embedded
parse is ~170 ms. (Verification detail: subsequent calls reuse a process
`sync.Once`/syncer, so 3 ms is not achievable on the first call.)

### Skills discovery

Measured with a temporary test in the scratch worktree
(`internal/skills/perf_measure_test.go`), 8 real skill paths for this repo
(4 global defaults + 4 project dirs incl. git-root), 5 skills found:

| case | time |
|---|---|
| `DiscoverFromConfig` (builtin + 8 paths) | 2.65–3.95 ms (one 10.4 ms outlier) |
| `DiscoverBuiltinWithStates` alone | ~0.99–1.15 ms |

**Skills discovery is not a startup bottleneck.** It is blocking
(`internal/cmd/root.go:522`) but ~3 ms. Note it is re-run again inside
`prompt.Build` via `prompt.go:250-288` (redundant but ~3 ms).
`fastwalk` follows symlinks and is concurrent within a path
(`internal/skills/skills.go:239-243`).

### First-response / prompt assembly

`readyWg` (`internal/agent/coordinator.go:398`) joins the system-prompt and
tool-build goroutines before the first turn. Prompt build shells out to git on
every build (`internal/agent/prompt/prompt.go:312-359`):

| operation | time |
|---|---|
| `git status --short \| head -20` | 234 ms |
| `git log --oneline -n 3` | 108 ms |
| `git rev-parse --abbrev-ref HEAD` (proxy; internal uses file read) | 96 ms |

So first-response prompt assembly adds ~340 ms of git subprocess time on this
repo, plus reading context files (`AGENTS.md` = 10,976 bytes here) and
re-running skill discovery. The coder prompt template is 20,566 bytes
(`internal/agent/templates/coder.md.tpl`).

### Tool schema payload (sent every request)

Measured with a temporary worktree test marshaling `Info()` for the
config-independent builtin tools:

| tool | Info JSON bytes |
|---|---|
| glob | 426 |
| grep | 743 |
| read | 525 |
| write | 414 |
| edit | 734 |
| **5-tool total** | **2,842** |

Not measurable without full dependency wiring: shell (its `.md.tpl` is
8,250 B), question (1,464 B), subagent, and the two MCP-resource tools.
Embedded description files total 10,914 B (`.md` + `.md.tpl`). Rough estimate:
builtin tool payload = descriptions ~11 KB + schemas ~3–5 KB ≈ 14–16 KB
(~4k tokens) per request, before any MCP tools. **Token count is an estimate,
not a measured tokenizer count.**

`buildTools` (`internal/agent/coordinator.go:1135-1235`) attaches every
allowed tool every run; `updateAgentModels` re-runs `buildTools` on *every*
turn (`internal/agent/coordinator.go:1748-1765`), and the same build already
ran in the startup ready-goroutine — duplicated work (cheap, but redundant).

### MCP connect time

No MCP servers are configured in this checkout (`crush.json` has no `mcp`
key; no user `crushrc`/`crush.json` found), so per-server connect time could
not be measured here — **unverified**. Verified from code: servers connect
concurrently, one goroutine per server (`internal/agent/tools/mcp/init.go`
`goInitClient`, `wg.Wait()` in `Initialize`); default timeout is 10 s, 30 s
for OAuth (`mcpTimeout` in `internal/agent/tools/mcp/init.go`).

---

## Step 4 — Compare with opencode (`git clone --depth 1`, HEAD)

Cloned to `/data/data/com.termux/files/usr/tmp/opencode/oc`. One-line
differences for the three areas:

**Startup**
- Crush: config load + skill discovery + coordinator construction are all
  synchronous before the TUI; provider catalog may hit the network
  synchronously on a cold cache (measured 1.51 s).
- opencode: config is an Effect service; MCP tool registration is
  `Effect.forkScoped` (background) and skill scanning is watcher-driven
  (`packages/core/src/tool/mcp.ts` initial registration forked;
  `packages/core/src/config/plugin/skill.ts` watch pipeline). Eager vs
  lazy-ish; opencode offloads more to scoped fibers.

**MCP**
- Crush: single per-server timeout (`10 s` default / `30 s` OAuth),
  tool+prompt listing done serially inside `connectAndRegister`
  (`internal/agent/tools/mcp/init.go`), no separate catalog timeout, no
  heartbeat, no retry-after-connect.
- opencode: three independent timeouts — startup 30 s, catalog 30 s,
  execution 12 h (`packages/core/src/mcp/client.ts:66-69`); retries bounded
  by a startup deadline (`client.ts:573-574`); heartbeat/silence detection on
  event streams (`client.ts:746-753`); tool catalog reload debounced 100 ms
  and reconciled without blocking (`packages/core/src/tool/mcp.ts`).

**Skills**
- Crush: eager scan of all paths at startup (`internal/cmd/root.go:522`) and
  again in `prompt.Build`; SKILL.md content read eagerly in `Parse`
  (`internal/skills/skills.go:151`); `fastwalk` Follow + concurrent.
- opencode: lazy skill content (`Content = string | Effect.Effect<...>`,
  "loaded the first time it's needed", `packages/core/src/skill.ts`); scan
  depth capped at 6 with ignore globs (`skill-scan.ts:6,9`); file watcher
  with 100 ms debounce instead of re-scanning on each build.

---

## Step 5 — Model-specific check (DeepSeek V4.1 Flash)

Provider data: `internal/agent/hyper/provider.json`. `deepseek-v4.1-flash-1017`
(pricing input 0.33 / output 1.31 / cache_hit 0.03 per 1M).

| aspect | finding | evidence |
|---|---|---|
| base URL | Hyper: `https://hyper.charm.land/api/v1/fantasy` + `/v1`; forces chat-completions wire | `internal/agent/hyper/provider.json:5`, `internal/agent/coordinator.go:1614-1621` |
| wire/streaming | `TypeCompletions` via `buildOpenaiCompatProvider`; streaming is fantasy default | `internal/agent/coordinator.go:1612-1623` |
| reasoning | `thinking` toggled in `extraBody`; `enabled` when `Think` or effort set | `internal/agent/coordinator.go:796-801` |
| default effort | `high` for deepseek-v4.1-flash-1017 | `internal/agent/hyper/provider.json:82-87` |
| max tokens | `default_max_tokens` **262,144** (economy 384,000; prism 131,072) | `internal/agent/hyper/provider.json:72`, `:112` |
| prompt caching | **No explicit cache control for DeepSeek/Hyper.** Cache options are only emitted for anthropic, bedrock, vercel | `internal/agent/agent.go:1711-1724`; last-tool cache marker `agent.go:943-945` |
| cache affinity | sends `x-session-id` / `x-session-affinity` headers | `internal/agent/agent.go:1728-1739` |
| request timeout | default 2 min; first-token wait ≥5 min; inactivity-based for streams | `internal/config/config.go:586-600`, `internal/agent/request_guard.go:78-113` |
| retries | fantasy retry with `OnRetry` logging; auth refresh then one retry | `internal/agent/agent.go:1160-1168`, `internal/agent/coordinator.go:1811-1898` |
| strict adjacency | tool results re-emitted right after their tool call because Kimi/DeepSeek reject interleaving | `internal/agent/agent.go:1780-1790` |
| tool_stream | enabled only for ZAI, not DeepSeek | `internal/agent/coordinator.go:1646` |

Latency/token concerns for this model (evidence-backed):
1. **No explicit prompt-cache breakpoints for DeepSeek/Hyper**
   (`agent.go:1711`). It relies on the provider's automatic prefix cache
   (cache_hit pricing exists). Any change at the start of the system prompt
   (MCP instructions appended at `agent.go:934-939` once servers connect;
   skill toggle rebuild at `coordinator.go:966-993`) invalidates the prefix
   for the next request.
2. **Huge max output budget** 262,144 tokens (`provider.json:72`). Does not
   add latency by itself, but a runaway generation is expensive; the request
   timeout is inactivity-based, not total-length-based
   (`config.go:520,586`).
3. **Reasoning on by default at `high` effort** (`provider.json:82-87`,
   `coordinator.go:796-801`): first token waits for reasoning; the 5-minute
   first-token allowance (`config.go:586-600`) makes a slow reasoning start
   look like a hang.
4. **All allowed tool schemas sent every request**
   (`coordinator.go:1135-1235`, `:1748-1765`); ~14–16 KB (~4k tokens)
   estimated, duplicated build each turn. Automatic prefix caching absorbs
   this after the first request only if the prefix is stable.

---

## Fixes applied (High-severity rows 1 and 2)

### Fix 1 — provider catalog is cache-first and never blocks startup

Changed `syncer.Get` in `internal/config/syncer.go` to serve the cache when
usable, otherwise the embedded catalog, and to never touch the network. When
auto-update is on it marks the value stale (`s.stale = s.autoupdate`) so the
existing async `RefreshCatalogs` → `Revalidate` path fetches the newer catalog
off the startup path. `Revalidate` (and `Refetch`) are unchanged and still do
the network work; `RefreshCatalogs` is already spawned with `go` at
`internal/app/app.go:273` with `catalogRefreshTimeout` (30 s).

Before (`Get` fetched synchronously on a cold cache):

```go
if s.loadLocal() || !s.autoupdate {
    s.stale = s.autoupdate
    return s.value, s.err
}
v, raw, err := s.fetchFrom(ctx, s.fetch, s.embedded(), "")
...
```

After (`Get` never fetches):

```go
s.loaded = true
s.loadLocal()
s.stale = s.autoupdate
return s.value, s.err
```

Measured cold `config.Init` with a fresh data dir after the fix (temporary test,
three separate processes):

| scenario | before | after |
|---|---|---|
| first `config.Init`, cold cache | **1.51 s** (network fetch) | **40.8–50.7 ms** |

Behavior change: a cold cache now returns the embedded catalog immediately and
the fresh catalog arrives via the existing background refresh. The embedded
copy is always a valid catalog, so no caller loses providers; the only
observable difference is that a brand-new provider may appear one background
refresh later. `crush models` and other one-shot commands that never call
`RefreshCatalogs` will show the embedded catalog for that invocation, which is
the intended latency trade-off.

Tests updated to the new contract (fetch now happens in `Revalidate`, so cold
tests assert embedded-first, then revalidate, then fetched):

- `internal/config/catwalk_test.go`
- `internal/config/hyper_test.go`
- `internal/config/provider_empty_test.go`
- `internal/config/provider_test.go`
- `internal/config/refresh_test.go`

Full package suite: `env -u LD_PRELOAD go test ./internal/config -count=1` →
`ok`.

### Fix 2 — strip and trim the dev build

`Taskfile.yaml` `build` and `install` now pass `-trimpath` and
`-ldflags="-s -w"` (plus the version stamp when `VERSION` is set). Releases
already did this via `.goreleaser.yml:80-83`; the dev/install path did not.

Measured on linux/arm64, same source tree, `CGO_ENABLED=0`:

| build | size | delta |
|---|---|---|
| unstripped (`go build .`) | 154,819,368 B (~147.7 MiB) | — |
| stripped (`go build -trimpath -ldflags="-s -w"`) | **112,977,392 B (~107.7 MiB)** | **−41,841,776 B (−27.0%)** |

This removes ~40 MiB of DWARF/symbol data from the file the process maps at
startup, directly reducing the page-in cost measured in Step 3 (148 MiB binary
→ 484 ms `--version`). Wall-clock re-measurement of `--version`/`--help` on this
device was too noisy to attribute reliably (the host was CPU-throttled and
under memory pressure from concurrent Go builds; runs ranged from ~200 ms to
tens of seconds), so the size reduction is the dependable result here. Verify
cold-start latency on an idle device with a cache drop, e.g.
`hyperfine --warmup 0 './crush --version'`.

Sanity: `env -u LD_PRELOAD go build -trimpath -ldflags="-s -w" .` succeeds.

### Fix 3 — stop rebuilding unused prompt data on every build

The system prompt is rebuilt per agent construction and again after a skill
toggle. Three expensive inputs were produced unconditionally for every
template, even though only the coder template renders them:

- context files (`loadContextFiles`, reads `AGENTS.md` etc.),
- skill discovery (`DiscoverBuiltin` + a filesystem walk of `SkillsPaths`),
- git status/log (`git status --short`, `git log --oneline -n 3`).

`task.md.tpl` and `plan.md.tpl` never reference `.GitStatus`,
`.ContextFiles`, `.GlobalContextFiles`, or `.AvailSkillXML`; `plan.md.tpl`
only uses `.ToolNames`. Changes in `internal/agent/prompt/prompt.go`:

- `NewPrompt` inspects the template text once and sets `needsContextFiles`,
  `needsSkills`, and `needsGitStatus`. `promptData` only produces the fields
  that are actually rendered. `IsGitRepo` (a single `os.Stat`) is still
  always computed because the task/coder templates use it.
- `WithSkills` lets the coordinator pass its already-discovered, deduplicated
  skill list (`c.allSkills` from `internal/skills.Manager`) instead of walking
  the filesystem again. `internal/agent/prompts.go` `newPrompt` now supplies
  it. Config `DisabledSkills` and repository toggle overrides are still
  applied inside `Build`, so filtering behavior is unchanged.
- `getGitStatus` now runs `git status --short` and `git log --oneline -n 3`
  concurrently via `exec.CommandContext`, with no shell and no `head` pipe
  (the 20-line cap is applied in Go). Branch lookup was already a file read.

Measured in-process on this repo, alternating the old shell-based path and the
new path (7 samples each, same process, `git` warm):

| operation | old (shell, serial) | new (direct, concurrent) |
|---|---|---|
| coder prompt git block, median | 160.6 ms | **117.7 ms** |
| coder prompt git block, range | 92–348 ms | 59–191 ms |

The timing host is noisy, so the median (~27% lower) is the useful signal, not
individual samples. The larger structural win is for the `task` and `plan`
agents: they now skip the git block, context-file reads, and skill scan
entirely (previously all three ran on every subagent build). Skill discovery
(~3 ms per build, measured in Step 3) is also no longer repeated for any
template when the coordinator supplies its snapshot.

Tests: `env -u LD_PRELOAD go test ./internal/agent/prompt -count=1` → `ok`
(includes `TestGetGitStatus*` and a new `TestNewPromptDetectsNeededFields`);
`env -u LD_PRELOAD go build ./...` → exit 0. `go vet` on the touched packages
is clean. The broader `./internal/agent` suite could not run here because
`testEnv` hardcodes `/tmp/crush-test`, which is not writable in this Termux
sandbox (`mkdir /tmp/crush-test: permission denied`) — unrelated to these
changes.



