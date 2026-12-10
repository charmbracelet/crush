# Rust Execution Supervisor — Design

Status: P0–P1 implemented (stub provider); P2–P5 pending/follow-on.
Approved design (topology/persistence/scope decisions below); supersedes
the Approach-A sketch as amended by the builder check. Implementation
detail lives in the writing-plans follow-up, not here.

Known P1 limitations / follow-ons (honest status):

- Provider-key and refresh-oauth endpoints are not implemented in the
  Rust supervisor yet (they fall through to the 501 fallback).
- Rust config writes are in-memory only: `config/set|remove|model`
  mutate the synced snapshot and are not persisted to a config file.
- Lifecycle timers are deferred to P5: workspace create/detach grace
  periods and idle self-shutdown are not implemented in Rust yet.
- `crush-supervisor` installation is manual for now: no packaging or
  installer ships the binary yet (build it and point
  `CRUSH_SUPERVISOR_BIN` at it).
Design authority: `docs/design/DESIGN.md` (§5 glossary, §9 index) wins on
UI/phase naming; this plan owns execution-supervisor scope and status only.

## Intent and why

Build a Rust execution supervisor **before** any Rust TUI. The strongest
architectural case is reliability, not rendering: 429/backoff handling,
cancellation, background jobs, and agent (subagent/session) lifecycle are
exactly the paths where a hung process, an uncancellable tool call, or a
botched retry costs the user a session. A Rust TUI would re-skin the
product while leaving those weaknesses in Go.

This is a project, not a small change: new binary, new run loop, tool and
provider ports, parity harness. It is developed as a strangler behind the
existing client/server seam so the Go TUI keeps working throughout.

## Goals

- Rust owns the whole execution path behind the existing proto seam
  (Approach A, chosen over B/C below): LLM streaming + retry, tool/shell
  execution, cancellation tree, subagent/session lifecycle, prompt queues.
- Wire compatibility with today's v1 proto (`internal/proto/`,
  `internal/server/endpoints.go`): HTTP over unix socket (and TCP),
  JSON+SSE, so the Go TUI/client and `crush run` work unchanged.
- Reliability semantics ported faithfully from Go, then hardened:
  exactly-once terminal `RunComplete` per run (proto.go:105), lossy
  events never the only terminal signal (backend/agent.go:82-94).
- Parity proven by tests ported from the Go suites (retry tables,
  background-job lifecycle, cancel races, liteprovider error fixtures),
  plus the build-tag/provider matrix discipline already used in-repo.

## Non-goals / anti-goals

- No Rust TUI in this project. The Go Bubble Tea TUI stays the only UI.
- Config loading (`crushrc`/crush.json, Bash-builtin config format),
  OAuth/login flows, LSP host, and MCP host process management are
  **not** reimplemented here. Rust receives resolved config via the
  wire (`proto.Workspace.Config` + live-sync events below) and owns
  prompts via the existing SSE request/response pairs
  (permission/question/pinentry/sshaskpass). Note: with no Go server
  process remaining (Approach A1, decided below), there is no Go
  callback target — every "callback" is a wire event to the client.
- Anti-goal: a supervisor that is "mostly compatible." Wire drift on
  SSE event shapes, retry events, or RunComplete correlation would
  silently hang `crush run` waiters — treated as failure even if chat works.

## Constraints from the current codebase

- **Seam exists and is proven.** `internal/server` speaks HTTP/1.1 over
  unix socket/named pipe/TCP with SSE (`/v1/workspaces/{id}/events`),
  types in `internal/proto/` (`agent.go`, `requests.go`, `proto.go`),
  dispatch fire-and-forget in `internal/backend/agent.go:47`
  (`dispatchRun`/`runAgent`), coordinator interface in
  `internal/agent/coordinator.go:55`. A Rust daemon can replace the
  server half without touching the TUI client (`internal/client/`).
- **Retry policy is Crush-owned and specific** (`internal/agent/retry.go:41`):
  unlimited attempts by default; `Retry-After`/`retry-after-ms` may only
  *shorten* the wait, hard cap 8s (`retry.go:25`, `config.go:539`);
  exponential 2s doubling; 401/`AuthError` never retried here (auth
  refresh owns it); context-overflow never retried (compaction owns it);
  every wait selects on cancel, and a new prompt cuts the wait short
  (`interruptRetryWait`, retry.go:229). Status surfaces as
  `agent_retry` events (`proto/agent.go:15,51`).
