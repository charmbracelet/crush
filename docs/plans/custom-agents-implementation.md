# Custom Agents from Markdown — Implementation Plan

> Status: implementation plan (ready to build). Derived from the
> proposal in `docs/plans/custom-agents.md`. This plan incorporates the
> plan-auditor's blockers and recommendations. Line references are to
> the current tree; re-grep before editing in case HEAD drifts.

## 1. Objective

Add user-defined custom agents loaded from Markdown files (frontmatter
+ body), wired through config loading, the agent builder (custom
primaries with prompts/models), the `subagent` tool (named resolution,
live `model` param, plan-mode read-only enforcement), file watching with
hot reload, plus user docs and an example agent file.

## 2. Scope

**In scope**

- Frontmatter parsing/validation, recursive discovery,
  `Options.AgentsPaths` as single source of truth.
- Config merge with structural invariants; reserved ids; built-in `Mode`
  wiring.
- `AgentMode`, `SourcePath`, `BasePrompt`, `SystemPrompt`,
  `ModelSelection`, `ModelEffort` fields (all `json:"-"` as appropriate).
- Prompt composition (`WithSkills` + `WithAgentInstructions`, body as
  template data).
- Custom primaries in `NewCoordinator` + generation-gated
  `reconcilePrimaries` (race-free).
- `subagent` tool: named custom resolution, `model` param, plan-mode
  effective-read-only enforcement.
- Polling watcher + `OnConfigChanged` + server `announceConfigChanged`.
- Picker filter; tests; docs; example file; `schema.json` regeneration.

**Excluded (follow-ups, listed not delivered)**

- Background dispatch rehydration — `rehydrateDispatch`
  (`agent_dispatch.go:654`) has no production caller and the custom id
  is not carried in `AgentDispatchParams`
  (`agent_dispatch_status.go:94-97`); wiring would extend the record
  pipeline and tests for a dead path. Tracked as follow-up.
- Diagnostics UI (v1 = log-only), `/agents` management UI, local-mode
  TUI cosmetic refresh, proto shipping of `Agents` (`json:"-"` stays),
  `base: none`, `tools` capability aliases, `temperature`/`top_p`.
- No `AgentID` on `subAgentParams` (titles via `cmp.Or`).

## 3. Existing Architecture

