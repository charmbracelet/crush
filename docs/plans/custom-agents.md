# Custom Agents from Markdown

> Status: implemented (v1). The optional diagnostics work in §4.8 and the
> other follow-ups remain **NOT done**; see
> `custom-agents-implementation.md` §2.
>
> Goal: let users define named agents in
> `~/.config/crush/agents/*.md` (and a project-local equivalent), with
> YAML frontmatter for `name`, `description`, `mode`, and `model`, and let
> the LLM launch a named subagent through the existing `subagent` tool.

## 1. What exists today

The delegation machinery is already substantial; the missing piece is a
file-backed agent registry.

- **Agents are runtime-only.** `config.Config.Agents` is `json:"-"`
  (`internal/config/config.go:992`) and is rebuilt by
  `(*Config).SetupAgents()` (`config.go:1326-1366`) with exactly
  `coder`, `task`, and `plan`. There is no disk discovery.
- **Agent model is a slot, not a reference.** `config.Agent.Model` is a
  `SelectedModelType` (`large`/`small`, `config.go:921`). The coordinator
  ignores it when building models and always uses the shared main or
  subagent set (`coordinator.go:1009-1016`).
- **`subagent` is access-based, not name-based.** `AgentParams.Agent`
  accepts only `read`/`write` (`internal/agent/agent_tool.go:21-35`),
  resolved by `resolveSubAgent` (`agent_tool.go:66-75`) against two
  pre-built task variants (`taskAgents`, `agent_tool.go:81-108`).
- **The tool description is static.** It is the embedded
  `templates/agent_tool.md` passed to `fantasy.NewParallelAgentTool`
  (`agent_tool.go:18-19`, `140-142`). The model has no catalog of
  available agents.
- **A reusable per-model build path exists.** `buildModelFromSelection`
  (`coordinator.go:1277-1336`), `overrideModel` (`shared_models.go:54-123`),
  and the `modelsFn func() ModelSet` injection point
  (`coordinator.go:1003-1016`) already support running an agent on an
  arbitrary provider/model. This is what per-agent `model:` should reuse.
- **A markdown + YAML precedent exists.** `internal/skills/skills.go`
  parses `---` frontmatter with `gopkg.in/yaml.v3` (`skills.go:167-211`),
  discovers files with `fastwalk` (`skills.go:222-296`), dedupes last-wins,
  and keeps per-file diagnostics. Custom agents should copy this shape.
- **Config directory helpers exist.** The global config dir is
  `filepath.Dir(config.GlobalConfig())` (`internal/config/load.go:1355-1361`),
  normally `~/.config/crush`. `GlobalSkillsDirs` (`load.go:1505-1536`) and
  `ProjectSkillsDir` (`load.go:1554-1569`) are the model for agent dirs.
- **Reload already funnels through `SetupAgents`.** It is called from
  `config.Load` (`load.go:391`), `ConfigStore` reload paths
  (`store.go:320-328`), and workspace/UI reloads. Loading agents inside
  `SetupAgents` makes every path pick them up.

opencode v2.4.4 (at `~/opencode`) implements the same feature: markdown
under `{agent,agents}/**/*.md` is parsed into ordinary `agents.<id>`
documents (`packages/core/src/config/plugin/agent.ts:22-195`), merged into
an `Agent` registry, and the `subagent` tool lists available agents in its
description (`packages/core/src/tool/plugin/subagent.ts:211-238`). This
plan adapts that design to Crush's existing coordinator and `subagent`
tool.

## 2. File format and locations

### Locations

```text
~/.config/crush/agents/*.md          # global, all projects
<project>/.crush/agents/*.md         # project-local
<git-root>/.crush/agents/*.md        # project-local, found upward
```

`$CRUSH_AGENTS_DIR`, when set, replaces the global directory, mirroring
`$CRUSH_SKILLS_DIR`. Additional directories may be supplied through
`options.agents_paths` in `crushrc`/`crush.json`.

Precedence (later wins on the same id):

```text
built-in coder/task/plan  <  global  <  project
```

### Frontmatter schema

```md
---
name: reviewer
description: Reviews changes for correctness and regressions
mode: subagent
model: anthropic/claude-sonnet-4-5#high
base: task
tools:
  - read
  - glob
  - grep
---

Review the current changes. List findings in severity order with file and
line references. Do not edit files.
```

