# Per-Session Worktrees (Location Model)

> Status: Phases 0–4 are implemented. Per-location MCP servers remain out
> of scope (see §7). Worktrees also have a persisted, workspace-scoped
> inventory now.
>
> Goal: let two sessions in the same workspace run concurrently in
> different Git worktrees (or any two directories), and let a session
> switch worktrees without disturbing any other session.
>
> Comparison base: OpenCode at `~/opencode` (v2.4.4). Crush references
> are HEAD-relative; re-grep before editing if the tree drifts.

## 1. Problem

Today a Crush workspace has exactly one working directory:

- `ConfigStore` stores a single `activeWorkingDir` atomic pointer
  (`internal/config/store.go:179-218`).
- A workspace builds exactly one `AgentCoordinator`
  (`internal/app/app.go:68`, `963-1017`). All sessions share it.
- Tools capture the cwd once, when the coordinator is built:
  `NewShellTool(c.cfg.WorkingDir(), ...)`, `NewEditTool(...,
  c.cfg.WorkingDir())`, etc. (`internal/agent/coordinator.go:771-801`).
- Switching a worktree mutates that global cwd, writes
  `options.working_dir` into the workspace config, and calls
  `RestartAgent`, rebuilding the one shared coordinator
  (`internal/workspace/app_workspace.go:409-427`).
- The switch is refused whenever *any* session is busy
  (`internal/ui/model/ui.go:2683-2703` uses global `isAgentBusy`;
  `internal/app/app.go:979` rejects on `IsBusy()`).

Consequences:

1. Session A and session B always share one worktree.
2. A running session blocks the other from switching at all.
3. Because `options.working_dir` is persisted in the project config
   (`internal/config/config.go:513-516`,
   `internal/config/load.go:308-310`), two Crush processes on the same
   repo also overwrite each other's directory.

Server/client mode is worse: `ClientWorkspace` has no
`SwitchWorkingDir`, so the UI's type assertion fails and worktree
switching is local-only (`internal/workspace/client_workspace.go:700-709`;
`internal/ui/model/ui.go:6442-6447`).

## 2. How OpenCode does it

OpenCode separates three concepts Crush currently conflates:

| Concept | OpenCode | Crush today |
|---|---|---|
| Project | The repository; owns a worktree inventory | Workspace == repo + one cwd |
| Location | `{ directory, workspaceID }`; the unit that services are built for | Does not exist |
| Session | Row with `location.directory`; independent per session | Row with no directory |

Key mechanics:

- A session persists its location: `location: { directory,
  workspaceID }` (`packages/core/src/session/info.ts:44-47`).
- `Location` is a service (`packages/core/src/location.ts`), and
  `LocationServiceMap` caches a complete service graph per canonical
  directory (`packages/core/src/location-service-map.ts:9-34`). Two
  sessions on two directories therefore get separate tool registries,
  shells, LSP, permissions, etc., and run concurrently.
- Worktrees are a project-scoped inventory, not session state:
  `packages/core/src/worktree.ts` (`list/create/remove/refresh`),
  exposed at `packages/server/src/handlers/worktree.ts`. The table
  records `project_id`, `directory`, `strategy`.
- Moving a session is an explicit operation: `session.move`
  (`packages/server/src/handlers/session.ts:279-301`) calls
  `SessionMove.move` (`packages/core/src/session/move.ts`). An idle
  session moves immediately; an active one is handed off through the
  session inbox at a step boundary. Child sessions move with the
  parent.
- The CLI can create a worktree and start a new session there in one
  step: `--worktree` (`packages/cli/src/run/run.ts:89-100`,
  `createWorktreeLocation` in `packages/cli/src/session-target.ts:135-159`).
- A location switch is recorded as a durable transcript event
  (`location-switched`) so the model is told the cwd changed
  (`packages/core/src/session/runner/to-llm-message.ts:254-259`).

The important architectural point: **the working directory is session
state, and the cwd-bound services are keyed by directory**, not the
other way around.

## 3. Current Crush architecture (verified)

