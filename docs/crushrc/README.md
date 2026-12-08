# crushrc: Bash-Based Configuration (Developer Guide)

This document explains how `crushrc` works internally and where to change
things when adding or modifying a config builtin. It is written for
developers; user-facing documentation lives in
[`docs/config/README.md`](../config/README.md) and `README.md`.

> Line numbers in this document are anchors, not contracts: prefer searching
> for the named symbol when the code has moved.

## TL;DR

- A `crushrc` is a **Bash script** executed by Crush's embedded `mvdan/sh`
  interpreter (the same one used by the shell tool and hooks), not by an
  external `/bin/bash`.
- Builtins (`provider`, `model`, `mcp`, `lsp`, `permissions`, `hook`, `option`, `keybind`)
  mutate a `ConfigBuilder` stored on the shell context. The builder is
  marshaled into **one JSON object** and deep-merged with the JSON config
  layers (later layers win).
- Builtins are **no-ops during normal bash-tool execution**: without the
  builder on the context, every handler returns `nil` immediately.
- Adding a builtin = add a `.go` file in `internal/shellconfig/`, register it
  in `init()` in `register.go`, and add tests in both `internal/shellconfig/`
  (JSON emitted) and `internal/config/` (typed `Config` after the full
  discovery/merge pipeline).

## User-facing model

```bash
# Example crushrc (from README.md)
provider add ollama --type ollama --base-url "http://localhost:11434/v1"
model add ollama/llama3.3 --name "Llama 3.3" --context-window 128000
permissions allow read edit
if [[ $HOSTNAME == "babysquid" ]]; then
    source ~/my-stuff/babysquid.sh
fi
mcp add github --type http --url "https://api.github.com/mcp/" \
  --header Authorization "Bearer $(op read 'op://my-secret-key')"
```

Shell features (`source`, `if`, `$VAR`, `$(cmd)`, `export`) work because the
script is interpreted. The script's working directory is the config file's own
directory. `CRUSH_VERSION` is exported so scripts can feature-detect versions.
Exported variables become a top-level `env` object in the resulting config.

`crush.json` is still supported but deprecated; new options only land in the
Bash format. Both formats are **trusted code**, executed before the TUI starts.
There is no `crush config` CLI command; user help is the builtin skill
`internal/skills/builtin/crush-config/SKILL.md`.

## Discovery and precedence

`config.lookupConfigs` (`internal/config/load.go:1047`) collects paths
**lowest → highest** priority (later merged values win):

1. `/etc/crush/crush.json` (system; empty on Windows)
2. `GlobalConfig()` — `$CRUSH_GLOBAL_CONFIG/crush.json` or
   `~/.config/crush/crush.json`
3. **`shellConfigSibling(GlobalConfig())`** — the global `crushrc` beside the
   global JSON. Only the global user config dir contributes a crushrc.
4. `GlobalConfigData()` — `$CRUSH_GLOBAL_DATA/crush.json` or
   `~/.local/share/crush/crush.json` (global *data* / `ScopeGlobal` write
   target). Machine state is **never executed as Bash**.
5. Project files from `fsext.LookupBounded(cwd, projectBoundary(cwd), ...)`,
   reversed so outer directories merge first and `cwd` last.
   Name order within a directory (high → low): `.crushrc`, `crushrc`,
   `.crush.json`, `crush.json`. The reversal makes `.crushrc` beat `crushrc`,
   both beat `.crush.json`, which beats `crush.json`.
   `projectBoundary` is the git worktree root (via `git rev-parse
   --show-toplevel`, memoized) or cwd, so configs above the project are not
   adopted.
6. Workspace config `<data-dir>/crush.json` (normally `.crush/crush.json`),
   merged **last** in `Load` (`load.go:268`) — highest priority.

`isShellConfig(path)` treats basenames `crushrc` and `.crushrc` as Bash
configs. Env overrides: `CRUSH_GLOBAL_CONFIG`, `CRUSH_GLOBAL_DATA`,
`CRUSH_DATA_DIR` (resolved in `Load` before the workspace merge).