| Area | Verified facts (HEAD) |
|---|---|
| Agent config | `config.go:914-935` — `Agent{ID, Name, Description, Disabled, Model SelectedModelType, AllowedTools []string, AllowedMCP map[string][]string, ContextPaths []string}` only. No `Mode`/`SourcePath`/`BasePrompt`/`SystemPrompt`/`Skills`. `Config.Agents map[string]Agent` (value map, `json:"-"`, config.go:992) |
| Agent modes | `AgentMode` does not exist; must be defined. Builtin id consts `AgentCoder/AgentTask/AgentPlan` at config.go:63-67 |
| Options | `config.go:500-542` — has `SkillsPaths []string json:"skills_paths,omitempty"` (503); no `AgentsPaths`. `setDefaults` (load.go:782-790) appends `GlobalSkillsDirs()` then `ProjectSkillsDir(workingDir)` into `Options.SkillsPaths` — the skills single-source-of-truth pattern to mirror |
| Shell options | `shellconfig/options.go` — generic `optionSpecs` dispatch (140-150: `optList` appends via `spec.jsonKey`); specs at 223-256; `"skill-path": {jsonKey: "skills_paths", kind: optList}` at 254. Adding `"agent-path"` alone is useless without the Options field |
| SetupAgents | `config.go:1326-1366`, signature `func (c *Config) SetupAgents()` (no error return — must stay unchanged); hardcodes `Model: SelectedModelTypeLarge`, sets builtins' `AllowedTools` from resolvers; does not set `Mode` or `Model` from options |
| Paths | `GlobalSkillsDirs` load.go:1508-1536; `GlobalConfig` 1356; `projectSkillSubdirs` 1541-1546; `ProjectSkillsDir` 1554-1569; `worktreeRoot` 1459 |
| Skills precedent | `skills.go` `splitFrontmatter` 185-211, `DiscoverWithStates` 222-296; `manager.go` `DiscoveryConfig.ResolvePaths` 212 |
| Coordinator | `NewCoordinator` 252-343; `SetMainAgent` 361-371 (re-locks `agentMu`); `IsSessionBusy` 1673-1679 (iterates `c.agents` with NO lock); `run` per-turn `updateAgentModels` 400-443; `prompts`/`skillKeys` maps guarded by `skillKeysMu` (210-215); `readyWg errgroup.Group` at 220, Wait at 401, constructor-only rule documented at 1030-1032 ("must not gain work while a Wait is in flight"); `refreshSkillPrompt` 953 (reads `c.prompts` at 954 before lock at 960 — existing race); `skillOverrideOptions` 913; `buildAgent` 975; `buildAgentWithModels` 984-1054 sig `(ctx, ready *errgroup.Group, prompt *prompt.Prompt, agent config.Agent, isSubAgent bool, modelsFn func() ModelSet)`; `effectiveToolNames` 1108-1118 (strips `question` if subagent/non-interactive, `subagent` if subagent — no plan filtering); `buildTools` 1122; `UpdateModels` 1690; `updateAgentModels` 1704-1720 (ACTIVE agent only); `buildModelFromSelection` declared coordinator.go:1258; `runSubAgent` 1959-2004; `subAgentParams` 1891 |
| Models | `shared_models.go` — `mainModels()` 125 `ModelSet{Large: m.large, Small: m.small}`; `subAgentModels()` 130 `ModelSet{Large: m.subLarge, Small: m.small}`; `agent_dispatch_model.go:194-196` `overrideTaskAgent` uses local `errgroup.Group` + `ModelSet{Large: entry.current(c), Small: c.subAgentModels().Small}` |
| Subagent tool | `agent_tool.go:21-28` — `AgentParams{Agent, Description, Prompt, SessionID, Background, Model}`; `accessRead/accessWrite` 33-34; `writeAgentConfig` 40-46 (value copy); `readOnlyParent` 60; `resolveSubAgent` 66; `buildTaskAgent` 123 |
| Read-only tools | `config.go:1287` `resolveReadOnlyTools` → `{glob, grep, read}`; `resolveTaskTools` 1310-1311 adds `shell`; `resolvePlanTools` 1293-1305 = `{subagent, glob, grep, question, read}` |
| Dispatch | `dispatchRecord` status.go:23; `dispatchHistory` 76; `AgentDispatchParams` 94-97 (`Label, Access, Prompt, Model, Provider, Reasoning` — no agent id); `rehydrateDispatch` agent_dispatch.go:654 (tests-only caller); `overrideTaskAgent` agent_dispatch_model.go:185 |
| Prompts | `prompts.go:107-110` `newPrompt` prepends `prompt.WithSkills(c.allSkills)`; `templatedPrompts` 114-119; `prompt/prompt.go` `NewPrompt` 140, `PromptData` 53, `promptData` 242, `Build` |
| Picker | `mentions.go:196-210` lists all non-disabled agents incl. `task` (latent bug: task not in `c.agents`) |
| Store | `store.go:99` `type ConfigStore struct` (NOT `Store`); reload paths 320/326-328/1514/1581; `setConfig` 171; `ConfigStaleness` 1364-1409; `autoReload` 1604 |
| App/backend | `app.New` 119, `setupEvents` 782, `Shutdown` 1066, `eventsCtx`/`cleanupFuncs`; `backend/config.go` `reloadConfig` 74-85 (calls `UpdateModels`), `announceConfigChanged` 44; `UpdateModels` call sites: backend/config.go:79; app/app.go:302,458,600,658,680 — reconcile must be generation-gated |
| Schema | `internal/cmd/schema.go:15-29` — `go run . schema` prints JSON to stdout; root `schema.json` (not embedded) |
| Hooks | `hooks/events.go` — no `config_reloaded` event; lazy hookRunner getter |
| Watcher | None exists; fsnotify not imported; `ConfigStaleness` is tests-only |
| Docs | `docs/config/README.md` (option ref ~553/597, skills ~773); `docs/hooks/examples/` precedent → `docs/config/examples/agents/reviewer.md` |

**Stale proposal refs corrected**: `buildAgentWithModels` is 984-1054
(not 1003-1073); `buildModelFromSelection` is declared at 1258;
`updateAgentModels` 1704-1720 (not 1785-1801); `runSubAgent` 1959-2004;
`GlobalSkillsDirs` 1508-1536; `GlobalConfig` load.go:1356;
`splitProviderModel` shellconfig/model.go:56-62; `SetupAgents`
hardcodes `SelectedModelTypeLarge` and does not set `Mode`; proposal
§4.2's `AgentParams.Model` is advertised in `templates/agent_tool.md:13`
but ignored by the live handler; proposal §4.7 assumes a non-existent
watcher; `AgentDispatchParams.Model` lives on a tool not in
`allToolNames` (dead — do not wire). Also: `Agents` is
`map[string]Agent` not `*Agent`; `Agent` has no `Skills` field;
`AgentParams` is `{Agent, Description, Prompt, SessionID, Background,
Model}`; the watcher must take `*config.ConfigStore`.