| Area | Fact |
|---|---|
| Config cwd | `ConfigStore.WorkingDir()` / `SetWorkingDir` / `ResetWorkingDir` at `internal/config/store.go:177-218`; `BaseWorkingDir` is the load dir |
| App | `App` owns `Sessions`, `Messages`, `History`, `Permissions`, `Questions`, `FileTracker`, `AgentCoordinator`, `LSPManager`, `Skills`, `hookRunner` (`internal/app/app.go:40-110`) |
| Coordinator | One per workspace; `NewCoordinator` builds coder and plan agents once with tools bound to `cfg.WorkingDir()` (`internal/agent/coordinator.go:196-287`, `771-801`) |
| Restart | `RestartAgent` rebuilds the single coordinator with `force`, refusing while `IsBusy()` (`internal/app/app.go:959-1017`) |
| Session model | No directory: `Session{ID, ParentSessionID, Title, ...}` (`internal/session/session.go:21-40`); DB has no directory column (`internal/db/sql/sessions.sql`, `internal/db/migrations/`) |
| Proto | `proto.Session` has no directory (`internal/proto/session.go:16-31`); `proto.Workspace` has `Path` only (`internal/proto/proto.go:29-56`) |
| Backend | One `Workspace` per resolved path, deduped by path (`internal/backend/backend.go:207-250`, `449-579`); shares one coordinator via `Workspace.Coordinator()` (`internal/backend/agent.go:165-201`) |
| Permission | Already has a dynamic cwd hook `workingDirFn`, but no session argument; `dir()` used at `internal/permission/permission.go:529-562`, `359-361` |
| File tracker | Dynamic cwd hook too, no session argument (`internal/filetracker/service.go:38-59`) |
| Hooks | `WithWorkingDir(func() string)`; `dir()` has no session argument (`internal/hooks/runner.go:68-84`, `108-118`) |
| LSP | One `Manager` per workspace; root is `cfg.WorkingDir()` (`internal/lsp/manager.go:38-73`, `108`, `178-198`, `236`) |
| Prompt | `WithWorkingDir` exists but context files and git status still use `store.WorkingDir()` (`internal/agent/prompt/prompt.go:187-213`, `242-277`) |
| Skills | Manager stores one working dir (`internal/skills/manager.go:34-66`, `110-113`) |
| Worktree UI | `gitutil.ListWorktrees` + dialog; switch restarts the workspace agent (`internal/ui/model/ui.go:6437-6514`) |

## 4. Target design

Adopt OpenCode's split, adapted to Go and to Crush's existing services.

### 4.1 Session carries a directory

- Add `sessions.directory TEXT` (nullable). `NULL`/empty means the
  workspace base directory, so existing rows keep working.
- Add `Session.Directory string` (`internal/session/session.go`) and
  `proto.Session.Directory`.
- `CreateSession(ctx, title, directory)`; new sessions default to the
  active session's directory when one is selected, otherwise the base
  directory.
- Remove `options.working_dir` from `config.Options` and stop loading /
  persisting it. On load, ignore an existing value with a deprecation
  warning (see §8).

### 4.2 A Location runtime per canonical directory

Add `internal/location`:

```go
type Runtime struct {
    Dir         string
    Coordinator agent.Coordinator
    LSP         *lsp.Manager
}

type Registry struct {
    mu        sync.Mutex
    runtimes  map[string]*Runtime // key: canonical absolute dir
    build     func(ctx context.Context, dir string) (*Runtime, error)
    closeAll  func()
}

func (r *Registry) Get(ctx context.Context, dir string) (*Runtime, error)
func (r *Registry) All() []*Runtime
func (r *Registry) Close()
```

`Runtime` owns only cwd-bound state. DB-backed services (`Sessions`,
`Messages`, `History`, `Questions`) and event publishers stay on `App`
and are shared. Permission, filetracker, and hooks stay single
instances but become session-aware (below). LSP moves into the runtime
because its server root is directory-bound.

The `App` builds a runtime on demand with a closure that constructs:

- `agent.NewCoordinator` with a new `CoordinatorOptions.WorkingDir`
  field (the location dir), plus the shared services and a per-location
  `*lsp.Manager`.