- **Cancellation is racy by nature and already hardened in Go:**
  cancel-before-register must not be lost (`agent.go:791,1569`),
  `activeRequests` per session plus pending-cancel marks
  (`agent.go:252,602,2292`), queued prompts fold on cancel/new prompt,
  accept reservation (`BeginAccepted`) separates accepted vs running.
- **Background shells** (`internal/shell/background.go`): singleton
  manager, foreground-to-background detach per tool call, `KillOwned` by
  owner, running ceiling default 50 (`config.go:589`), finished kept
  250 jobs / 8h retention, capped output buffers with spill files,
  kill bounded by timeout (never waits forever on stubborn descendants).
- **Providers:** `internal/agent/liteprovider/` proves the HTTP+SSE
  provider stack ports cleanly (OpenAI, OpenAI-compat, Anthropic,
  Google, Azure, Vercel) and pins the streaming contract (tool calls
  dispatched only on `FinishReasonToolCalls`; single terminal finish
  part with usage; error parts abort). Bedrock is **not** ported there
  either (SigV4/eventstream); this project inherits that gap, not new debt.
- **Tool surface is large:** shell, edit, write, read, grep, glob, search,
  LSP helpers, MCP tools, question/skill (`internal/agent/tools/`).
  Hooks run before permission checks (`hooked_tool.go`); Rust must
  preserve that ordering or call back at exactly that point.
- **Rust toolchain present** (cargo/rustc 1.99.1 on the dev box); no
  Cargo workspace exists yet. CGO stays off for Go; Rust links its own
  stack — combined binary size is a tracked risk (see build-size plan).

## Approaches considered

**A1 — Rust supervisor, full execution reimplementation behind proto
(RECOMMENDED, chosen).** New `crush-supervisor` crate serving the v1
wire API over unix socket; Go client/TUI unchanged; Go server remains
as fallback behind `CRUSH_SUPERVISOR=rust|go` until parity gates pass.
Rust reimplements: run loop, retry, cancellation tree, prompt queue,
subagents, all built-in tools, shell manager, streaming providers
(starting OpenAI-compat + Anthropic, per liteprovider parity fixtures).
Persistence: Rust reads/writes the **same SQLite schema** (rusqlite,
migrations owned by Go `internal/db/migrations/`; Rust must not invent
a parallel schema — settling transcript writes between two processes is
the riskiest seam and is called out for the builder).
Trade-off: largest surface, but the only approach that actually moves
429/cancel/background/lifecycle reliability into Rust.

**A2 — Hybrid callbacks.** Rust owns run loop/retry/cancel/job
supervision but calls back into a Go sidecar for tools and persistence.
Trade-off: faster to first working demo; keeps a Go process on the
critical path for every tool call, reintroduces cross-process blocking
on permission prompts, and leaves the reliability-critical tool/shell
execution in Go — contradicts the stated why. Rejected.

**B — Process babysitter only** (Rust owns shell jobs/subprocesses,
Go keeps LLM loop + retry). Smallest step, but leaves provider
streaming/429 handling — the weakest path — in Go. Rejected by the
priority decision that prompted this design.

**C — Full backend replacement** (Rust takes sessions, persistence,
config, OAuth, LSP/MCP host). Cleanest end state; drags in deferred
work and maximizes blast radius before reliability wins land. Rejected
for this project; may become a follow-on once A1 parity holds.

## Design (A1, strangler phases)

Rust supervisor is a single async binary (tokio) structured to mirror
the Go seams it replaces, so parity tests port 1:1:

1. **Wire/server crate.** HTTP/1.1 over unix socket (+TCP parity),
   routing equivalent to `endpoints.go`, JSON types mirroring
   `internal/proto/` (generated or hand-ported with golden JSON tests),
   SSE event stream with per-client session scoping and backpressure
   (drop-to-close-to-reconnect contract, endpoints.go:156-173).
2. **Run supervisor.** Per-workspace/per-session task tree with
   structured cancellation (`CancellationToken` hierarchy:
   workspace > session > run > step > tool call > shell job), porting
   pending-cancel-before-register, accepted-run reservation, prompt
   queue folding, and busy/queued probes. Exactly one terminal
   `RunComplete{run_id,session_id,error,cancelled}` per top-level run,
   published must-deliver even when the run fails before starting.
3. **Retry engine.** Direct port of `retryPolicy`/`retryModel`
   semantics: header parse (ms, seconds, HTTP-date; invalid ignored),
   shorten-only cap at `retry_max_delay` (default 8s), exponential
   fallback, retryable classification + text/JSON heuristics,
   overflow/auth exclusions, cancel-and-new-prompt interruptible waits,
   `agent_retry` status events. Streaming and generate share one loop.