## 4. Technical Design

### 4.1 `internal/agents` package (no `config` import)

Frontmatter schema:

```yaml
---
name: reviewer          # optional; default = file basename (validated)
description: ...        # REQUIRED non-empty
base: coder             # optional; default by mode
model: provider/model   # optional; syntax checked at config merge
mode: subagent          # default "subagent"; "primary"→agent; "all" supported
tools: [read, grep]     # explicit list only; default = base agent's tools
disabled: false
---
Body = instructions, REQUIRED non-empty.
```

- `Parse(path string, data []byte) (File, error)`; `File` fields:
  `ID, Name, Description, Body, Base, Model, Mode string; Tools []string;
  Disabled bool; SourcePath string`.
- `id` = `name` else filename stem; `^[a-zA-Z0-9][a-zA-Z0-9_-]*$`.
  Reserved ids skipped + warn: `coder`, `task`, `plan`, `read`, `write`
  (`read`/`write` are the subagent shortcuts; a custom shadowing them
  would break shortcut resolution).
- `description` + body required non-empty; unknown keys → warn, continue;
  `disabled` → skip; duplicate ids last-wins + warn.
- `splitFrontmatter` (~30 lines) duplicated from skills (185-211);
  `internal/skills` untouched.
- `Discover(dirs []string) ([]File, []error)` — recursive fastwalk per
  dir, dirs in given order (later overwrites earlier ids).

### 4.2 Discovery paths — `Options.AgentsPaths` is the single source of truth

New `internal/config/agents_paths.go`:

- `GlobalAgentsDirs() []string` → `[$CRUSH_AGENTS_DIR]` if set else
  `[home.Config()/crush/agents]`.
- `ProjectAgentsDirs(cwd string) []string` → `.crush/agents` under cwd
  and each ancestor up to git root (`worktreeRoot`); git root included.
  `projectAgentSubdirs = []string{".crush/agents"}`.
- `setDefaults` (load.go, mirroring 782-790): append
  `GlobalAgentsDirs()` (skip duplicates) then
  `ProjectAgentsDirs(workingDir)` into `c.Options.AgentsPaths`. User
  `agent-path` values arrive first (JSON/shellconfig before setDefaults)
  → final order: user paths → global defaults → project dirs; last-wins
  = project wins, same as skills.
- New Options field: `AgentsPaths []string json:"agents_paths,omitempty"`
  next to `SkillsPaths` (config.go:503).
- `SetupAgents` and the watcher both read only
  `c.Options.AgentsPaths` — no parallel path lists.

### 4.3 Config merge — `func (c *Config) SetupAgents()` unchanged, log-and-skip

1. Built-in setup as today (value copies into `c.Agents`), plus:
   `coder.Mode = AgentModeAgent`, `plan.Mode = AgentModeAgent`,
   `task.Mode = AgentModeSubagent`; builtins get `BasePrompt = own id`,
   `SystemPrompt = ""`, `SourcePath = ""`.
2. `agents.Discover(c.Options.AgentsPaths)` → parse → validate (model
   syntax via `ParseModelRef` at merge) → resolve `base` post-merge
   (custom-on-custom allowed; visited-set cycle detection; failure →
   skip + warn) → merge last-wins + warn.
3. Reserved ids (`coder/task/plan/read/write`): custom file → skip +
   warn, builtin kept (structural invariant guaranteed).
4. Populate `Agent` fields: `Mode` (default subagent; `primary`→agent;
   `all`→AgentModeAll), `SourcePath`, `BasePrompt` (resolved base agent
   id), `SystemPrompt` (body), `ModelSelection`/`ModelEffort` (from
   parsed model), `AllowedTools` (frontmatter `tools` else inherited from
   base at merge). `Agent` has no `Skills` field — do not add one.
5. Invalid entries → `slog.Warn` + skip; never return an error.
6. `Model` stays `SelectedModelTypeLarge` for customs.

### 4.4 Per-agent model selection

- New fields on `Agent` (all `json:"-"`): `Mode AgentMode`,
  `SourcePath string`, `BasePrompt string`, `SystemPrompt string`,
  `ModelSelection *SelectedModel`, `ModelEffort string`.