- `lsp.NewManagerForDir(cfg, dir)` (new constructor or `NewManager(cfg,
  WithDir(dir))`); config stays shared.

### 4.3 Coordinator router

Keep the single `agent.Coordinator` field and interface so existing
call sites do not change. Implement a router (in `internal/app`) that
implements `agent.Coordinator` and delegates by session directory:

| Method | Routing |
|---|---|
| `Run`, `RunAccepted`, `BeginAccepted`, `Cancel`, `IsSessionBusy`, `ListSettledMessages`, `QueuedPrompts`, `QueuedPromptsList`, `ClearQueue`, `AddNote`, `Summarize`, `GenerateTitle` | Look up the session's directory, get/build that runtime's coordinator |
| `BackgroundShell(toolCallID)` | Try each runtime until one reports true |
| `IsBusy`, `CancelAll`, `UpdateModels` | Fan out to every runtime |
| `SetMainAgent`, `MainAgent` | Remember the name and apply to every runtime; apply to new runtimes on build |
| `Model`, `SetHostContext`, `HostContext` | Keep on the router; apply host context to new runtimes |

`BeginAccepted` must record which sub-coordinator accepted the run so
`RunAccepted` can route back even if the session's directory changes in
between; store `sessionID -> coordinator` in the accepted handle or in
the router for the lifetime of the reservation.

`Workspace.Coordinator()` (`internal/backend/agent.go:165-201`) and
`initAgent` keep working unchanged because the router is still one
coordinator. `RestartAgent` is deleted; a config reload calls
`UpdateModels` on all runtimes instead.

### 4.4 Make cwd-bound singletons session-aware

Small signature changes, no per-session service instances:

- `permission.NewPermissionService(baseDir, allowed, observer, func(sessionID string) string)`
  and `dir(sessionID)`. The only `dir()` call site already has
  `opts.SessionID` (`permission.go:359-361`).
- `filetracker.NewService(q, baseDir, func(sessionID string) string)`;
  `relpath(sessionID, path)`.
- `hooks.WithWorkingDir(func(sessionID string) string)`; `dir(sessionID)`;
  `Run` passes `ev.SessionID`.
- The resolver is `App.SessionDir(sessionID)`: an in-memory cache
  (`csync.Map[string,string]`) populated on session create/load/move,
  falling back to `Sessions.Get`. Avoid DB hits in tool hot paths.
- `prompt` must use its own `workingDir` everywhere: replace
  `store.WorkingDir()` in `processContextPath`, `isGitRepo`, and
  `getGitStatus` with `p.workingDir` (`internal/agent/prompt/prompt.go:187-213`,
  `242-277`). Context paths remain relative to the location dir.

### 4.5 Coordinator construction becomes directory-explicit

- Add `WorkingDir string` to `CoordinatorOptions` and store it on
  `coordinator`.
- Replace `c.cfg.WorkingDir()` with `c.workingDir` in
  `internal/agent/coordinator.go:559`, `771-776`, `801`,
  `internal/agent/agent_tool.go:125`, and
  `internal/agent/aws_sso_refresh.go:115`.
- Pass `c.workingDir` to `prompt.WithWorkingDir`.
- `GetMCPTools(..., c.workingDir)` stays; MCP server processes remain
  workspace-global for now (see §7).

### 4.6 Worktree switching becomes per-session

- Replace `AppWorkspace.SwitchWorkingDir` with
  `SetSessionDirectory(ctx, sessionID, dir)`:
  - validate the directory,
  - update the session row and the dir cache,
  - if that session is busy, either refuse (v1) or queue a move at the
    next step boundary (follow-up),
  - do not restart any coordinator; the router builds the target
    runtime lazily on the next run.
- Busy checks use `IsSessionBusy(sessionID)`, never global `IsBusy()`.
- The worktree dialog uses the active session's directory for its
  "current" marker; list/create/remove go through the workspace's
  persisted worktree inventory (`internal/worktree`), which wraps
  `gitutil` and reconciles a DB table (`internal/ui/model/ui.go`).
  Creating a worktree moves the active session into it, matching the
  picker's move flow; a busy session is left in place and can switch
  once its turn finishes.