4. **Providers.** HTTP+SSE clients ported from `liteprovider`
   contracts, starting with OpenAI-compatible and Anthropic (error-body
   fixtures for 400/401/429/500 incl. non-JSON bodies); Google/Azure/
   Vercel/OpenRouter follow; Bedrock deferred explicitly. Auth-refresh
   (401) stays a Go/config concern surfaced via callbacks in v1 —
   provider calls never retry 401 locally.
5. **Tools + shell supervisor.** Port `internal/agent/tools/`
   semantics tool-by-tool (shell first — it carries backgrounding),
   hooks-before-permissions ordering preserved via callback into the
   existing hook/permission path, and the `BackgroundShellManager`
   contract: detach, owner-scoped kill, ceilings, retention, capped
   buffers + spill-to-file, bounded kills, output tail/seq polling.
6. **Subagents/lifecycle.** Detached/subagent dispatch with labels,
   background-after threshold mirroring the shell tool, settle-on-read
   for orphaned tool calls, shutdown draining (no new runs accepted
   once closing; in-flight runs cancelled in tree order).

Callbacks to Go (v1 only): resolved config snapshot, permission/
question/pinentry/sshaskpass prompts, OAuth refresh, LSP/MCP host
surfaces, hook execution. Each callback is a named proto extension or
existing SSE request/response pair — no ad-hoc RPC.

## Phasing and parity gates

Each phase lands behind `CRUSH_SUPERVISOR=rust` with the Go server as
fallback; a phase is done only when its ported Go tests pass against
the Rust binary through the real wire:

- **P0 Skeleton:** health/version, workspace CRUD, SSE connect,
  session CRUD over the shared SQLite schema (read path first).
- **P1 Supervisor core:** dispatch/cancel/queue/RunComplete contract
  with a stub provider; port `backend/agent*_test.go`,
  `agent_cancel_test.go` scenarios.
- **P2 Retry + providers:** retry tables (`retry_test.go`), header
  fixtures, liteprovider error fixtures per protocol.
- **P3 Shell + background jobs:** `background_test.go` lifecycle,
  detach, KillOwned, ceilings/retention.
- **P4 Tools:** remaining built-ins one by one vs Go test expectations.
- **P5 Subagents + lifecycle:** dispatch/settle/shutdown; then flip
  default, keep Go server one release as fallback.

Race-equivalent validation is mandatory (mirrors `task test:race`
policy): cancel storms, concurrent queue/cancel, kill-during-output.

## Cards left to the builder