- `type AgentMode string` with `AgentModeAgent`, `AgentModeSubagent`,
  `AgentModeAll`.
- `ParseModelRef` (provider.go): first-`/` provider/model, first-`#`
  effort.
- `buildAgentWithModels` (984-1054): when `modelsFn == nil` and
  `agent.ModelSelection != nil`, apply it via a closure returning
  `ModelSet{Large: selectionModel, Small: smallPerIsSubAgent}` where
  `smallPerIsSubAgent` = `c.subAgentModels().Small` if `isSubAgent`
  else `c.mainModels().Small`. Precedence: tool `model` param >
  frontmatter > inherited. Only Large overridden; invalid/unavailable
  → build error (primary: build-skip; subagent: tool error) via
  `buildModelFromSelection` (1258) + `availableModel`/`applyReasoning`.

### 4.5 Prompt composition — one owner for `WithAgentInstructions`

- C6 owns `prompt.WithAgentInstructions(body string) Option` in
  `internal/agent/prompt` (option appends a literal
  `{{.AgentInstructions}}` block, e.g. wrapped `<agent_instructions>`;
  body supplied via `promptData` as template data only — never
  template-parsed).
- C8 owns `newAgentPrompt` in `prompts.go` (method on `*coordinator`,
  agent by value):

  ```go
  func (c *coordinator) newAgentPrompt(agent config.Agent, opts ...prompt.Option) (*prompt.Prompt, error)
  ```

  Prepend order mirrors `newPrompt` (prompts.go:108):
  `opts = append([]prompt.Option{prompt.WithSkills(c.allSkills)}, opts...)`
  then `prompt.WithAgentInstructions(agent.SystemPrompt)`. Base text =
  `promptOrBuiltin(c.promptTexts, agent.BasePrompt)`.
- `buildTaskAgent` (agent_tool.go:123) dispatches:
  `agentCfg.SourcePath != ""` → `newAgentPrompt` +
  `c.skillOverrideOptions()`; else `c.newPrompt("task", ...)` unchanged.

### 4.6 `subagent` tool

- Catalog built fresh per `buildTools` (runs every turn): non-disabled
  customs with `Mode` in {subagent, all} + builtins; shortcuts
  `read`/`write` → `task` first, then custom ids.
- Lazy per-call custom build in the handler (no cache).
- `AgentParams.Model` (already in struct line 27) becomes live:
  `ParseModelRef` → precedence §4.4; invalid → tool error.
- Session title: `cmp.Or(params.Description, agentCfg.Name, "New Agent
  Session")` for customs; builtins unchanged. Effective access for
  customs: `write` iff `AllowedTools` contains `write`/`edit` else
  `read`.
- Plan-mode enforcement via `customReadOnly(a config.Agent) bool`:
  - `a.AllowedTools == nil` → false (nil = all tools, incl. shell/MCP).
  - Else effective tools = `AllowedTools` minus `subagent`, minus
    `question` when non-interactive (mirror `effectiveToolNames` with
    `isSubAgent=true`).
  - True iff every effective tool is in `{glob, grep, read}` (the
    `resolveReadOnlyTools` set). Empty effective set → true.
  - `readOnlyParent(parentID)` && `!customReadOnly(agent)` → refuse at
    call time with a clear error; catalog filtered identically so plan
    pickers never offer unsafe customs.
  - Documented limitation: `shell`-capable customs are refused under
    plan parents even though the built-in task subagent is allowed in
    plan mode; plan can still delegate to the built-in task. Intentional
    strictness.

### 4.7 Reload reconciliation — race-free, generation-gated

Extend exported `UpdateModels(ctx) error` (name/signature unchanged) with
private `reconcilePrimaries(ctx)`:

- Generation gate: keep `lastReconciled map[string]config.Agent` (value
  snapshot). If deep-equal to `cfg.Config().Agents`, skip reconcile
  (UpdateModels runs from many hot paths: backend/config.go:79;
  app.go:302,458,600,658,680). Active-agent model refresh still runs.
- Build outside lock: construct candidates with a local
  `errgroup.Group` (never `c.readyWg`).
- Swap under `agentMu`: replace `c.agents` entries; re-point
  `c.mainAgent`/`c.mainAgentName` directly under the held lock — do NOT
  call `SetMainAgent` (it re-locks). Fallback: active rebuilt →
  re-point; active removed → coder; active build failed → keep previous
  + warn; non-active failed → skip + warn. Failures log-only.