| Field | Required | Meaning |
|---|---|---|
| `name` | no | Agent id. Defaults to the filename without `.md`. Must be unique after merge. |
| `description` | recommended | Shown to the model in the subagent catalog and in the UI. |
| `mode` | no | `agent` (primary), `subagent`, or `all`. `primary` is accepted as an alias for `agent`. Default: `subagent`. |
| `model` | no | `provider/model-id` or `provider/model-id#effort`. The first `/` separates provider from model; the model id may contain `/`. `#effort` is a reasoning effort level, or `on`/`off` for models that only toggle thinking. Absent means inherit (main model for primary, subagent model for subagents). |
| `base` | no | Prompt scaffold: `coder`, `task`, or `plan`. Defaults to `task` for `subagent`, `coder` for `agent`/`all`. |
| `tools` | no | Explicit allowed tool list. Absent defaults to the read-only task tool set for subagents and the coder tool set for primary agents. |
| `disabled` | no | Skips the definition. |

The markdown body is the agent's instructions. It is appended to the
chosen base prompt (see 4.3), so the agent still gets Crush's standard
environment, tool, and reporting scaffolding.

### Mode semantics

- `agent`: can be selected as the session's main agent (via the existing
  agent picker / `SetMainAgent`) and is not offered to the `subagent`
  tool.
- `subagent`: only callable through the `subagent` tool. Not selectable
  as a main agent.
- `all`: both.

### Model format

A model reference is `provider/model-id` with an optional `#effort`
suffix:

```text
anthropic/claude-sonnet-4-5#high
openrouter/openai/gpt-5#minimal
ollama/qwen3#on
```

Parsing rules:

- Split the effort at the first `#`. Model ids may contain `/` but not
  `#`.
- Split the remainder at the first `/`: the left side is the provider,
  everything after it is the model id.
- The effort is either a reasoning effort level the model exposes
  (`low`, `medium`, `high`, or whatever the catalog lists) or `on`/`off`
  for a model that only toggles thinking.

Add `config.ParseModelRef`:

```go
type ModelRef struct {
    Provider string
    Model    string
    Effort   string // raw text after '#', empty when absent
}

func ParseModelRef(s string) (ModelRef, error) {
    ref, effort, _ := strings.Cut(s, "#")
    provider, modelID, ok := strings.Cut(ref, "/")
    if !ok || provider == "" || modelID == "" {
        return ModelRef{}, fmt.Errorf("model must be provider/model-id or provider/model-id#effort")
    }
    if effort != "" && strings.Contains(effort, "#") {
        return ModelRef{}, fmt.Errorf("model effort must not contain '#'")
    }
    return ModelRef{Provider: provider, Model: modelID, Effort: effort}, nil
}
```

This matches the first-slash split already used by
`shellconfig.splitProviderModel` (`internal/shellconfig/model.go:54-62`)
and opencode's `providerID/modelID#variant` format
(`packages/schema/src/model.ts:20-45`). Effort validation reuses the
existing `reasoningOptions` and `applyReasoning` helpers in
`internal/agent/agent_dispatch_model.go:84-113`, so a model that takes
`on`/`off` is handled the same way as a dispatch-time override.

## 3. New package: `internal/agents`

Keep this package free of `internal/config` imports so `config` can import
it without a cycle. It owns parsing and discovery only.

```go
package agents

type Mode string

const (
    ModeAgent    Mode = "agent"
    ModeSubagent Mode = "subagent"
    ModeAll      Mode = "all"
)

type Definition struct {
    Name         string   `yaml:"name"`
    Description  string   `yaml:"description"`
    Mode         Mode     `yaml:"mode"`
    Model        string   `yaml:"model"`
    Base         string   `yaml:"base"`
    Tools        []string `yaml:"tools"`
    Disabled     bool     `yaml:"disabled"`

    Instructions string `yaml:"-"`
    Path         string `yaml:"-"`
}

func Parse(path string) (*Definition, error)
func ParseContent(content []byte) (*Definition, error)
func Discover(paths []string) ([]*Definition, []*Diagnostic)
```