- Workspace layout (`crates/` split vs single crate) and async runtime
  choices beyond tokio; HTTP/SSE crate choice (axum vs hand-rolled over
  unix socket — axum's unix support must be verified, not assumed).
- SQLite strategy detail: rusqlite + bundled libsqlite3 vs calling the
  Go-owned migrations; write-concurrency when Go fallback still runs.
- Proto type generation (codegen from Go structs vs hand-mirrored
  serde types + golden tests).
- Binary packaging: separate `crush-supervisor` binary spawned/
  discovered by the Go launcher vs embedded; size budget vs
  `docs/plans/build-size-and-time.md` constraints.
- LLM provider crate choices (reqwest vs lighter HTTP stack) given the
  liteprovider precedent of minimizing generated SDKs.

## Decisions (approver, 2026-12-10)

1. **Process topology: Rust replaces the Go server.** One Rust process
   binds the socket, owns the workspace registry (client holds, idle
   shutdown, first-wins join semantics, teardown/`KillOwned` ordering —
   today `internal/backend/backend.go`, ~1550 lines), and serves the
   wire. No Go sidecar. Every prompt surface (permission, question,
   pinentry, sshaskpass) is a wire event to the client, as today —
   pinentry/sshaskpass dialogs stay client-rendered. LSP and MCP host
   process management move to Rust or are deferred per tool matrix;
   there is no Go to call back to.
2. **Persistence: Rust sole writer while serving.** Rust opens the same
   SQLite DB (`internal/db/connect.go`: WAL, `busy_timeout=30000`),
   takes the same `{dataDir}/crush.lock` flock
   (`internal/db/datadirlock.go:23`), and runs Go-owned migrations
   (embedded copies; schema version must stay reopenable by the Go
   fallback). Config arrives as the `proto.Workspace.Config` snapshot
   at creation **plus** live-sync: existing `/config/set|remove|model|
   provider-key|refresh-oauth` endpoints applied by Rust itself, and
   `ConfigChanged` events for other clients. Secret resolution (env
   templates, API keys, OAuth tokens) happens in Rust from the synced
   config; tokens never transit the wire beyond what Go sends today.
   `Config.Agents` (`json:"-"`, config.go:1016) is sent explicitly in
   the workspace-creation payload as a new proto field; prompt
   templates ship with the Rust binary (porter of `internal/agent/
   templates/`) with per-workspace overrides via `proto.Workspace.
   Prompts`. Model catalog: Catwalk snapshot at creation + refresh
   events; per-provider discovery probing is deferred (catalog-only v1).
3. **Endpoint/version scope: execution subset + handshake fix.**
   Rust implements the execution subset: health, version, control
   (`shutdown`/`shutdown_if_idle`), clients retire, workspaces CRUD +
   current-session + host-context, config read + set/remove/model,
   events SSE, sessions CRUD + messages/history, agent init/set-main/
   run/cancel/background-shell/queues/notes, shell-command, permissions
   & questions & pinentry & ssh SSE pairs, summaries. Everything else
   (themes, worktrees, git, filetracker, projects, skills/MCP mgmt,
   providers list mutations) returns **501** in Rust mode until a later
   phase; the TUI must degrade visibly, not silently. Client handshake
   fix (in scope, P0): `/v1/version` reports supervisor identity
   (name/version/build); `internal/cmd/root.go:1172` learns to accept a
   compatible Rust supervisor instead of treating Version+BuildID
   mismatch as stale-and-kill. Go server remains env-selected fallback
   (`CRUSH_SUPERVISOR=go`) for one release after default flip.

## Builder-check residues settled as calls

- **Tool matrix (v1):** native in Rust — shell, read, write, edit,
  grep, glob, question, skill (reads discovery snapshot from sync).
  Deferred with a clear tool error (never silent stub): `execute`
  (Go shell interpreter + turtle/jq + JS sandbox — real OS shell via
  the shell tool covers the user need; the interpreter port is a
  follow-up), `search` (DDG scrape), LSP helpers (need live LSP
  manager), MCP tools/resources/prompts (need MCP host). Hooks run
  in Rust before permission checks using synced hook config; hook
  *execution* is local (shell commands), no cross-process blocking.
- **Platforms:** Unix-first (filesystem socket, abstract socket,
  process-group kills). Windows named pipes + Job-Object kills are a
  later phase; `CRUSH_SUPERVISOR=rust` on Windows falls back to Go
  with a logged warning. TCP mode keeps cross-origin/DNS-rebinding
  rejection semantics ported from `internal/server/cross_origin.go`.
- **401/auth:** retry never retries 401 (unchanged). On an
  auth-classified error the run fails with the existing
  `provider_id` agent-error event; token refresh is user-triggered
  via the synced config endpoints. Subscription/OAuth providers
  (ChatGPT, Grok, Copilot catalogs) are in v1 only where their wire
  protocol is OpenAI/Anthropic-compatible HTTP+SSE; their interactive
  OAuth flows stay Go-client-side.
- **Compaction/summarization/titling:** in Rust v1 — the run loop
  owns summarize (auto on overflow error, manual via endpoint),
  `PreCompact` hooks block as today, small-model titling uses synced
  config. Retry's overflow exclusion depends on this existing.
- **Unsupported providers/transports:** per-workspace routing, not
  per-run. A workspace whose selected provider has no Rust client
  fails runs fast with a clear error naming the provider; no silent
  routing to Go (no Go process exists). Supervisor selection is
  per-process (`CRUSH_SUPERVISOR`), never mid-flight per run.
- **Default-flip gate:** wire-level parity via ported
  `internal/server/e2e_agent_test.go` + `e2e_test.go` scenarios
  against the Rust binary, ported retry/background/cancel unit
  suites, and the `liteprovider` fixture matrix. In-process Go fake
  tests stay Go-only (they test Go interfaces Rust doesn't have).
- **Channels:** MCP host is deferred (above), so channel injection
  is out of v1 scope; when MCP lands, channel binding stays
  server-side-only in Rust (never a client-writable wire field),
  preserving today's trust boundary.

## Open questions for the approver

- (Resolved above: topology, persistence, endpoint/version scope.)
- Provider order and platform deferrals are recorded as calls, not
  questions — correct them here if any should change before planning.