- `IsSessionBusy` fix: wrap the `c.agents` iteration (1673-1679) in
  `agentMu.RLock/RUnlock`; call `subSessionBusy` after releasing.
- `skillKeysMu` fix: move the `c.prompts[name]` read (954) inside the
  lock acquired at 960; all writes to `c.prompts`/`c.skillKeys` hold
  `skillKeysMu`.

### 4.8 Watcher + reload

- `internal/config/agentwatch.go`:

  ```go
  func WatchAgents(ctx context.Context, store *ConfigStore, interval time.Duration, onChange func())
  ```

  Polling 2s; snapshot = mtimes+sizes of files under
  `cfg.Options.AgentsPaths`; detection-only; snapshot refreshed after
  every `onChange`, success or fail (no hot-loop on broken files); ctx
  cancel stops it.
- Started in `app.New` after `setupEvents` using `app.eventsCtx`; cancel
  via `cleanupFunc` in `app.Shutdown`.
- Local `onChange`: `store.ReloadFromDisk()` (→ `setDefaults` →
  `SetupAgents`) → `agent().UpdateModels()` (generation-gated) → fire
  `app.OnConfigChanged` callbacks.
- New `func (a *App) OnConfigChanged(fn func())` registry; backend
  registers → `announceConfigChanged(ws)` (backend/config.go:44).
- Hooks: no `config_reloaded` event; hooks pick up new config lazily via
  the hookRunner getter — only `OnConfigChanged` callbacks fire.

### 4.9 Picker

`mentions.go:196-210`: skip `Mode == AgentModeSubagent`. Customs with
`agent`/`all` appear; `task` disappears (fixes latent bug).

## 5. Interfaces & Dependencies

### 5.1 API surface (value types)

```go
// internal/config
type AgentMode string  // AgentModeAgent, AgentModeSubagent, AgentModeAll
// Agent += Mode AgentMode, SourcePath, BasePrompt, SystemPrompt string,
//          ModelSelection *SelectedModel, ModelEffort string   (all json:"-")
// Config.Agents stays map[string]Agent (value map)
// Options += AgentsPaths []string `json:"agents_paths,omitempty"`
func (c *Config) SetupAgents()                    // unchanged; log-and-skip
func ParseModelRef(s string) (provider, model, effort string, err error)
func GlobalAgentsDirs() []string
func ProjectAgentsDirs(cwd string) []string
func WatchAgents(ctx context.Context, store *ConfigStore, interval time.Duration, onChange func())

// internal/agents  (no config import)
type File struct { ID, Name, Description, Body, Base, Model, Mode string; Tools []string; Disabled bool; SourcePath string }
func Parse(path string, data []byte) (File, error)
func Discover(dirs []string) ([]File, []error)

// internal/agent/prompt   — owner: C6
func WithAgentInstructions(body string) Option     // body = template DATA only

// internal/agent/prompts.go — owner: C8 (agent by value)
func (c *coordinator) newAgentPrompt(agent config.Agent, opts ...prompt.Option) (*prompt.Prompt, error)

// internal/app — owner: C14
func (a *App) OnConfigChanged(fn func())
```

All handlers/helpers take `config.Agent` by value (`cfg.Agents[id]`
already returns a copy; `writeAgentConfig` precedent
agent_tool.go:40-46).

### 5.2 Config option

`optionSpecs` += `"agent-path": {jsonKey: "agents_paths", kind: optList}`
(options.go, next to 254). Without the Options field this is a no-op —
field + setDefaults wiring land in the same commit (C5).

### 5.3 Dependencies

`config` → `agents` (new); `agent` → `config`, `prompt`; `app` →
`config.WatchAgents`, `agent.UpdateModels`; `backend` →
`app.OnConfigChanged`. No new third-party deps.

### 5.4 schema.json

Regenerate with `go run . schema > schema.json` (internal/cmd/schema.go:
15-29 prints to stdout; root file, not embedded). Run after C5 (new
Options field changes reflector output).

## 6. Implementation Tasks

Groups are file-disjoint and sequential across groups; within a group,
commits are parallel-safe.

### Group A (parallel)

**C1 — `ParseModelRef`** · files: `internal/config/provider.go`, test
`internal/config/agent_model_ref_test.go`.
First-`/` provider/model split, first-`#` effort; errors on missing/empty
segments. `"anthropic/claude#high"` → `anthropic, claude, high`.
Commit: `feat: add config.ParseModelRef for provider/model#effort parsing`