Implementation notes:

- Reuse the `splitFrontmatter` logic from `internal/skills/skills.go`
  (`skills.go:184-211`). Either extract it into a tiny
  `internal/frontmatter` helper used by both packages, or duplicate the
  ~30 lines to avoid touching the skills package. Prefer the shared
  helper only if it stays small.
- `ParseContent` normalizes CRLF/BOM, unmarshals the frontmatter with
  `gopkg.in/yaml.v3`, trims the body into `Instructions`, and sets
  `Path`.
- Validate: non-empty id after defaulting; id matches
  `^[a-zA-Z0-9][a-zA-Z0-9_-]*$`; mode is one of the accepted values;
  `model`, if set, parses as `provider/model-id` or
  `provider/model-id#effort`; `base`, if set, is one of
  `coder|task|plan`; tool names are validated later by `config`
  against `allToolNames()`.
- `Discover` walks each path with `fastwalk` like
  `skills.DiscoverWithStates`, ignores missing directories, sorts by
  path, and returns diagnostics instead of failing the whole load.
  Duplicate ids keep the last definition, and `Discover` is called with
  directories already ordered lowest to highest priority.

## 4. Design

### 4.1 Config changes

Add to `config.Options` (`config.go:500-542`):

```go
AgentsPaths []string `json:"agents_paths,omitempty" jsonschema:"description=Paths to directories containing agent markdown files"`
```

In `setDefaults` (`load.go:728-794`), mirror the skills block:

```go
for _, dir := range GlobalAgentsDirs() {
    if !slices.Contains(c.Options.AgentsPaths, dir) {
        c.Options.AgentsPaths = append(c.Options.AgentsPaths, dir)
    }
}
c.Options.AgentsPaths = append(c.Options.AgentsPaths, ProjectAgentsDirs(workingDir)...)
```

Add helpers next to `GlobalSkillsDirs`/`ProjectSkillsDir`:

```go
func GlobalAgentsDirs() []string {
    if dir := os.Getenv("CRUSH_AGENTS_DIR"); dir != "" {
        return []string{dir}
    }
    return []string{filepath.Join(home.Config(), appName, "agents")}
}

func ProjectAgentsDirs(workingDir string) []string {
    // <workingDir>/.crush/agents plus the git-root equivalent,
    // deduplicated, like ProjectSkillsDir.
}
```

Extend `config.Agent` (`config.go:914-935`) with runtime-only fields:

```go
type Agent struct {
    // existing fields...
    Model       SelectedModelType `json:"model"`

    // Custom agent fields. json:"-" because Agents itself is not persisted.
    Mode           AgentMode       `json:"-"`
    ModelSelection *SelectedModel  `json:"-"` // explicit provider/model override
    ModelEffort    string          `json:"-"` // raw text after '#' in model:
    SystemPrompt   string          `json:"-"` // markdown body
    BasePrompt     string          `json:"-"` // coder|task|plan
    SourcePath     string          `json:"-"`
}
```

Keep `Model` for backward compatibility (UI, tool attribution, and the
existing large/small behavior). For custom agents set `Model` to
`SelectedModelTypeLarge` and populate `ModelSelection` when `model:` is
present.

Modify `SetupAgents` (`config.go:1326-1366`):

1. Build the three built-ins exactly as today.
2. `defs, diagnostics := agents.Discover(c.Options.AgentsPaths)`.
3. Convert each definition to a `config.Agent`, applying defaults:
   - `ID`/`Name` from `def.Name`.
   - `Description` from the frontmatter.
   - `Mode` normalized (`primary` -> `agent`, empty -> `subagent`).
   - `ModelSelection` and `ModelEffort` from `ParseModelRef(def.Model)`
     when set.
   - `SystemPrompt` from `def.Instructions`.
   - `BasePrompt` from `def.Base`, defaulted by mode.
   - `AllowedTools`: `def.Tools` if present, otherwise
     `resolveTaskTools(allowedTools)` for subagents and `allowedTools`
     for primary agents, filtered through `resolveAllowedTools` so
     `options.disabled_tools` still applies.
   - `AllowedMCP`: empty map for subagents (no MCPs, like `task`), nil
     for primary agents.
   - `ContextPaths`: `c.Options.ContextPaths`.