If a JSON config and a crushrc in the *same directory* both define overlapping
**top-level** keys, `loadFromConfigPaths` warns with the conflicting key names
(`load.go:1134-1153`). Disjoint coexistence is intentionally silent.

## Execution pipeline

```
config.Load / ConfigStore.ReloadFromDisk
  → lookupConfigs(cwd)
  → loadFromConfigPaths:
        isShellConfig? ──yes──> shellconfig.LoadShellConfig(ctx, path, src)
                                   │  30s timeout, cwd=dir, env+CRUSH_VERSION
                                   │  shell.Run(Exports: builder.setEnv)
                                   │  builtins mutate ConfigBuilder
                                   └──> builder.JSON() → []byte
        JSON? ──> json.Valid → migrateCatwalkV2File → anchorPromptPaths
  → jsons.Merge(all JSON layers, later wins)
  → migrateCatwalkV2(merged) → json.Unmarshal into Config
  → workspace JSON merge (last)
  → ValidateHooks / ValidatePrompts / ValidateCoreutils
  → providers, models, agents, staleness snapshot
```

### `shellconfig.LoadShellConfig` (`internal/shellconfig/load.go:33`)

- `ctx, cancel := context.WithTimeout(ctx, loadTimeout)` with
  `loadTimeout = 30 * time.Second`; config loading is on the startup/reload
  critical path (write lock held), so a hung `$(cmd)` or stray loop cannot
  wedge the store. The interpreter honors cancellation.
- `builder := newConfigBuilder()`; `runCtx := withConfigBuilder(ctx, builder)`.
- `shell.Run(runCtx, shell.RunOptions{Command, Cwd, Env, Exports:
  builder.setEnv})`; stdout/stderr are left nil → discarded, so usage errors
  surface only through the Go error chain.
- Interrupt errors (context canceled/deadline) and other errors get distinct
  wrapped messages; `builder.empty()` → warning and `nil, nil`; otherwise
  `builder.JSON()` → `json.Marshal(b.root)`.
- `anchorPromptPaths` (`load.go:1167`) rewrites relative
  `options.prompts.<name>` paths to absolute against the **source file's**
  directory before merging. `~`/`$`-prefixed and absolute paths are left for
  later expansion.

### Under the hood: `internal/shell`

- `shell.Run` (`run.go:70`) parses with `syntax.NewParser()` and runs an
  `interp.Runner`; it has a `defer recover()` that converts panics (e.g. a
  malformed builder map) into errors.
- Builtins are dispatched **before** PATH binaries in the exec middleware
  chain (`run.go:374-391`) — a builtin shadows a same-named executable. The
  comment explicitly notes the block list is a guardrail, **not a sandbox**.
- `reportExports` (`run.go:124`) feeds changed/exported variables to
  `builder.setEnv`: top-level `env[name] = escaped value`; `PWD`/`OLDPWD` and
  unchanged inherited vars are skipped.
- `withNonInteractiveEnv` forces `TERM=xterm-256color`, `EDITOR/VISUAL=false`,
  pagers to `cat`, and rewrites pinentry/ssh credentials to the integrated dialogs.
- Process groups with `Setsid` and a 2s SIGINT→SIGKILL escalation on cancel
  (`exec_unix.go`), Windows equivalent in `exec_windows.go`.