**C2 — `internal/agents`** · files: new `internal/agents/agents.go`,
`agents_test.go`.
`splitFrontmatter` dup, `Parse` (schema §4.1; reserved-id flagging left to
config), recursive `Discover`, no config import.
Commit: `feat: add internal/agents markdown frontmatter parser and discovery`

**C3 — path helpers** · files: new `internal/config/agents_paths.go`,
test `agents_paths_test.go`.
`GlobalAgentsDirs`, `ProjectAgentsDirs`, `projectAgentSubdirs` (§4.2).
Helpers only — no setDefaults wiring yet.
Commit: `feat: add global and project custom agent discovery paths`

**C4 — Agent fields + AgentMode** · files: `internal/config/config.go`.
`type AgentMode` + consts; `Agent += Mode, SourcePath, BasePrompt,
SystemPrompt, ModelSelection, ModelEffort` (all `json:"-"`); `SetupAgents`
sets builtin Modes + empty BasePrompt/SystemPrompt/SourcePath (merge
logic lands in C5).
Commit: `feat: add custom agent mode and prompt fields to config.Agent`

**C6 — `WithAgentInstructions`** · files:
`internal/agent/prompt/prompt.go`, `prompt_test.go`.
Option + `promptData.AgentInstructions`; body template-data only (sole
owner).
Commit: `feat: add prompt option for custom agent instructions`

### Group B (parallel; depends A)

**C5 — Options.AgentsPaths + setDefaults + SetupAgents merge** · files:
`internal/config/config.go` (Options field + `SetupAgents` merge),
`internal/config/load.go` (`setDefaults` block after 790),
`internal/shellconfig/options.go` (`agent-path` spec), tests
`agent_merge_test.go`, `shellconfig_option_test.go`.
Field + option spec + setDefaults append (user→global→project) + merge
per §4.3 (log-and-skip, reserved ids, cycle detection, `ParseModelRef` at
merge). `SetupAgents` signature untouched.
Commit: `feat: merge markdown custom agents via agents_paths option`

**C7 — ModelSelection in builder** · files: `internal/agent/coordinator.go`
(`buildAgentWithModels` 984-1054 only), test in `coordinator_test.go`.
Apply when `modelsFn == nil && agent.ModelSelection != nil`;
`ModelSet{Large: sel, Small: isSubAgent ? subAgentModels().Small :
mainModels().Small}`; errors via `buildModelFromSelection` (1258).
Commit: `feat: apply per-agent model selection when no caller override`

**C9 — Picker filter** · files: `internal/ui/model/mentions.go` (196-210).
Skip `Mode == AgentModeSubagent`.
Commit: `fix: exclude subagent-mode agents from mention picker`

### Group C (depends B)

**C8 — `newAgentPrompt` + custom primaries** · files:
`internal/agent/prompts.go`, `internal/agent/coordinator.go`
(`NewCoordinator` 252-343, `buildTaskAgent` dispatch), tests
`prompts_test.go`.
`newAgentPrompt(config.Agent, ...)` prepends `WithSkills(c.allSkills)`
then `WithAgentInstructions(agent.SystemPrompt)`; base text
`promptOrBuiltin(c.promptTexts, agent.BasePrompt)`; register `Mode` in
{agent, all} customs in `c.agents` using real fields
`SystemPrompt`/`BasePrompt`/`SourcePath`.
Commit: `feat: build custom primary agents from markdown instructions`

### Group D (depends C)

**C10 — named subagent resolution** · files: `internal/agent/agent_tool.go`,
`internal/agent/coordinator.go` (`buildTools` catalog), tests.
Catalog from `cfg.Agents` by value; shortcuts → `task` → custom ids; lazy
per-call build; title `cmp.Or(Description, Name, "New Agent Session")`;
access write-if-writes; plan-mode catalog filter via `customReadOnly`
(§4.6).
Commit: `feat: resolve named custom subagents in the subagent tool`

### Group E (depends D)

**C11 — tool `model` param** · files: `internal/agent/agent_tool.go`,
`internal/agent/coordinator.go` (`buildAgentWithModels` call-site
adjustments only), verify `templates/agent_tool.md` wording, tests.
Live `AgentParams.Model` → `ParseModelRef` → precedence §4.4; invalid →
tool error.
Commit: `feat: honor model parameter on subagent tool calls`

### Group F (depends E; serialized after C11)