4. Merge into the map by id, so a custom definition can override a
   built-in (document this). Skip disabled and invalid definitions, and
   log a warning with the file path.
5. Store diagnostics on the config (or a package-level snapshot) for
   future UI display, following `skills.SkillState`.

`SetupAgents` has no error return today. Keep it that way: bad files are
logged and skipped, consistent with skills discovery.

### 4.2 Per-agent model

In `buildAgentWithModels` (`coordinator.go:1003-1073`), when
`agent.ModelSelection != nil`, build through the existing override
machinery instead of the shared set. Resolve the effort first with the
same helpers the dispatch path uses:

```go
if agent.ModelSelection != nil {
    sel := *agent.ModelSelection
    if agent.ModelEffort != "" {
        catwalkModel, refusal := c.availableModel(sel)
        if refusal != "" {
            return nil, errors.New(refusal)
        }
        if refusal := applyReasoning(&sel, catwalkModel, agent.ModelEffort); refusal != "" {
            return nil, errors.New(refusal)
        }
    }
    entry, err := c.overrideModel(sel)
    if err != nil {
        return nil, err
    }
    modelsFn = func() ModelSet {
        m := entry.current(c)
        return ModelSet{Large: m, Small: c.subAgentModels().Small}
    }
}
```

`applyReasoning` (`agent_dispatch_model.go:94-113`) validates the effort
against the model's exposed levels, or maps `on`/`off` to the thinking
toggle. An invalid effort is a configuration error for a primary agent
and a tool error for a subagent, and the message lists the accepted
values, exactly like the dispatch override.

`overrideModel.current` already rebuilds when `modelsGen` changes, so
`UpdateModels` keeps custom agents current without new invalidation code.
Use the same small model selection for both primary and subagent custom
agents (or the subagent small model for subagents; pick one and document).

The existing tool-call `model` override (`AgentDispatchParams.Model` plus
its separate `Reasoning`) must win over the frontmatter model. Resolve it
first, then fall back to `agent.ModelSelection`/`ModelEffort`, then to the
inherited set.

### 4.3 Prompt composition

Custom markdown must not be concatenated into a Go template naively,
because a body containing `{{` would break parsing. Add one prompt
option and one data field:

```go
// internal/agent/prompt/prompt.go
func WithAgentInstructions(s string) Option
// PromptDat gains:
AgentInstructions string
```

Then build a custom prompt by appending a literal block to the chosen
base template:

```go
base := agentCfg.BasePrompt // coder|task|plan
text := promptOrBuiltin(c.promptTexts, base)
if agentCfg.SystemPrompt != "" {
    text += "\n\n<agent_instructions>\n{{.AgentInstructions}}\n</agent_instructions>"
    opts = append(opts, prompt.WithAgentInstructions(agentCfg.SystemPrompt))
}
opts = append([]prompt.Option{prompt.WithSkills(c.allSkills)}, opts...)
pr, err := prompt.NewPrompt(agentCfg.ID, text, opts...)
```

Add a coordinator helper `newAgentPrompt(agentCfg config.Agent, opts ...)`
and use it for both primary custom agents and custom subagents. The
existing `newPrompt`/`buildTaskAgent` paths stay for built-ins.

Why append instead of replace: the base template supplies the environment
block, tool guidance, context files, skills, and the subagent reporting
contract. The body refines behavior without making every author
reimplement that scaffolding. A future `base: none` could allow a full
replacement.

### 4.4 Coordinator: primary custom agents

`NewCoordinator` (`coordinator.go:254-345`) currently builds `coder` and
`plan` into `c.agents`. Extend the loop:

```go
for id, agentCfg := range c.cfg.Config().Agents {
    if id == config.AgentCoder || id == config.AgentPlan { continue }
    if agentCfg.Disabled || agentCfg.Mode == config.AgentModeSubagent { continue }
    pr, err := c.newAgentPrompt(agentCfg, c.skillOverrideOptions()...)
    if err != nil { log; continue }
    built, err := c.buildAgent(ctx, &c.readyWg, pr, agentCfg, false)
    if err != nil { log; continue } // do not brick startup on one bad agent
    c.agents[id] = built
    c.prompts[id] = pr
}
```

