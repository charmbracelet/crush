# Rust Execution Supervisor (P0–P1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Rust `crush-supervisor` binary serving the execution subset of the v1 wire API over a unix socket, sole-writing the shared SQLite DB, with a stub-provider run loop honoring dispatch/cancel/queue/exactly-once `RunComplete` — so the unchanged Go TUI can attach to it (`CRUSH_SUPERVISOR=rust`).

**Architecture:** Single-crate Rust binary (`supervisor/`) mirroring the Go seams it replaces: HTTP+SSE wire (`internal/server/endpoints.go`, `internal/proto/`), workspace registry (`internal/backend/`), SQLite via embedded goose migrations, and a run supervisor with a cancellation-token tree porting `sessionAgent.activeRequests` semantics. Go server stays env-selected fallback. P2–P5 (retry/providers, shell/tools, subagents/compaction, default flip) are separate follow-on plans named at the end.

**Tech Stack:** Rust 1.99.1, tokio, axum (unix-socket serving verified in Task 4; hand-rolled fallback if it fails), serde/serde_json, rusqlite (bundled SQLite), `fs2`/`flock` crate for `{dataDir}/crush.lock`, `tokio-util` `CancellationToken`. Go 1.x for the client handshake fix + spawn wiring only.

**Spec:** `docs/plans/rust-execution-supervisor.md` (approved decisions §"Decisions" + "Builder-check residues")

## Global Constraints

- Rust replaces the Go server wholesale when selected: one Rust process binds the socket and owns the workspace registry; **no Go sidecar, no Go callback target**. Prompts (permission/question/pinentry/sshaskpass) are wire events to the client.
- Rust is **sole SQLite writer while serving**: same DB file (`{dataDir}/crush.db`), same pragmas verbatim from `internal/db/connect.go`: `foreign_keys=ON, journal_mode=WAL, page_size=4096, temp_store=MEMORY, cache_size=-8000, synchronous=NORMAL, secure_delete=ON, busy_timeout=30000`; **single connection** (`SetMaxOpenConns(1)` equivalent — one rusqlite `Connection` behind a Mutex).
- Migrations: embedded copies of `internal/db/migrations/*.sql` (16 files, goose `-- +goose Up/StatementBegin` format), applied via a `goose_db_version` table Rust maintains identically; a DB Rust migrated must reopen in the Go fallback unchanged. Rust never invents schema.
- Data-dir lock: exclusive non-blocking flock on `{dataDir}/crush.lock`, never unlink the file, `CRUSH_SKIP_DATADIR_LOCK` truthy bypass (parity with `internal/db/datadirlock.go`), owner JSON `{pid, version, started_at}` written after acquiring.
- Wire: HTTP/1.1 JSON + SSE over unix socket (TCP parity later in this plan only where noted). SSE frames are exactly `data: {"type":<payload_type>,"payload":<event>}\n\n` (`internal/pubsub/events.go:44`, `internal/server/proto.go:299`), flush per event, headers flushed immediately on connect.
- Execution-subset endpoints only (spec decision 3); everything else returns `501` with JSON `{"message":"not implemented in rust supervisor"}` — never a silent stub.
- Exactly one terminal `RunComplete{session_id, run_id?, message_id, text?, error?, cancelled?}` per top-level run, must-deliver even if the run fails before starting (`internal/proto/proto.go:105`, `internal/backend/agent.go:129-141`).
- Channel origin never appears on any client-writable wire type (parity with `proto.AgentMessage` comment, `internal/proto/proto.go:190`).
- Unix-first: filesystem + abstract sockets, process-group kills. Windows (`named pipes`, Job Objects) falls back to Go with a logged warning — supervisor selection on Windows ignores `rust`.
- Comments in Go: capital start, period end, ≤78 cols. Rust: `cargo fmt` + `cargo clippy -D warnings` clean. Commits: semantic (`feat:`, `fix:`, …), one line.

## Review Focus