**C13 — reconcilePrimaries + lock fixes** · files:
`internal/agent/coordinator.go` (`UpdateModels`, new
`reconcilePrimaries`, `IsSessionBusy` RLock, `refreshSkillPrompt` lock
fix), tests + race.
Generation gate → build with local errgroup → swap under `agentMu`
re-pointing `mainAgent`/`mainAgentName` directly → fallback coder →
log-only failures; `skillKeysMu` covers all `c.prompts`/`c.skillKeys`
access.
Commit: `feat: reconcile custom primary agents on config changes`

### Group G (depends F)

**C14 — watcher + OnConfigChanged** · files: new
`internal/config/agentwatch.go` + test; `internal/app/app.go` (`app.New`,
`Shutdown`, `OnConfigChanged`, local onChange); `internal/backend/config.go`
(register → `announceConfigChanged`).
`WatchAgents(ctx, *ConfigStore, interval, onChange)`; 2s polling over
`Options.AgentsPaths`; snapshot-after-every-onChange.
Commit: `feat: watch custom agent files and hot-reload config`

### Group H (depends G)

**C15 — docs + example + schema** · files: `docs/config/README.md`, new
`docs/config/examples/agents/reviewer.md`, regenerate `schema.json` via
`go run . schema > schema.json`.
Frontmatter schema, paths/precedence, reserved ids, plan-mode strictness
limitation (shell/MCP customs refused under plan parent), reload
semantics, no `config_reloaded` hook, deferred follow-ups.
Commit: `docs: document custom agents from markdown`

**Deferred**: background dispatch rehydration → follow-ups list.

## 7. Acceptance Criteria

1. `.md` files under `$CRUSH_AGENTS_DIR`, `~/.config/crush/agents`,
   `<gitroot>/.crush/agents` + cwd ancestors load via
   `Options.AgentsPaths` (single source of truth for both `SetupAgents`
   and watcher); invalid files skipped with warnings; zero agent files →
   clean start; `SetupAgents()` signature unchanged (no error return).
2. Reserved ids `coder/task/plan/read/write` always present,
   non-disabled, never shadowed; custom collisions skipped + warn.
3. Custom `mode: primary`/`all` selectable as primaries; picker excludes
   `mode: subagent` (and no longer lists `task`).
4. `subagent` tool invokes customs by id; title
   `cmp.Or(description, name, "New Agent Session")`.
5. Frontmatter `model` applies only when no tool `model` param; param
   wins; Small slot = `subAgentModels().Small`/`mainModels().Small` per
   `isSubAgent`; invalid → tool error (subagent) / build-skip (primary).
6. Plan parent: custom refused unless `customReadOnly` (effective tools
   subset of `{glob,grep,read}`, `AllowedTools` non-nil); `shell`/MCP
   customs refused (documented); catalog filtered identically.
7. Customs receive `prompt.WithSkills(c.allSkills)` + instructions; body
   is template data (literal `{{` survives); built-in prompts
   byte-identical.
8. Editing an agent `.md` → reload within ~2s+interval; generation-gated
   reconcile: added/changed/removed primaries handled, active re-pointed
   under `agentMu` without calling `SetMainAgent`, removed-active falls
   back to coder, failures log-only; server mode gets `ConfigChanged`.
9. Concurrency: `IsSessionBusy` reads `c.agents` under `agentMu.RLock`;
   no `c.readyWg` growth during Wait (local errgroup); no `c.prompts`
   access outside `skillKeysMu`.
10. `schema.json` regenerated (`go run . schema > schema.json`) and
    includes `agents_paths`.
11. Backward compat: read/write shortcuts, empty-subagent task behavior,
    built-in prompts, `taskAgents` construction unchanged; `task test`,
    `task test:race`, `task lint` pass.

## 8. Testing Strategy

(Listed only — not run.)

- **Unit**: `ParseModelRef` table; `agents.Parse` (valid/invalid, id
  rules, defaults, unknown keys, disabled, reserved ids returned but
  skipped by config); `agents.Discover` (recursion, order, last-wins);
  `GlobalAgentsDirs`/`ProjectAgentsDirs` (env override, git root,
  ancestors); `setDefaults` `AgentsPaths` ordering (user→global→project,
  dedup); `SetupAgents` merge (dup ids, reserved ids, invariant, base +
  cycle, no error return); `buildAgentWithModels` ModelSelection + Small
  inheritance; `newAgentPrompt` (WithSkills + WithAgentInstructions +
  `{{` literal); `subagent` resolution (shortcuts, custom, unknown, plan
  `customReadOnly` matrix: nil tools / shell / grep-only / empty);
  `reconcilePrimaries` (generation gate no-op, add/remove/active-rebuild/
  fallback, build-fail keep-old); `IsSessionBusy` under concurrent
  reconcile; `WatchAgents` (detect, no hot-loop, ctx cancel, reads
  `Options.AgentsPaths`); picker filter; `shellconfig` `agent-path`
  optList.