- `removeWorktreeCmd` refuses a path that any session is using.
- `GitBranch` becomes directory-aware. Add
  `Workspace.GitBranch(ctx, dir)` or a session-scoped call; the UI's
  branch poll uses the active session dir (`ui.go:3177-3192`,
  `app_workspace.go:429-431`). Server mode gets a query/param (see
  §4.7).

### 4.7 Server/client parity

- Proto: add `directory` to `Session`; add `MoveSession` request/route;
  add `WorktreeList/Create/Remove` requests (or reuse the existing
  gitutil via backend endpoints); make `GitBranch` accept a session or
  directory.
- Backend: `CreateSession(ctx, workspaceID, title, directory)`,
  `MoveSession`, and a `Workspace.SetSessionDirectory` that updates the
  row and dir cache. `Workspace.Coordinator()` remains the router.
- `ClientWorkspace`: implement session directory, move, worktree
  list/create/remove, and directory-aware `GitBranch`; drop the
  local-only type assertion in the UI.
- Server handlers/endpoints/OpenAPI in `internal/server/` mirror the
  backend methods. Add e2e coverage with two sessions on two worktrees.

## 5. Implementation phases

### Phase 0 — Data model (no behavior change)

1. Migration `add_directory_to_sessions.sql` (nullable `directory`).
2. `session.Session.Directory`; sqlc query updates; `SessionDir`
   resolver with cache.
3. `proto.Session.Directory`; `CreateSession` accepts a directory.
4. Tests: migration, session CRUD, default-to-base.

### Phase 1 — Location runtime and router

1. `internal/location` package (`Runtime`, `Registry`).
2. `CoordinatorOptions.WorkingDir`; replace `cfg.WorkingDir()` in the
   agent package; make `prompt` fully working-dir-aware.
3. `lsp.NewManagerForDir`; per-location LSP managers.
4. Session-aware permission/filetracker/hooks resolvers.
5. App builds the runtime registry; implement the coordinator router;
   delete `RestartAgent` and route reloads to `UpdateModels`.
6. Tests:
   - two sessions, two temp dirs, concurrent runs; each tool touches
     its own dir;
   - permission prompt path, filetracker relative path, and hook cwd
     follow the session dir;
   - LSP starts against the session's root;
   - `IsSessionBusy` isolates sessions.

### Phase 2 — Per-session worktree UX

1. Replace `SwitchWorkingDir` with `SetSessionDirectory`.
2. Worktree dialog: current/root from active session; switch only that
   session; per-session busy check; refuse removing an in-use worktree.
3. Branch label/poll uses the active session dir.
4. Remove `options.working_dir` load/persist; deprecation warning.
5. Tests: switching B while A runs; switching the same session twice;
   removing a worktree in use.

### Phase 3 — Server/client mode

1. Proto + backend + server endpoints for session directory/move and
   worktree list/create/remove.
2. `ClientWorkspace` implementations; remove the local-only warning.
3. e2e: two sessions in one workspace on two worktrees run
   simultaneously; move while idle; move-while-busy behavior.

### Phase 4 — Polish and follow-ups

1. Record a `directory-switched` transcript row so the model is told the
   cwd changed (implemented as a hidden user message).
2. Queue a move at a step boundary for a busy session (implemented: the
   move is applied after the running turn finishes).
3. Add `crush --worktree[=name]` CLI flag (implemented on both the root
   command and `crush run`).
4. Per-location skills discovery (implemented) and per-location MCP
   servers (deferred; see §7).
5. Docs: worktrees, sessions, config migration.

## 6. Testing

- Unit: session directory persistence, resolver cache, router routing,
  coordinator `WorkingDir` propagation, prompt context paths.
- Integration (local): `t.TempDir()` repos with two linked worktrees;
  run two sessions concurrently and assert reads/writes/edits/shell
  cwd, permission paths, hooks env `PWD`/cwd, and LSP root.