1. **Stale-server handshake kills a healthy Rust supervisor** — `internal/cmd/root.go:1172` shuts down any server whose `Version+BuildID` differ; a reasonable user expects their running supervisor to survive an unrelated `crush` invocation. Pinned in Task 7 tests.
2. **Go fallback cannot reopen a Rust-written DB, or Rust starts while Go holds the lock** — a reasonable user flipping `CRUSH_SUPERVISOR` expects their history intact and a clear error on contention, not corruption or a hang. Pinned in Task 2 tests.
3. **Slow/wedged SSE client silently loses terminal events** — overflow must close *that client's* stream (TUI reconnects and re-reads state); a dropped `RunComplete` with a live stream is a hang. Pinned in Task 6 tests.
4. **Cancel-before-register race loses the cancel** — cancel arriving before the run registers must still cancel it (`agent.go:791,1569`); a reasonable user pressing Esc expects the just-sent prompt to stop. Pinned in Task 8 race tests.
5. **Session-scoped prompts leak to the wrong client (or vanish)** — permission/question events go only to clients viewing that session (root-session resolved for subagents); unreported-session clients fail open; landing-screen clients get none. Pinned in Task 6 tests.

## File Structure

New crate `supervisor/` (single binary crate; modules split by responsibility so parity tests port 1:1):

```
supervisor/Cargo.toml                  # package crush-supervisor
supervisor/src/main.rs                 # entry: parse args, build runtime, serve, graceful shutdown
supervisor/src/cli.rs                  # --host/--data-dir/--debug parsing (mirrors internal/cmd/server.go)
supervisor/src/proto.rs                # wire types mirroring internal/proto/ (serde)
supervisor/src/db.rs                   # open, pragmas, lock, migrations, session/message CRUD
supervisor/src/migrations/*.sql        # embedded copies of internal/db/migrations/
supervisor/src/workspace.rs            # registry: create/list/get/delete, client holds, idle check
supervisor/src/broker.rs               # per-workspace event fan-out, must-deliver vs lossy, overflow
supervisor/src/events.rs               # SSE envelope wrap + session-scoped delivery filter
supervisor/src/server.rs               # axum router, execution-subset handlers, 501 fallback, cross-origin
supervisor/src/supervisor.rs           # run dispatch/accept/queue/cancel tree, RunComplete, stub provider trait use
supervisor/src/provider.rs             # Provider trait + StubProvider (P2 replaces with HTTP+SSE clients)
supervisor/src/config_sync.rs          # workspace Config snapshot + Agents field, config set/remove/model
supervisor/tests/golden_proto.rs       # JSON golden tests vs Go fixtures
supervisor/tests/db_lock.rs            # lock contention / Go-reopen parity
supervisor/tests/e2e_wire.rs           # launches binary on temp socket, drives real HTTP/SSE
```

Modified (Go client only):

```
internal/cmd/root.go                   # restartIfStale: accept compatible Rust supervisor identity
internal/cmd/server.go                 # CRUSH_SUPERVISOR=rust spawns crush-supervisor instead of `crush server`
internal/proto/version.go              # VersionInfo gains supervisor identity fields (additive)
```

### Task 1: Crate scaffold + CLI + health/version/control skeleton

**Files:**
- Create: `supervisor/Cargo.toml`, `supervisor/src/main.rs`, `supervisor/src/cli.rs`, `supervisor/src/server.rs` (health/version/control only)
- Test: `supervisor/tests/e2e_wire.rs` (health/version cases)

**Interfaces:**
- Consumes: nothing.
- Produces: `cli::parse_host(&str) -> Result<Host, CliError>` where `Host::{Unix(PathBuf), Abstract(String), Tcp(SocketAddr)}` (mirrors `server.ParseHostURL`); `proto::VersionInfo` (Task 3 fills fields); binary accepts `--host unix:///path.sock`, `--data-dir`, `--debug` and binds the socket (stale-socket self-heal: unlink dead socket file before bind, as `server.go:275`).