Sort ids before building so prompt/tool construction order is
deterministic. `SetMainAgent` (`coordinator.go:363-373`) then works
unchanged. `updateAgentModels` (`coordinator.go:1785-1801`) already looks
up `cfg.Agents[name]` and rebuilds tools, so it works for custom primary
agents too.

The UI agent picker (`internal/ui/model/mentions.go:196-210`) iterates
`cfg.Agents` and skips `Disabled`. Update it to also skip
`Mode == subagent` so subagent-only definitions do not appear as main
agents. This also fixes the existing case where `task` is listed but not
present in `c.agents`.

### 4.5 Coordinator: named subagents

Add a cache and a builder:

```go
// keyed by agent id; invalidated when modelsGen changes.
subagents *csync.Map[string, *customSubAgent]

func (c *coordinator) customSubAgent(ctx context.Context, id string) (SessionAgent, error) {
    cfg, ok := c.cfg.Config().Agents[id]
    if !ok { return nil, fmt.Errorf("unknown agent %q", id) }
    if cfg.Mode == config.AgentModeAgent {
        return nil, fmt.Errorf("agent %q is not a subagent", id)
    }
    // build once per modelsGen, using newAgentPrompt + buildAgentWithModels(..., true, modelsFn)
}
```

Reuse `buildTaskAgent`'s shape (`agent_tool.go:123-132`): build the prompt
with `WithWorkingDir` and `WithCanWrite(canWrite)`, then
`buildAgentWithModels(ctx, ready, pr, agentCfg, true, modelsFn)`. Set
`canWrite` from whether the effective tool list contains `write` or
`edit`.

### 4.6 `subagent` tool changes

`internal/agent/agent_tool.go`:

- Update `AgentParams.Agent`'s description to name configured agents and
  say that `read`/`write` remain as built-in shortcuts.
- Build a catalog at tool construction time from `cfg.Agents`, filtered
  to `Mode != agent`, not `Disabled`, and, when the parent is `plan`,
  to agents whose effective tools are read-only. Append it to the
  embedded description:

  ```text
  Available subagents:
  - reviewer: Reviews changes for correctness and regressions
  - planner: Breaks work into an ordered implementation plan
  ```

- Resolve the parameter in the handler:
  - empty -> built-in `task` read variant (current default);
  - `read`/`write` -> built-in task variants (backward compatible);
  - otherwise -> `c.customSubAgent(ctx, params.Agent)`.
- Reject a custom agent when the parent is `plan` and the agent can
  write, with a clear message. Keep `readOnlyParent` as the switch.
- Pass the resolved agent id into `subAgentParams` (add an `AgentID`
  field next to `Agent`) so naming, reports, and session titles can use
  it. `runSubAgent` (`coordinator.go:2040-2085`) otherwise needs no
  change: it already runs any `SessionAgent` on its own model.

Keep the built-in `read`/`write` variants exactly as they are. This
avoids breaking the current tool contract and lets existing prompts keep
working.

### 4.7 Reload and watching

Because loading lives in `SetupAgents`, every existing reload path picks
up edited agent files. If the config watcher does not already watch the
agents directory, add `Options.AgentsPaths` to the watched set next to
`Options.SkillsPaths`. A changed agent file should trigger the same
reload that rebuilds the coordinator, so `NewCoordinator` re-reads the
merged `cfg.Agents`.

### 4.8 Diagnostics (optional, follow-up)

Mirror `skills.SkillState` with an `agents.Diagnostic` list exposed on
the config/workspace. Surface parse errors in the existing `/agents`
command or a status dialog. This is not required for the first working
version; invalid files can simply log and be skipped.

## 5. Implementation checklist

Phase 1: parsing and config

- [ ] Add `internal/agents` (`Definition`, `Parse`, `Discover`,
      diagnostics) with tests for frontmatter, defaults, model parsing,
      and last-wins discovery.
- [ ] Add `config.ParseModelRef` and tests (first-slash split, slashes in
      model ids, `#effort` suffix, invalid input).
- [ ] Add `Options.AgentsPaths`, `GlobalAgentsDirs`, `ProjectAgentsDirs`,
      and the `setDefaults` wiring.