- **Double expansion**: config fields are shell-expanded again at use time via
  `config.VariableResolver` → `shell.ExpandValueInDir`. Therefore fields marked
  `template: true` in `flagSpec` are escaped with `templateEscaper`
  (`\`, `$`, backtick → escaped) so they expand to themselves
  (`shellconfig/flags.go:101-114`; tests in `template_test.go`, `env_test.go`).
  Non-template fields (hook commands, names) are not escaped.

### ConfigBuilder and gating (`internal/shellconfig/builder.go`)

```go
type ConfigBuilder struct{ root map[string]any }
func newConfigBuilder() *ConfigBuilder
func (b *ConfigBuilder) section(key string) map[string]any
func (b *ConfigBuilder) childMap(parent map[string]any, key string) map[string]any
func (b *ConfigBuilder) empty() bool
func (b *ConfigBuilder) setEnv(name, value string)
func (b *ConfigBuilder) JSON() ([]byte, error)

func withConfigBuilder(ctx context.Context, b *ConfigBuilder) context.Context
func configBuilderFromCtx(ctx context.Context) *ConfigBuilder
```

`LoadShellConfig` is the only production caller of `withConfigBuilder`. During
ordinary bash-tool/hook execution there is no builder, so every handler's
first lines are:

```go
b := configBuilderFromCtx(ctx)
if b == nil {
    return nil
}
```

This is why typing `provider add ...` in chat does nothing — live
reconfiguration via the shell tool is described in `docs/plans/config-backlog.md` but
is **not implemented**.

## Builtin reference

Handler signatures are `shell.BuiltinHandler`:
`func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error`
(`args[0]` is the command name). Flags are declared as `[]flagSpec` and parsed
by `applyFlags(specs, args, start, target, cmd, stderr)`. Syntax: **long flags
only, space-separated** (`--flag value`); no short flags, no `--flag=value`,
no `--` terminator. Repeated flags append when the spec uses `opAppend`.
Booleans accept `true/false`, `1/0`, `yes/no` (`parseBool`, case-insensitive);
a valueless boolean uses `flagBoolTrue` (e.g. `--think`).

Registered in `register.go`:

### `provider` — `provider.go`
`provider add <id> [flags]` / `provider remove|rm <id>` → `providers.<id>.*`.
Flags: `--name`, `--type`, `--api-key` (template), `--base-url` (template),
`--disable`, `--flat-rate`, `--discover-models`, `--system-prompt-prefix`,
`--default-vision true|false`, `--default-audio true|false`,
`--extra-header KEY VALUE` (template, repeatable), `--extra-body JSON`
(object), `--provider-options JSON` (object), `--aws-auth-refresh CMD`,
`--tool-alias NAME TOOL` (repeatable) and `--tool-param-alias NAME PARAM
TOOL_PARAM` (repeatable). Tool aliases are scoped to the provider: the model
sees `NAME` and calls resolve back to `TOOL`. Parameter remappings rewrite the
alias's schema and call arguments from `PARAM` to `TOOL_PARAM`; unmapped
arguments pass through. Repeated `add` of the same id updates in place;
`remove` deletes the provider.
Provider types are normalized later by `config.NormalizeProviderType`.

`--default-vision` / `--default-audio` write `default_capabilities.*`, which
override capabilities on **models discovered from that provider's
`/v1/models` endpoint**. Only set one capability if you only want to force one:
an omitted capability keeps whatever discovery found. Models you listed
explicitly with `model add` are never touched, since discovery skips them.

### `model` — `model.go`
`model add <provider>/<id>`, `model remove|rm <id>`, `model large|small
[<provider>/<id>] [flags]`.
- `splitProviderModel` splits on the **first** `/`, so IDs may contain slashes
  (`openrouter/anthropic/claude`). `add` requires the provider to exist.
- Model flags: `--name`, `--context-window`, `--default-max-tokens`,
  `--thinking always|never|toggleable` (validated), `--can-reason` (legacy →
  `reasoning.thinking`), `--supports-images` → `capabilities.vision`,
  `--price-input/output/cache-create/cache-hit`, `--reasoning-effort`,
  `--max-attachments`.
- Selection flags: `--think` (valueless), `--reasoning-effort`, `--max-tokens`,
  `--temperature`, `--top-p` (validated 0–1), `--top-k`,
  `--frequency-penalty`, `--presence-penalty`, `--provider-options JSON`.
- `model large` with no argument **prints** the current `provider/model` to
  stdout, so it is usable in command substitution: `echo "$(model large)"`.

### `mcp` — `mcp.go`
`mcp add <name> [flags]` / `mcp remove|rm <name>` → `mcp.<name>.*`; default
`type = "stdio"`. Flags: `--type stdio|sse|http`, `--command` (template),
`--args` (template, repeatable), `--env KEY VALUE` (template, repeatable),
`--url` (template), `--header KEY VALUE` (template, repeatable), `--timeout`,
`--disabled`, `--disabled-tools`, `--enabled-tools`, `--sessionless`,
`--channel` → `channel_enabled`, `--channel-reply JSON`, `--oauth`,
`--oauth-client-id`, `--oauth-client-secret` (templates),
`--oauth-callback-port`.

### `lsp` — `lsp.go`
`lsp add <name>` / `lsp remove|rm <name>` → `lsp.<name>.*`. Flags: `--command`
(template), `--args` (template, repeatable), `--env KEY VALUE` (template),
`--filetypes`, `--root-markers`, `--timeout`, `--disabled`, `--init-options
JSON`, `--options JSON`. Powernap defaults are applied later in
`Config.applyLSPDefaults`.

### `permissions` — `permissions.go`
- `allow <tool>...` → `permissions.allowed_tools`
- `deny <tool>...` → `options.disabled_tools` (cross-section write; **deny
  wins** over allow, enforced by `SetupAgents`)
- `safe "<command line>"...` → `permissions.safe_commands`
- `block <command>...` → `permissions.blocked_commands`
- `unblock <command>...` → `permissions.allowed_commands`

Lists dedupe via `containsAny`. No tool-name validation at builtin time.

### `hook` — `hook.go`
`hook add <event> --command CMD [--name NAME] [--matcher REGEX] [--timeout N]`
appends to `hooks.<event>[]`; `hook remove|rm <event> [--name NAME]` removes by
name or clears the whole event. `--command` required; events are validated
later by `Config.ValidateHooks` (unknown event, empty command, matcher on a
non-tool event, invalid regex).

### `option` — `options.go`
`option <key> [value]` writes into `options`, with special dispatch for:
- **Scalars** (`optionSpecs`, line ~223): `debug`, `debug-lsp`, `auto-lsp`,
  `progress`, `pinentry-integrated`, `metrics`/`auto-summarize`/
  `provider-auto-update`/`default-providers`/`subagents` (**inverted** →
  `disable_*`), `notifications`, `data-directory`, `initialize-as`,
  `request-timeout`, `retry-max-attempts`, `retry-initial-delay`,
  `retry-max-delay`, `max-background-jobs`, `pinentry-cache-timeout`,
  `attribution-trailer-style`, `attribution-generated-with`, `coreutils`.
- **Lists**: `context-path`, `global-context-path`, `skill-path`,
  `disable-skill` (one append per call). `option reset <list-key>` sets it to
  `[]` (earlier values dropped, later re-adds kept); only list keys are legal.
- `option ui <key> <value>` → `options.tui`: bool keys `compact` →
  `compact_mode`, `transparent`, `mouse`, `nerd-fonts`, `reduce-motion`,
  `hide-thinking` → `hide_thinking`; enums `diff` →
  `diff_mode` (`unified|split`), `scrollbar` (`default|always|never`),
  `exit-banner` (`default|compact|none`), `completions-max-depth`,
  `completions-max-items`.
- `option experimental <key> <value>` → `options.experimental`: `client-server`
  → `client_server`, `server-ready-timeout`, `server-idle-timeout`,
  `server-detach-grace` (hyphens → underscores).
- `option prompt <name> <path>` → `options.prompts[name]`; valid names:
  `coder`, `task`, `plan`, `summary`, `title`, `initialize`. Relative paths are
  anchored to the config file's directory; `~`/`$VAR` expand at read time.
- `option coreutils turtle|system|auto|off` → `options.coreutils` (note: a
  crushrc itself always executes with Turtle coreutils).

### `keybind` — `keybind.go`
`keybind <action> <key...>` → `options.tui.keybindings[action]` (space-joined
keys); `keybind leader <key>` → `options.tui.leader`. A spec of
`leader <key>` places the action behind the leader key (default `ctrl+x`).
Unknown actions are rejected at load; valid actions are the canonical IDs in
`internal/keybind` (e.g. `quit`, `help`, `commands`, `models`, `sessions`,
`new_session`, `editor_send`).
```bash
keybind leader ctrl+x
keybind models leader m
keybind quit ctrl+q
```
The equivalent JSON form is `options.tui.keybindings` (action → key spec)
plus `options.tui.leader`, validated by `Config.ValidateKeybindings` in
`internal/config/load.go`.

## Merge, validation, and persistence

- `loadFromBytes` (`load.go:1199`) uses `jsons.Merge(configs)` — recursive
  object merge, **later slice wins at leaf keys**; arrays are leaf values
  (replaced wholesale). An empty later object does not erase earlier siblings.
- `migrateCatwalkV2` runs on the merged bytes (in-memory safety net for
  crushrc output, which cannot be rewritten on disk); JSON files additionally
  get the persistent `migrateCatwalkV2File`. Legacy fields: `cost_per_1m_*` →
  `pricing.*`, `supports_attachments` → `capabilities.vision`,
  `can_reason`/`reasoning_levels`/`default_reasoning_effort` → `reasoning.*`.
- Validation after all merges: `ValidateHooks`, `ValidatePrompts`,
  `ValidateCoreutils`, then `LoadProviders`, `configureProviders`,
  `resolveSelectedModels`, `SetupAgents`. (Reload re-validates only hooks.)
- **Writes never target crushrc.** `ConfigStore` scopes are `ScopeGlobal` →
  `<data-dir>/crush.json` and `ScopeWorkspace` → `.crush/crush.json`; atomic
  writes use temp file + rename, mode `0600`, with in-process mutex and
  cross-process `flock`. `SetConfigField(s)` writes then auto-reloads;
  typed mutators (`SetCompactMode`, `UpdatePreferredModel`, …) clone the
  config and swap the pointer without a full reload.
- Because crushrc is merged *after* the data JSON on every reload, **a value
  set in crushrc masks UI toggles** (themes, mouse, transparent, recent
  models, notifications) on the next launch — documented at
  `docs/config/README.md:745-750`. Session-only `RuntimeOverrides`
  (`--prompt`, `-y/-yy`, `--channels`, pinned models) beat crushrc at read
  time (`agent/prompts.go:promptPath` checks overrides first).
- **Staleness/reload**: `ConfigStore.ConfigStaleness()` stats every discovered
  path (including discovered-but-unloaded files, so a newly created crushrc is
  detected). `ReloadFromDisk` re-runs discovery and **re-executes every
  crushrc**; a failing/cancelled script leaves the previous config intact.
  Tests: `internal/config/reload_crushrc_test.go`.

## Recipes: adding or changing things

### Add a new builtin

1. Create `internal/shellconfig/<name>.go`. Follow `hook.go` as the template:
   ```go
   func handleFoo(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
       b := configBuilderFromCtx(ctx)
       if b == nil { return nil } // no-op outside crushrc loading
       if len(args) < 2 { return usage(stderr, "usage: foo ...") }
       // mutate b.section("...") / b.childMap(...), then return nil
   }
   ```
2. Register it in `register.go`'s `init()`:
   `shell.RegisterBuiltin("foo", handleFoo)`. Registration overwrites any
   same-named builtin; builtins shadow PATH binaries.
3. Declare flags as a `[]flagSpec` and call
   `applyFlags(specs, args, start, target, "foo <sub>", stderr)` instead of
   writing a bespoke parse loop. Set `template: true` only for values the
   config loader will shell-expand again (keys, URLs, commands); set
   `validate` for enum/range constraints.
4. Make sure the written JSON key matches `config.Config`'s JSON tags in
   `internal/config/config.go`, otherwise `json.Unmarshal` silently drops it.
5. Tests:
   - `internal/shellconfig/foo_test.go`: call `LoadShellConfig` with a script
     using the builtin and assert the emitted JSON (use `require.JSONEq`).
   - `internal/config/shellconfig_foo_test.go`: full pipeline via `Load` and
     assert the typed `Config`.
6. Document the command in `docs/config/README.md` and
   `internal/skills/builtin/crush-config/SKILL.md` (agent-facing reference),
   plus a README snippet if it is user-visible.

### Modify an existing builtin

- Change its `flagSpec` table (add/remove flags, validation, `template`), its
  handler's map writes, or its `usage` string. Keep aliases (`rm`) working.
- For inverted booleans, store the negation into the `disable_*` JSON field.
- For list keys, use `appendArr` / `opAppend` and consider `option reset`
  interoperability.
- Re-check the `template` flag if you add a value that may contain `$`,
  backticks, or backslashes; missing escaping causes double expansion at read
  time.

### Change discovery / merge behavior

- `lookupConfigs`, `loadFromConfigPaths`, `anchorPromptPaths`,
  `loadFromBytes` in `internal/config/load.go`. Changing precedence affects
  both startup and reload; update `TestLookupConfigs_BoundedByProject`,
  precedence tests, and the conflict-warning test.
- If you add a new config file name, update `configNames`, `isShellConfig`,
  `README.md`'s precedence table, and the staleness snapshot logic (it uses
  the discovered paths automatically).

## Key files

| File | Role |
| --- | --- |
| `internal/shellconfig/load.go` | `LoadShellConfig`: timeout, cwd/env, `shell.Run`, builder → JSON |
| `internal/shellconfig/builder.go` | `ConfigBuilder`, context gating, env capture, `JSON()` |
| `internal/shellconfig/register.go` | `init()` registration of all builtins, `usage`, `appendArr` |
| `internal/shellconfig/flags.go` | `flagKind`, `flagOp`, `flagSpec`, `applyFlags`, template escaping |
| `internal/shellconfig/{provider,model,mcp,lsp,permissions,hook,options,keybind}.go` | Builtin implementations |
| `internal/shell/run.go` | Interpreter setup, export diffing, builtin dispatch, env normalization |
| `internal/shell/builtins_registry.go` | `BuiltinHandler` type, `RegisterBuiltin`, global registry |
| `internal/config/load.go` | Discovery, JSON/shell loading, merge, migration, validation |
| `internal/config/store.go` | Scopes, atomic writes, reload, staleness, overrides |
| `internal/config/config.go` | `Config` JSON schema (`Config`, `Options`, `ProviderConfig`, …) |
| `internal/config/resolve.go`, `internal/shell/expand.go` | Second-stage variable expansion (reason for `template`) |
| `internal/config/reload_crushrc_test.go` | Reload/recovery behavior for crushrc |
| `docs/config/README.md`, `docs/plans/config-backlog.md`, `internal/skills/builtin/crush-config/SKILL.md` | User/agent-facing config docs |

## Constraints and gotchas

- **Keep builtins pure and fast**: handlers only mutate maps; they run while
  the config store's write lock is held, and the script itself has a 30s
  deadline for any shell-level work.
- **Not a sandbox**: `shell.Run`'s block list is a guardrail, not isolation;
  both config formats are trusted code executed before the UI appears.
- **`--flag=value` is not supported**; flags consume the next token (or two
  for `flagKeyValue`). Unknown flags are hard errors that abort config load.
- **Order matters**: execution order accumulates lists; later crushrc files /
  JSON layers override earlier leaf values; `option reset` semantics depend on
  ordering.
- **Model selection printing**: `model large`/`small` without an argument
  writes to stdout; during crushrc load stdout is discarded, so this is only
  useful inside `$(...)`.
- **Inverted options**: `option metrics false` means `disable_metrics: true`.
- **`option prompt` names are validated after merge**; a typo fails startup.
- **`--top-p` is range-validated** at parse time; most other numeric flags are
  not (config-level validation may apply later).
- **Completion/background**: a crushrc that spawns background processes is
  cut off by context cancellation at the 30s deadline.

## Tests

- `go test ./internal/shellconfig` — builtin JSON shapes, flags, escaping,
  `source`/conditionals/`$(...)`, no-op without builder, cancellation.
- `go test ./internal/config` — full discovery → execute → merge pipeline,
  precedence, deny-wins, hooks/prompts, reload behavior, conflict warnings.
- `go test ./internal/config -run Reload` — reload/staleness semantics.