- [ ] **Step 1: Write failing tests** — `e2e_wire.rs`: spawn binary on temp unix socket; `GET /v1/health` → 200 while serving, 503 after `POST /v1/control {"command":"shutdown"}`; `GET /v1/version` → JSON with `version`+`build_id` keys present.
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test e2e_wire`. Expected: FAIL (binary missing).
- [ ] **Step 3: Implement scaffold** — workspace-less single crate; `main.rs` builds tokio runtime, parses CLI, binds listener per `cli::parse_host`, serves axum router with the three routes above; every other route → 501 JSON. Control `shutdown_if_idle` → 409 while any workspace exists (registry arrives Task 5; until then always 409) — record as known gap closed in Task 5.
- [ ] **Step 4: Run tests** — Expected: PASS (health 200→503 on shutdown; version keys present).
- [ ] **Step 5: Commit** — `feat(supervisor): scaffold binary with health/version/control skeleton`

### Task 2: SQLite layer — lock, pragmas, embedded migrations, session/message CRUD

**Files:**
- Create: `supervisor/src/db.rs`, `supervisor/src/migrations/*.sql` (byte-identical copies of the 16 files in `internal/db/migrations/`)
- Test: `supervisor/tests/db_lock.rs`

**Interfaces:**
- Consumes: Task 1 binary skeleton (wiring deferred to Task 5).
- Produces: `db::open(data_dir: &Path) -> Result<Db, DbError>`; `Db::{create_session, get_session, list_sessions, delete_session, create_message, list_messages} ` with signatures mirroring `internal/db/sql/sessions.sql` / `messages.sql` (`CreateSession`, `GetSessionByID`, `ListMessagesBySession`); `DbError::DataDirLocked{owner_pid: Option<i64>}` mirroring `ErrDataDirLocked` + owner JSON parse.

- [ ] **Step 1: Write failing tests** — (a) open fresh temp data dir → migrations create `sessions`,`messages`; reopen → idempotent, `goose_db_version` row count unchanged. (b) Hold flock in-test (second `db::open` same dir while first alive) → `DataDirLocked` with owner pid. (c) `CRUSH_SKIP_DATADIR_LOCK=1` → second open succeeds. (d) pragmas read back exactly (`journal_mode=wal`, `busy_timeout=30000`, `page_size=4096`). (e) create session + 2 messages, list in `created_at ASC` order.
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test db_lock`. Expected: FAIL (module missing).
- [ ] **Step 3: Implement `db.rs`** — lock first (flock `crush.lock`, write owner JSON, skip-env bypass), then open single connection, apply pragmas verbatim (Global Constraints), then run embedded migrations in filename order tracked in `goose_db_version(version_id, is_applied)` exactly as goose does (`INSERT` version rows; statement splitting on `-- +goose StatementBegin/End`). CRUD via prepared statements copied from `internal/db/sql/*.sql`.
- [ ] **Step 4: Run tests** — Expected: PASS all five. Then Go-reopen check: `go test ./internal/db/ -run TestConnect` against a Rust-created DB dir hand-off fixture (test creates dir in Rust, Go test opens it) — add fixture path convention `supervisor/tests/fixtures/rust-created-db/` (created by test (a), consumed read-only).
- [ ] **Step 5: Commit** — `feat(supervisor): sqlite layer with datadir lock and embedded migrations`

### Task 3: Wire types + golden JSON parity

**Files:**
- Create: `supervisor/src/proto.rs`, `supervisor/tests/golden_proto.rs`
- Test: `supervisor/tests/golden_proto.rs`

**Interfaces:**
- Consumes: nothing.
- Produces serde types with **exact** Go JSON tags: `VersionInfo{version,commit,build_id,go_version,platform}` + additive `supervisor: Option<SupervisorIdentity{name,version,build_id,protocol}>`; `Workspace`, `Session`, `Message`, `CreateMessageParams`, `ContentPart` (tagged union mirroring `proto/message.go` variants: text/reasoning/tool_call/tool_result/finish/image/binary/shell/subagent_report), `AgentMessage{hidden_user_message?,session_id,run_id?,prompt,attachments}`, `RunComplete`, `AgentEvent` (incl. `retry_attempt`/`retry_next`), `AgentInfo`, `ShellCommandRequest/Response`, `ServerControl`, `CurrentSession`, `HostContext`, `Error{message}`.
- Produces: `proto::Workspace.agents: Option<Map<String, AgentDef>>` serialized as `"agents"` — **new field** (Go sends it; `Config.Agents` is `json:"-"` today). `AgentDef` mirrors `config.Agent` public fields.

- [ ] **Step 1: Write failing tests** — golden fixtures generated from Go: add a temporary Go test `internal/proto/golden_export_test.go` (test-only, deleted before merge of Task 7 or kept behind build tag) marshaling one value of each type above to `supervisor/tests/fixtures/*.golden.json`; Rust tests deserialize → re-serialize → byte-compare (key order-insensitive compare via `serde_json::Value` equality; `content_part` discriminator shapes asserted per variant).
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test golden_proto`. Expected: FAIL (types missing / fixture mismatch).
- [ ] **Step 3: Implement `proto.rs`** — hand-mirrored serde structs; `ContentPart` as externally-tagged enum matching Go's marshal output exactly (inspect one golden per variant before writing the enum — the field names are the spec). `Message.parts` defaults `[]`.
- [ ] **Step 4: Run tests** — Expected: PASS all golden cases.
- [ ] **Step 5: Commit** — `feat(supervisor): wire types with golden JSON parity vs Go proto`

### Task 4: HTTP server — routing, 501 fallback, cross-origin, unix/TCP listeners

**Files:**
- Create: `supervisor/src/server.rs` (extend), `supervisor/src/cli.rs` (extend)
- Test: `supervisor/tests/e2e_wire.rs` (extend)

**Interfaces:**
- Consumes: Task 1 listener, Task 3 `proto::Error`.
- Produces: `server::router(state: AppState) -> Router` with execution-subset routes registered (handlers stubbed to 501 until their owning task) and catch-all 501; `server::cross_origin` middleware porting `internal/server/cross_origin.go` (`isAllowedHost`: localhost/IP/listen-host; `Sec-Fetch-Site`/`Origin` rejection; unix/npipe bypass).

- [ ] **Step 1: Write failing tests** — (a) unknown route → 501 JSON shape. (b) TCP listener + `Host: evil.example` → 403 `host not allowed…`; `Sec-Fetch-Site: cross-site` → 403; plain API request (no fetch headers) → passes. (c) unix listener accepts requests regardless of `Host`.
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test e2e_wire cross_origin`. Expected: FAIL (middleware missing).
- [ ] **Step 3: Implement** — verify axum unix serving in a spike test first (bind `tokio::net::UnixListener`, `axum::serve`); if axum lacks it on this toolchain, fall back to hyper over `UnixStream` behind the same `server::router` signature (decision recorded in commit body). Port `cross_origin.go` logic line-for-line. Listener startup: remove stale socket file only when dial-probe shows no listener (parity `server.go:275`, 200ms probe).
- [ ] **Step 4: Run tests** — Expected: PASS.
- [ ] **Step 5: Commit** — `feat(supervisor): http routing with cross-origin guard and 501 fallback`

### Task 5: Workspace registry + lifecycle + session/config endpoints (execution subset)

**Files:**
- Create: `supervisor/src/workspace.rs`, `supervisor/src/config_sync.rs`
- Modify: `supervisor/src/server.rs` (register handlers), `supervisor/src/db.rs` (workspace persistence if Go stores workspaces in DB — verify against `internal/backend/backend.go` CreateWorkspace; workspaces are in-memory in Go, so registry is in-memory `HashMap<id, Workspace>` + per-workspace `Db` handle on shared file)
- Test: `supervisor/tests/e2e_wire.rs` (workspace/session/config cases)

**Interfaces:**
- Consumes: `db::Db` (Task 2), `proto::*` (Task 3).
- Produces: `workspace::Registry::{create(proto::Workspace) -> Result<Workspace,RegistryError>, get, list, delete, attach_client, detach_client, set_current_session, client_current_session, root_session_id, shutdown_if_idle() -> bool}` mirroring `internal/backend/backend.go` semantics (first-wins create on duplicate ID returns existing + logs flag diffs; create refused while closing). HTTP: `POST/GET/DELETE /v1/workspaces[/{id}]`, `POST .../current-session`, `GET/POST .../host-context`, `GET .../config`, `GET/POST/PUT/DELETE .../sessions[/{sid}]`, `GET .../sessions/{sid}/messages|history`, `POST .../config/set|remove|model`, `DELETE /v1/clients/{client_id}`.
- Produces `config_sync::apply_set/remove/model` against the in-memory synced `config::Config` snapshot (opaque JSON value + typed accessors for the keys Tasks 6–8 need: retry options via `GetRetry*` equivalents, `max_background_jobs` ≥ Task 9 follow-on).

- [ ] **Step 1: Write failing tests** — via real HTTP against spawned binary: create workspace (with `agents` field) → GET returns it incl. agents; duplicate create same ID → same workspace returned; create session → list shows it with computed `is_busy=false`, `attached_clients=0`; messages POST user message → GET messages returns it; `config/set` a key → `config_changed` event later (asserted in Task 6), GET config reflects value; `shutdown_if_idle` with zero workspaces → 200, with one → 409 (closes Task 1 gap).
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test e2e_wire workspace`. Expected: FAIL (501s).
- [ ] **Step 3: Implement** registry + handlers; `is_busy`/`attached_clients` computed on read (parity `proto/session.go` comments); workspace delete cancels its runs and closes its DB handle (runs arrive Task 8 — wire the hook now).
- [ ] **Step 4: Run tests** — Expected: PASS.
- [ ] **Step 5: Commit** — `feat(supervisor): workspace registry and session/config endpoints`

### Task 6: Event broker + SSE stream (envelope, scoping, overflow)

**Files:**
- Create: `supervisor/src/broker.rs`, `supervisor/src/events.rs`
- Modify: `supervisor/src/server.rs` (`GET /v1/workspaces/{id}/events`)
- Test: `supervisor/tests/e2e_wire.rs` (SSE cases)

**Interfaces:**
- Consumes: `workspace::Registry` client/session tracking (Task 5), `proto::*` (Task 3).
- Produces: `broker::Broker::{publish(ws, PayloadType, Value), publish_must_deliver(ws, PayloadType, Value)}` — lossy bounded channel per client (drop → overflow signal → close stream, parity `proto.go:258-268`); `events::wrap(payload_type, event_json) -> Payload{type,payload}`; `events::deliver_to_client(client_current_session, reported, event_session_id, root_resolver) -> bool` implementing `deliverToClient` (`events.go:276`): unscoped → true; unreported → true (fail open); reported-empty → false; match or root-match → true; resolver error → true.

- [ ] **Step 1: Write failing tests** — (a) connect SSE with `client_id`, trigger `config_changed` → frame `data: {"type":"config_changed",...}` arrives. (b) Two clients: A reports current-session S1, B reports none; publish session-S2-scoped `permission_request` → B receives (fail open), A does not; A clears session (empty) → receives none. (c) Overflow: stall a client, publish >channel-capacity events → server closes that stream; other client unaffected. (d) Headers: `Content-Type: text/event-stream`, first frame flushed before any event (connect returns 200 immediately).
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml --test e2e_wire sse`. Expected: FAIL.
- [ ] **Step 3: Implement** broker (per-workspace `tokio::sync::broadcast` replaced by per-client mpsc with explicit overflow flag — broadcast drops silently, which violates Review Focus 3), subscribe-before-attach ordering (parity `proto.go:221`), replay hooks for host-theme/client-sessions as no-ops returning nothing in Rust mode (endpoints 501).
- [ ] **Step 4: Run tests** — Expected: PASS.
- [ ] **Step 5: Commit** — `feat(supervisor): sse event broker with scoped delivery and overflow close`

### Task 7: Go client handshake + spawn wiring (`CRUSH_SUPERVISOR=rust`)

**Files:**
- Modify: `internal/proto/version.go` (`supervisor` field), `internal/cmd/root.go:1172` (`restartIfStale` accept rule), `internal/cmd/server.go` (spawn target selection), `internal/cmd/root.go` (`startDetachedServer` exe selection)
- Test: `internal/cmd/restart_stale_test.go` (extend), `internal/cmd/server_running_test.go` (extend)

**Interfaces:**
- Consumes: Task 3 `VersionInfo.supervisor`, Task 1 `/v1/version` payload (`{"supervisor":{"name":"crush-supervisor","version":…,"build_id":…,"protocol":1}}`).
- Produces: `restartIfStale` returns `restarted=false` when `vi.Supervisor != nil && vi.Supervisor.Protocol == 1` (compatible supervisor — never stale-killed); **`CRUSH_SUPERVISOR=rust`** (values `go`|`rust`, unset/`go` = today) makes `startDetachedServer` exec `crush-supervisor` found via `CRUSH_SUPERVISOR_BIN` env or sibling of the crush executable, passing the same `--host` args; `crush server` with `CRUSH_SUPERVISOR=rust` execs the supervisor binary (same argv). Windows: rust value ignored with `slog.Warn` (Global Constraints).

- [ ] **Step 1: Write failing tests** — (a) `VersionInfo` with supervisor protocol 1 + mismatched Version/BuildID → `restartIfStale` = false, no shutdown issued. (b) protocol 2 (future) → treated stale as today. (c) spawn selection unit test: env rust + fake `CRUSH_SUPERVISOR_BIN` path → `startDetachedServer` invoked with that exe (existing test seam `startDetachedServer` var).
- [ ] **Step 2: Run to verify failure** — Run: `go test ./internal/cmd/ -run 'TestRestartIfStale|TestSpawn'` . Expected: FAIL.
- [ ] **Step 3: Implement** — additive proto field only (old clients ignore unknown JSON); accept rule before the Version/BuildID comparison; exe resolution order env → sibling (`filepath.Dir(os.Executable())/crush-supervisor`) → error telling user to install/build it.
- [ ] **Step 4: Run tests** — Expected: PASS; plus `go build .` clean.
- [ ] **Step 5: Commit** — `feat(cmd): accept compatible rust supervisor and spawn it via CRUSH_SUPERVISOR`

### Task 8: Run supervisor core — dispatch, queue, cancel tree, exactly-once RunComplete (stub provider)

**Files:**
- Create: `supervisor/src/supervisor.rs`, `supervisor/src/provider.rs`
- Modify: `supervisor/src/server.rs` (agent endpoints), `supervisor/src/workspace.rs` (busy probes)
- Test: `supervisor/tests/e2e_wire.rs` (run/cancel/queue cases) + `supervisor/src/supervisor.rs` unit tests (race cases)

**Interfaces:**
- Consumes: `db::Db` message CRUD (Task 2), `broker::publish/must_deliver` (Task 6), `config_sync` retry-option getters (Task 5 — read, not yet used by stub).
- Produces:
  - `provider::Provider` trait: `async fn stream(&self, ctx: &ProviderCtx, req: ProviderRequest) -> Result<Pin<Box<dyn Stream<Item=ProviderPart>>> , ProviderError>`; `ProviderPart::{Text(String), ToolCall{..}, Finish{reason,usage}, Error(ProviderError)}` — P2's HTTP+SSE clients implement this; tool dispatch only on `Finish` with `reason==tool_use` per liteprovider contract.
  - `provider::StubProvider`: emits scripted parts (test-configured via `StubScript{parts, delay}`), honors cancellation immediately.
  - `supervisor::Supervisor::{begin_accepted(session_id) -> AcceptedRun, run_accepted(ctx_token, accepted, session_id, prompt, run_id) async, cancel(session_id), cancel_all(), is_busy(session_id), queued_prompts(session_id), queued_prompts_list, clear_queue, add_note}` mirroring `coordinator.go:55` signatures.
  - Cancellation tree: `CancellationToken` per workspace → session → run; pending-cancel marks set (`HashSet<session_id>`) consulted before register (parity `agent.go:602,791`); `activeRequests`-equivalent `HashMap<session_id, ActiveRun{token, started_at}>`.
  - HTTP: `POST /v1/workspaces/{id}/agent` (dispatch, fire-and-forget 202), `POST .../agent/init`, `.../agent/main`, `POST .../agent/sessions/{sid}/cancel`, `GET .../prompts/queued|list`, `POST .../prompts/clear|notes`, `GET .../agent` (AgentInfo), `POST .../agent/sessions/{sid}/background` → `{"moved":false}` until P3 (honest 200-false, not 501 — matches Go `bool` contract).
- Terminal contract: `RunComplete` published exactly once via `publish_must_deliver` in *all* exits (success/error/cancel/pre-start failure — e.g. workspace closing → errored RunComplete with `error` set, parity `backend/agent.go:132-141`); user message persisted before first provider call; assistant message `finish{canceled}` on cancel.

- [ ] **Step 1: Write failing tests** — wire: POST agent with stub script `["Hel","lo",Finish(end_turn)]` → SSE `message` events then exactly one `run_complete` with `text="Hello"`, matching `run_id`; GET messages shows user+assistant. Cancel mid-stream (script with 5s delay, cancel at 50ms) → `run_complete{cancelled:true}` within 500ms, queue empty. Queue: busy session + second prompt → `queued=1`; cancel → queue cleared, second prompt never runs. Unit race: `cancel()` called before `run_accepted` registers → run still cancels before first provider part (loop 100×). Pre-start failure: run on closing workspace → errored `run_complete`, no hang (2s timeout guard).
- [ ] **Step 2: Run to verify failure** — Run: `cargo test --manifest-path supervisor/Cargo.toml supervisor::`. Expected: FAIL (module missing).
- [ ] **Step 3: Implement** `provider.rs` (trait + stub) and `supervisor.rs` (accept → pending-cancel check → register active → persist user msg → stream parts to broker as message events → on Finish persist assistant msg → publish RunComplete; queued prompts fold on cancel/new-prompt like Go). `POST /agent` handler: validate (empty prompt/session → 400, parity `ValidateCall`), `begin_accepted`, spawn task, return 202 immediately.
- [ ] **Step 4: Run tests** — Expected: PASS incl. 100× race loop; `cargo test` full suite green.
- [ ] **Step 5: Commit** — `feat(supervisor): run dispatch, cancel tree, queue, and exactly-once RunComplete`

### Task 9: P0–P1 parity gate + docs/status

**Files:**
- Modify: `docs/plans/rust-execution-supervisor.md` (status line), `docs/plans/README.md` (board row)
- Test: `supervisor/tests/e2e_wire.rs` (full pass), existing Go suites unaffected

**Interfaces:**
- Consumes: Tasks 1–8.
- Produces: verified gate evidence; updated Status lines. No new behavior.

- [ ] **Step 1: Run the full gate** — `cargo test --manifest-path supervisor/Cargo.toml`, `cargo clippy --manifest-path supervisor/Cargo.toml -- -D warnings`, `go test ./internal/cmd/ ./internal/proto/ ./internal/server/ -short`. Expected: all PASS.
- [ ] **Step 2: Manual smoke** — build both binaries; `CRUSH_SUPERVISOR=rust CRUSH_SUPERVISOR_BIN=$PWD/supervisor/target/debug/crush-supervisor crush --help`-adjacent attach: start client against Rust socket, create workspace+session, send prompt (stub provider → arrange `CRUSH_SUPERVISOR_STUB=1` env in `provider.rs` to select StubProvider; default without provider config returns clear `provider not configured` agent error + RunComplete — never hang).
- [ ] **Step 3: Update docs** — design Status → "P0–P1 implemented (stub provider); P2–P5 pending"; board row likewise.
- [ ] **Step 4: Commit** — `docs(plans): mark rust supervisor P0-P1 implemented`

## Follow-on plans (out of scope here, named now so interfaces stay stable)

- **P2 — Retry + real providers:** port `internal/agent/retry.go` semantics onto `provider::Provider` (shorten-only `Retry-After`, 8s cap, auth/overflow exclusions, interruptible waits, `agent_retry` events); OpenAI-compat + Anthropic HTTP+SSE clients vs liteprovider error fixtures.
- **P3 — Shell + background jobs:** port `internal/shell/background.go` contract (detach, `KillOwned`, 50-job ceiling, 250/8h retention, capped buffers+spill, bounded kills) behind the already-honest `background` endpoint.
- **P4 — Tools:** native shell/read/write/edit/grep/glob/question/skill; deferred-with-error: execute/search/LSP/MCP per spec matrix.
- **P5 — Subagents/lifecycle + flip:** dispatch/settle/shutdown drain, compaction/summarization/titling, port `e2e_agent_test.go` gate, flip default, keep Go fallback one release.

## Self-Review

- **Spec coverage:** P0 (health/version/control, workspace/session CRUD, SSE, shared-schema read+write) → Tasks 1–6. P1 (dispatch/cancel/queue/RunComplete, stub provider) → Task 8. Handshake fix → Task 7. Sole-writer/lock/migrations → Task 2. Config snapshot + `agents` field + live set/remove/model → Tasks 3, 5. Platform deferral → Task 7 (Windows ignore+warn) and Global Constraints. P2–P5 items (retry, providers, shell/tools, subagents, compaction, flip gate) are explicitly follow-on plans — the spec's own phasing.
- **Step scan:** each step is a test, a run, an implementation with a named signature/file, a run, or a commit — no "handle edge cases" lines; the five Review Focus items each own a named test in Tasks 2/6/7/8.
- **Type consistency:** `Provider`/`ProviderPart`/`StubProvider`, `Registry`, `Broker::publish_must_deliver`, `Supervisor::{begin_accepted,run_accepted,cancel}`, `RunComplete` fields, and endpoint paths are used identically across Tasks 5–8; `VersionInfo.supervisor` defined in Task 3, consumed in Task 7.
- **Proportion:** plan implements skeleton+core only; no function bodies are dictated beyond signatures the tests don't determine (cross-origin port, goose version-table mechanics).