- Server e2e: create workspace, create two sessions at two worktree
  dirs, run both, move one session, verify branch endpoint per session.
- Race: `task test:race` for the registry, dir cache, and router.
- Golden/UI: worktree dialog current marker and branch label follow the
  active session.

## 7. Known limitations / out of scope (v1)

- MCP server processes still start in the workspace base directory;
  MCP tool resource paths use the location dir, but a server that
  depends on its process cwd will not follow a worktree. Per-location
  MCP is a follow-up.
- Skills discovery is per-location: each directory gets its own manager
  that discovers that directory's project skills while sharing global
  and user-configured paths. Skill toggles stay workspace-global.
- A busy session queues a directory move and applies it after its
  current turn finishes; the move never interrupts a running turn.
- Worktrees are persisted in a workspace-scoped `worktrees` table and
  reconciled with `git worktree list`; there is still no clone
  discovery or per-worktree setup scripts.
- No per-session model/agent selection changes; those stay
  workspace-global.

## 8. Migration and compatibility

- Existing sessions get `directory = NULL` and behave as before (base
  dir).
- An existing `options.working_dir` is ignored with a warning and left
  in place for one release; a later cleanup removes it. This
  intentionally drops the old global switch: users who want a session
  in a worktree switch that session.
- Removing `RestartAgent` is safe once the router exists; the only
  production caller is `SwitchWorkingDir`.
- Keep `gitutil` and the worktree dialog; this plan changes who owns
  the directory, not how worktrees are created.

## 9. Open questions

1. New-session default: base dir or the active session's dir? Proposal:
   active session's dir, falling back to base.
2. Should `SetMainAgent`/model stay workspace-global? Proposal: yes for
   v1; per-session agents are a separate change.
3. Should a worktree switch be recorded in the transcript for the
   model? Proposal: follow-up, matching OpenCode's `location-switched`.
4. Do we need a persisted project worktree inventory? Yes: implemented
   as a workspace-scoped `worktrees` table reconciled with
   `git worktree list` (see §10).

## 10. Implementation status

- Phase 0: `sessions.directory`, `session.Session.Directory`,
  `proto.Session.Directory`, `CreateWithDirectory`, and
  `SetDirectory` are in. `App.SessionDir` caches the resolved
  directory and falls back to the base dir.
- Phase 1: `internal/location` runtime registry, the coordinator
  router in `internal/app/router.go`, directory-aware coordinators and
  prompt context, per-directory LSP managers, and session-aware
  permission/filetracker/hooks resolvers are in. `RestartAgent` and
  the global working-directory override are gone.
- Phase 2: the TUI worktree dialog reads the active session's
  directory, `SetSessionDirectory` moves one session, the busy gate is
  per-session, in-use worktrees cannot be removed, and the branch
  label polls the session directory. `options.working_dir` is ignored
  with a warning.
- Phase 3: server/client parity is in. `proto.Session.Directory`,
  `SessionDirectory`/`SetSessionDirectory`, and
  `GitBranch(ctx, dir)` flow through the backend, server routes
  (`POST /v1/workspaces/{id}/sessions/{sid}/directory`, git branch
  `dir` query param), client SDK, and `ClientWorkspace`. The UI no
  longer has a local-only worktree warning.
- Worktree inventory: worktrees are persisted per workspace in the
  `worktrees` table (`directory`, `strategy`, timestamps) via
  `internal/worktree.Service`. `List` reconciles the stored rows with
  `git worktree list`, falling back to the stored inventory when Git is
  unavailable; `Create`/`Remove` perform the Git operation then update
  the row. Backend/server/client expose list/create/remove endpoints,
  and the TUI dialog reads them through the workspace instead of
  calling `gitutil` directly.
- Phase 4: a session move records a hidden `directory-switched` user
  message so the model learns the new cwd (the transcript UI skips it),
  and moving a busy session queues the move until its current turn
  finishes. Each location gets its own skills manager so project skills
  are discovered relative to that directory. `crush --worktree[=name]`
  and `crush run --worktree[=name]` create a worktree and a new session
  in it in one step. Per-location MCP servers remain out of scope.