- **Integration**: `task test`; `task test:race` MANDATORY (C13/C14:
  reconcile + IsSessionBusy + skillKeysMu + watcher); VCR unchanged.
- **Lint/format**: `task lint` (incl. `lint:log`), `gofumpt -w .`.
- **Edge cases**: empty body/description; filename vs `name` mismatch;
  unavailable model at build; `base:` → disabled/custom cycle; concurrent
  reload mid-session; missing dirs; `CRUSH_AGENTS_DIR` empty; reserved-id
  filename (`coder.md`).

## 9. Risks & Decisions

| Risk/Question | Decision |
|---|---|
| Missing Agent fields / AgentMode | Added in C4 (all `json:"-"`); C8 uses real field names |
| Value map not pointer | All signatures take `config.Agent` by value |
| Dropped `agent-path` option | `Options.AgentsPaths` + setDefaults + spec in one commit (C5); sole source for discovery and watcher |
| Reconcile races/deadlock | `IsSessionBusy` RLock; direct re-point under held lock (no `SetMainAgent`); local errgroup; `skillKeysMu` |
| `Store` vs `ConfigStore` | `WatchAgents(ctx, store *ConfigStore, ...)` |
| C11/C13 collision | Serialized groups E then F |
| Background rehydration | Deferred — no production caller + id absent from `AgentDispatchParams` |
| WithAgentInstructions owner | C6 defines in prompt pkg; C8 only composes; body template-data only |
| Small inheritance | Explicit `ModelSet{Large: sel, Small: isSubAgent ? subAgentModels().Small : mainModels().Small}` |
| schema | `go run . schema > schema.json` in C15 |
| Wasted rebuilds | Generation gate via `lastReconciled` deep-equal; skip when unchanged |
| Approximate plan check | `customReadOnly` over effective tools vs `{glob,grep,read}`; nil AllowedTools → refuse; documented strictness |
| Import cycle | `internal/agents` has no config import; model syntax validated at config merge |
| `task`/`read`/`write` missing breaks tools | Reserved-id skip + invariant |
| Remote client divergence | Accepted v1; proto shipping = follow-up |
| Hooks on reload | Lazy getter; only `OnConfigChanged` fires; documented |
| `skills` frontmatter key | Dropped in v1 (Agent has no Skills field; adding one is scope creep) |
| DeepEqual cost | Small maps, gated; reload/UpdateModels frequency only |

## 10. Handoff Instructions

1. Order: A (C1∥C2∥C3∥C4∥C6) → B (C5∥C7∥C9) → C (C8) → D (C10) → E
   (C11) → F (C13) → G (C14) → H (C15). Groups are file-disjoint; C11 and
   C13 must NOT run in parallel (both touch `coordinator.go`). One
   focused commit each; semantic messages as listed.
2. Hard rules: no `go build/test/vet/run` during implementation on this
   device (too slow); `SetupAgents()` keeps its exact signature; no
   `AgentID` on `subAgentParams`; do not wire dead
   `AgentDispatchParams.Model`; do not touch `internal/skills`; no
   fsnotify; C1 stays in `provider.go`.
3. Use corrected line refs from §3 (re-grep before editing — HEAD may
   drift). Comment style: capital, period, 78 cols, no noise comments;
   gofumpt.
4. After each group: `gofumpt -w .`. Before landing: `task test`,
   `task test:race` (mandatory — C13/C14 are concurrency-sensitive),
   `task lint`. Optionally `./scripts/check-build-tags.sh --vet-only` (no
   tags touched).
5. C15: regenerate schema with `go run . schema > schema.json` after
   C5's Options field exists; verify `agents_paths` present.
6. Backward-compat checklist: read/write shortcuts resolve to task; empty
   subagent = task; built-in prompt output unchanged; picker still shows
   coder/plan; `taskAgents` never missing `task`; `IsSessionBusy` tests
   (`session_busy_test.go`, `interrupted_tool_call_test.go`) still pass.
7. Follow-ups to list in the PR but NOT implement: background dispatch
   rehydration for custom ids; diagnostics UI; `/agents` UI; local TUI
   refresh cosmetics; proto shipping of agent defs; `base: none`; `tools`
   capability aliases; `temperature`/`top_p`; `skills` frontmatter key.