- [ ] Extend `config.Agent` with `Mode`, `ModelSelection`, `ModelEffort`,
      `SystemPrompt`, `BasePrompt`, `SourcePath`.
- [ ] Merge discovered definitions in `SetupAgents`, including tool and
      MCP defaults and disabled filtering.

Phase 2: coordinator and prompts

- [ ] Add `prompt.WithAgentInstructions` and `PromptDat.AgentInstructions`.
- [ ] Add `newAgentPrompt` and use it for custom agents.
- [ ] Build custom primary agents in `NewCoordinator` and register them in
      `c.agents`; update the UI picker filter.
- [ ] Apply `ModelSelection` and `ModelEffort` through `availableModel`,
      `applyReasoning`, and `overrideModel` in `buildAgentWithModels`.

Phase 3: subagent tool

- [ ] Add the custom subagent cache/builder.
- [ ] Extend `AgentParams` handling and append the catalog to the tool
      description.
- [ ] Enforce plan-mode read-only subagents.
- [ ] Add `AgentID` to `subAgentParams` and use it for display/report
      metadata where useful.

Phase 4: polish

- [ ] Watch agents directories for reload.
- [ ] Add diagnostics to the UI.
- [ ] Document the feature in `docs/` and add an example agent file.

## 6. Tests

- `internal/agents`: parse valid/invalid frontmatter, missing body,
  CRLF/BOM, default mode/base, nested and duplicate ids, missing dirs,
  model parse errors.
- `internal/config`: `ParseModelRef` including `#effort`; `SetupAgents`
  merges built-ins and custom definitions, honors `disabled_tools`,
  applies subagent vs primary tool defaults, and lets project override
  global.
- `internal/agent`:
  - a custom subagent is built with its frontmatter model and effort and
    run through the existing `subagent` tool;
  - an invalid `#effort` is rejected with the model's accepted levels;
  - `on`/`off` sets the thinking toggle for a toggle-only model;
  - the catalog appears in the tool description and excludes primary and
    disabled agents;
  - `read`/`write` still select the built-in task variants;
  - plan mode rejects a writable custom subagent;
  - a custom primary agent can be selected with `SetMainAgent` and runs
    on its configured model;
  - `UpdateModels` refreshes a custom agent's model.
- Use the existing mock-provider pattern from `AGENTS.md` for model tests,
  and `t.Tempdir()` for agent directories.

## 7. Decisions and edge cases

- **Default mode is `subagent`.** It makes the new directory safe to
  populate: a file does not silently join the main agent picker. Set
  `mode: agent` (or `all`) to expose one as primary. opencode defaults to
  primary; this is a deliberate Crush difference and is documented.
- **Body appends, it does not replace.** Keeps Crush's tool/environment
  scaffolding. A later `base: none` can opt into full replacement.
- **Custom ids may override built-ins.** This matches opencode and lets a
  user tune `task`/`plan`. Built-in `coder` must always exist for
  `NewCoordinator`; if a custom definition breaks it, keep the built-in.
- **Bad files do not brick startup.** Log, skip, and keep the built-in
  agent set. Model errors for a custom primary agent surface when it is
  selected; model errors for a subagent surface as a tool error.
- **Plan mode cannot delegate writes.** A `plan` parent may only launch
  custom subagents whose tools are read-only. This preserves the existing
  `readOnlyParent` promise (`agent_tool.go:56-62`).
- **Tool call model override wins.** Precedence is tool `model`/`reasoning`
  > frontmatter `model`/`#effort` > inherited model.
- **No nested subagent fan-out.** `effectiveToolNames` already strips the
  `subagent` tool from subagents (`coordinator.go:1132-1133`); custom
  subagents inherit that rule.

## 8. Open questions

- Should `tools` accept capability aliases (`readonly`, `all`) in
  addition to explicit tool names?
- Should a custom `agent` also be allowed to declare `temperature` or
  `top_p`? The model-selection plumbing supports them; the frontmatter
  schema does not yet expose them.
- Should project agent directories be searched upward from the working
  directory to the git root (like `ProjectSkillsDir`), or only the
  working directory?
- Do we want a `/agents` management UI in the same phase, or defer it as
  the existing plans suggest?
