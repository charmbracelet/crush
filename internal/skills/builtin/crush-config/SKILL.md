---
name: crush-config
description: Use when the user needs help configuring Crush — writing crushrc (the Bash config format) or crush.json, setting up providers, models, LSPs, MCP servers, hooks, skills, permissions, or changing Crush behavior.
---

# Crush Configuration

Crush supports two config formats:

- **`crushrc`** — a Bash script that builds config by calling Crush builtins.
  **Preferred.** Because it is real Bash you get includes, secrets,
  conditionals, and variables for free.
- **`crush.json`** — static JSON. Fully supported; see
  [Legacy JSON format](#legacy-json-format).

Both are discovered together and deep-merged. Priority (highest to lowest):

1. `.crushrc` / `crushrc` / `.crush.json` / `crush.json` (project-local,
   closer-to-cwd wins; Windows uses `.\.crushrc` / `.\crushrc`)
2. `$XDG_CONFIG_HOME/crush/crushrc` or `~/.config/crush/crushrc`
   (`%XDG_CONFIG_HOME%\crush\crushrc` or
   `%USERPROFILE%\.config\crush\crushrc` on Windows)

Data directories (`~/.local/share/crush` and `%LOCALAPPDATA%\crush`) contain
machine-owned JSON state only; Crush does not discover or execute a `crushrc`
from those locations.

If a directory has both `crushrc` and `crush.json`, they merge (`crushrc` wins
on conflicts) and Crush logs a warning.

## crushrc at a glance

A `crushrc` is a plain Bash script executed at load time with the same embedded
shell the `bash` tool uses. It builds config by calling builtins (`provider`,
`model`, `mcp`, `lsp`, `hook`, `permissions`, `option`, and, mostly in
plugins, `tool`, `widget`, `schedule`, `palette`). Statements run top to
bottom; later statements win, and `remove`/`reset` operate on anything defined
earlier or pulled in via `source`.

```bash
#!/usr/bin/env bash
# Includes and secrets are just Bash.
source ~/.config/crush/shared.sh

provider add anthropic --api-key "$ANTHROPIC_API_KEY"

model large anthropic/claude-sonnet-4-20250514 --max-tokens 16384
model small anthropic/claude-haiku-4-20250514

option skill-path ./skills
permissions allow view ls grep edit
```

Values are ordinary Bash — quote and expand normally (`"$VAR"`, `$(cmd)`,
`${VAR:?required}`). A failing `$(command)` aborts the load.

`CRUSH_VERSION` is exported into the script so you can feature-detect the
running Crush (it is the literal `devel` for local builds):

```bash
[[ "$CRUSH_VERSION" != devel ]] && lsp add gopls --command gopls
```

## Commands

All entity commands are verb-first. `remove` accepts `rm` as an alias. Booleans
accept `true/false/1/0/yes/no`, case-insensitive.

### providers

```bash
provider add <id> [flags]    # define/update; repeated calls merge
provider remove <id>         # alias: rm — removes the provider and its models
```

Flags: `--name`, `--type` (`completions`, `responses`, `messages`, or a local
type like `ollama`, `lmstudio`, `llamacpp`; legacy values `openai`, `openai-compat`,
`anthropic` are migrated automatically), `--api-key`, `--base-url`,
`--disable BOOL`, `--flat-rate BOOL`, `--discover-models BOOL`,
`--system-prompt-prefix TEXT`, `--extra-header KEY VALUE` (repeatable),
`--extra-body JSON`, `--provider-options JSON`, `--aws-auth-refresh CMD`
(Bedrock only: command run when AWS credentials expire),
`--session-affinity-header NAME` (one more header carrying the session hash,
e.g. `x-litellm-session-id` for LiteLLM session affinity).

OAuth sign-in flags — any of them marks the provider as one `crush login
<id>` can authenticate. `--oauth-issuer` plus `--oauth-client-id` are enough
for a server that publishes RFC 8414 metadata; the rest tune the flow:
`--oauth-flow auto|browser|device`, `--oauth-scope S` (repeatable),
`--oauth-refresh-scope S` (repeatable; the scopes a refresh names when
they differ from what sign-in requests),
`--oauth-client-secret`, `--oauth-auth-url`, `--oauth-token-url`,
`--oauth-device-url`, `--oauth-redirect-uri`, `--oauth-callback-port N`,
`--oauth-param KEY VALUE` (repeatable), `--oauth-secret-basic BOOL`,
`--oauth-kind oauth|api_key`, `--oauth-token-header KEY VALUE` (repeatable,
headers the token endpoint needs), `--oauth-token-encoding
form|json` (json also sends the flow's state in the code exchange).

Gateway flags — `--gateway-request JQ` and `--gateway-response JQ` rewrite a
provider's traffic in process, for a plan served by a gateway whose envelope,
model naming, or stream framing differs from its SDK's. The request program
gets `{method, url, headers, body, request_id, token}` and returns any of
`{url, headers, drop_headers, body}`; the response program gets the reply (or
`{event: true, data, final, …}` per stream event) and returns the replacement
body, or an array of events for a stream. Both compile at load time.

Quota flags — `--usage-url URL` declares the endpoint reporting the
allowance left, which `crush usage` reads. Optional: `--usage-method`,
`--usage-body`, `--usage-groups PATH`, `--usage-group-label`, `--usage-meters
PATH` (default `buckets`; use `.` for one flat value), `--usage-label`,
`--usage-remaining` (default `remainingFraction`), `--usage-reset`,
`--usage-title`, `--usage-window`, and `--usage-model-group PREFIX GROUP`
(repeatable, so a display shows the limits the current model draws from).
Values up to 1 read as a share of the limit, larger as an amount. The header
and sidebar show the current model's meters; `crush usage` lists them all.
`--flat-rate true` stops per-token cost accumulation, which is the honest
setting for a subscription.

```bash
provider add deepseek \
  --type completions \
  --base-url "https://api.deepseek.com/v1" \
  --api-key "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
```

```bash
provider add example \
  --type openai-compat \
  --base-url "https://api.example.com/v1" \
  --oauth-issuer "https://auth.example.com" \
  --oauth-client-id crush \
  --oauth-scope openid
```

### plugins

Plugins live in `$XDG_CONFIG_HOME/crush/plugins/` or `.crush/plugins/`. There
are two kinds:

- `*.lua` (or a folder with an `init.lua`) can change almost anything: tools,
  events of the agent, commands, keys, the UI, models. To write one, use the
  `crush-plugins` skill.
- `*.sh` uses the same builtins as a crushrc and runs at config load; it is how a
  provider, agent tool, widget, schedule, or palette command is added without a
  Crush release. These run in name order, along with those one directory down.
  Project plugins override global ones, and the project's crushrc overrides both.

```bash
plugin set <name> <setting> [value]  # a setting that a Lua plugin documents
plugin disable <name>                # keep a Lua plugin from running
plugin enable <name>
```

Widgets, schedules, and palette commands extend the TUI, which runs their
commands as jobs while it is open (project dir, embedded shell, no permission
prompt, empty stdin):

```bash
widget add <name> [--slot above-prompt] [--align left|center|right] [--color C] [--command CMD] [--every DUR] [--timeout N] [--env K V] [--disabled BOOL]
widget frame <name> [--duration DUR] [--color C] [--text TEXT]   # stdin without --text
schedule add <name> --every DUR|--cron EXPR [--command CMD] [--prompt TEXT] [--timeout N] [--env K V] [--disabled BOOL]
palette add <name> [--title T] [--description D] [--command CMD] [--prompt TEXT] [--param NAME DESC] [--required NAME] [--timeout N] [--env K V] [--disabled BOOL]
widget|schedule|palette remove <name>   # alias: rm; only what this file declared
```

- `widget`: text above the prompt. Frames loop (1s each by default) at the
  height of the tallest one; a `--command`'s output (20 lines max) replaces
  them and re-runs `--every` (at least 1s; timeout 10s). `--color` is hex,
  ANSI 0-255, or a Charmtone name like `Dolly`.
- `schedule`: `--every` (at least 1m) or a 5-field local-time `--cron` (names,
  ranges, steps, `@daily`...), not both. The first run comes after the first
  interval or cron match; a run due while the last is still going is skipped,
  runs missed while Crush was closed aren't caught up, and one that came due
  during sleep runs once on waking. Each prompt is a real agent turn that
  costs tokens.
- `palette`: an entry in the command palette's User list that asks for its
  `--param`s; they become quoted shell variables (`$name`).
- With both `--command` and `--prompt`, the prompt is sent only if the command
  succeeds. `--prompt` expands at run time like a here-document (`$name`,
  `$VAR`, `$(cmd)`; backticks stay literal), so single-quote it.
- Jobs see `CRUSH_TRIGGER`, `CRUSH_TRIGGER_NAME`, `CRUSH_SESSION_ID`,
  `CRUSH_PROJECT_DIR`, `CRUSH_VERSION`, `CRUSH_PLUGIN_FILE`, and
  `CRUSH_PLUGIN_DIR` (the file that set `--command`; for the prompt, the one
  that set `--prompt`), and call back with `crush prompt [TEXT]`,
  `crush notify [--info|--success|--warn|--error] [TEXT]`, and
  `crush widget NAME [TEXT|--clear]` (stdin when no TEXT; `crush prompt` is
  ignored from widget commands, and so are undeclared widget names).
- A later config overrides an entry naming only what changes
  (`schedule add standup --every 2h --cron ""`,
  `widget add w --disabled true`); frames and `--required` add up.
  Global-config settings for tools, widgets, schedules, and palette commands
  apply after the plugins. Names match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`; a
  bad entry fails the load. Start a plugin with
  `widget remove NAME 2>/dev/null || exit 0` to skip it on Crush versions
  without these builtins.

`crush plugin install <author>/<repo>[@ref]` fetches the plugins at a GitHub
repository's root and records the commit they came from, so
`crush plugin update` can report the commit it moved to; `crush plugin list`
shows what is installed and which files no longer match. `crush plugin check`
says whether the Lua plugins load. Read a plugin before treating it as
configured: it is code with the user's privileges.

### models

```bash
model add <provider>/<id> [flags]      # register a custom model (provider must exist)
model remove <provider>/<id>           # alias: rm
model large [<provider>/<id>] [flags]  # set the large slot; no arg prints it
model small [<provider>/<id>] [flags]  # set the small slot; no arg prints it
```

- `<provider>/<id>` is the same form `crush models` prints. A missing slash is
  an error. `model add` requires the provider to already exist.
- `model add` flags: `--name`, `--context-window N`, `--default-max-tokens N`,
  `--thinking always|never|toggleable`, `--supports-images BOOL`,
  `--price-input F`, `--price-output F`, `--price-cache-create F`,
  `--price-cache-hit F`, `--reasoning-effort low|medium|high`,
  `--reasoning-level L` (repeatable, the tiers a family sells behind one
  entry), `--max-attachments N`.
- `model large`/`model small` flags: `--think`, `--reasoning-effort`,
  `--max-tokens N`, `--temperature F`, `--top-p F`, `--top-k N`,
  `--frequency-penalty F`, `--presence-penalty F`, `--provider-options JSON`.
- `model large` with no argument prints the current selection as `provider/id`,
  usable in `$(model large)`.

`large` is the primary coding model; `small` is used for summarization.

### mcp

```bash
mcp add <name> --type stdio|sse|http [flags]   # default type is stdio
mcp remove <name>                              # alias: rm
```

Flags: `--command CMD`, `--args ARG` (repeatable), `--env KEY VALUE`
(repeatable), `--url URL`, `--header KEY VALUE` (repeatable), `--timeout N`,
`--disabled BOOL`, `--disabled-tools TOOL` (repeatable), `--enabled-tools TOOL`
(repeatable), `--oauth BOOL`, `--oauth-client-id ID`, `--oauth-client-secret SECRET`,
`--oauth-callback-port PORT`, `--channel BOOL` (opt the server in as a
channel, like `--channels` on the CLI), `--channel-reply JSON` (the
`channel_reply` routing object).

```bash
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"

mcp add filesystem --command node --args /path/to/mcp-server.js
```

### lsp

```bash
lsp add <name> --command CMD [flags]
lsp remove <name>                     # alias: rm
```

Flags: `--args ARG` (repeatable), `--env KEY VALUE` (repeatable),
`--filetypes TYPE` (repeatable), `--root-markers MARKER` (repeatable),
`--timeout N`, `--disabled BOOL`, `--init-options JSON`, `--options JSON`.

```bash
lsp add go --command gopls --env GOPATH "$HOME/go"
lsp add typescript --command typescript-language-server --args --stdio
```

### hooks

```bash
hook add <event> --command CMD [--name NAME] [--matcher REGEX] [--timeout N] [--on-error allow|deny]
hook remove <event> [--name NAME]    # alias: rm; without --name clears the event
```

Only named hooks can be removed individually — give a hook `--name` if you
intend to remove it later. See [Hooks runtime](#hooks-runtime) for how hooks
execute (stdin payload, env vars, decisions).

```bash
hook add PreToolUse --matcher "^bash$" --command ".crush/hooks/no-haskell.sh" --name no-haskell
```

### routers

A router lets a cheap classifier model pick the model for every agent step. The
active router replaces the large model; choosing a large model turns it off.

```bash
router add <name> --classifier <provider>/<id> [--default ROUTE] [--instructions TEXT] [--timeout N]
router route <name> <route> <provider>/<id> --description TEXT   # add or replace a route
router remove <name> [<route>]                                   # alias: rm
router use <name>                                                # or: router use --none
```

Router and route names must match `[a-z0-9_-]+`. Classification failures
fall back to the default route (first route unless `--default` is set).

```bash
router add auto --classifier anthropic/claude-haiku-4-5
router route auto simple anthropic/claude-haiku-4-5 --description "Questions and small edits"
router route auto complex anthropic/claude-opus-4-1 --description "Refactors and debugging"
router use auto
```

### permissions

```bash
permissions allow <tool> [<tool> ...]   # tools that skip permission prompts
permissions deny <tool> [<tool> ...]    # hide tools from the agent entirely
```

`deny` is the inverse of `allow`: it writes `options.disabled_tools`. A denied
tool is hidden from the agent, not merely prompted for.

### options

```bash
option <key> [value]
option reset <list-key>    # clear a list option back to empty
```

- **Boolean keys** (value optional, defaults `true`): `debug`, `debug-lsp`,
  `auto-lsp`, `progress`, `redact-secrets`. `option redact-secrets false`
  stops hiding API keys, tokens, and passwords from the model.
- **Boolean keys phrased positively** (stored as the negated field): `metrics`,
  `auto-summarize`, `provider-auto-update`,
  `default-providers`, `subagents`. Example: `option metrics false` disables
  metrics; `option subagents false` stops agents from starting subagents.
- **String keys**: `data-directory`, `initialize-as`, `notifications`, `default-mode` (`normal`, `yolo`, `sysadmin`, or `plan`: the mode Crush starts in).
- **Auto-summarize threshold**: `option auto-summarize-threshold N` (1-99)
  summarizes the conversation once N% of the model's context window is used.
  Unset, Crush summarizes with 20k tokens left on windows over 200k tokens,
  otherwise at 80%. JSON: `options.auto_summarize_threshold`.
- **Compaction**: `option compaction tail-tokens N` (tokens of recent
  conversation kept word for word; capped at 25% of the context window, 0 or
  unset means 15%), `option compaction prune-tool-results BOOL` (default
  `true`; trims stale tool output once the window is 60% full), and
  `option compaction observe-memory BOOL` (default `false`; one small-model
  call per turn). Keys always take a value. JSON: `options.compaction.*`.
- **Attribution keys**: `attribution-trailer-style` (`none`, `co-authored-by`,
  `assisted-by`) and `attribution-generated-with` (boolean).
- **UI settings**: `option ui compact BOOL`, `option ui diff unified|split`,
  `option ui transparent BOOL`, `option ui mouse BOOL` (default `true`;
  disable to let the terminal/tmux handle selection, copy/paste, and
  scrolling), `option ui key-glyphs BOOL` (show `ctrl`, `alt`, and `shift`
  as `⌃`, `⌥`, and `⇧` in key hints; off by default),
  `option ui scrollbar default|always|never`,
  `option ui exit-banner default|compact|none`,
  `option ui verbosity low|medium|max` (default `max`; `medium` folds
  thinking and read-only tools into an expandable summary, `low` also
  folds commands and file edits, leaving the agent's text; also set from the command
  palette),
  `option ui timestamps 12h|24h|off` (default `24h`),
  `option ui completions-max-depth N`, `option ui completions-max-items N`.
- **Environment**: `export FOO=bar` in a `crushrc` sets `FOO` in Crush's
  environment on startup (the top-level `env` object in JSON). Only vars
  the script exports or changes count.
- **Prompt overrides**: `option prompt <name> <path>` replaces a built-in
  prompt (`coder`, `task`, `plan`, `summary`, `title`, `initialize`) with a
  file. Relative paths resolve against the directory of the config file
  that sets them. The file replaces the built-in whole, so a `coder`
  replacement must include `{{.AvailSkillXML}}` and a
  `{{range .ContextFiles}}<file path="{{.Path}}">{{.Content}}</file>{{end}}`
  loop (copy the blocks from the built-in `coder.md.tpl`) to keep them. For
  one run, use `crush --prompt coder=./file.md.tpl` instead.
- **Experimental** (unfinished, may change or disappear in any release):
  `option experimental client-server BOOL` runs the agent in a background
  server the TUI attaches to; `option experimental server-ready-timeout N`,
  `server-idle-timeout N` (default 60), and `server-detach-grace N` (default
  10) are in seconds. The env vars `CRUSH_CLIENT_SERVER`,
  `CRUSH_SERVER_READY_TIMEOUT`, `CRUSH_SERVER_IDLE_TIMEOUT`, and
  `CRUSH_SERVER_DETACH_GRACE` take priority when set.
- **List keys** (singular, one value per call, repeatable): `context-path`,
  `global-context-path`, `skill-path`, `global-skill-path`, `disable-skill`,
  `enable-tool`. The LSP refactoring and lookup tools (`lsp_rename`,
  `lsp_replace_symbol`, `lsp_definition`, `lsp_references`, `lsp_symbols`,
  `lsp_call_hierarchy`, `lsp_restart`) are opt-in through `enable-tool`.
  `global-skill-path` replaces the default global skill dirs (e.g. to skip
  `~/.claude/skills`). Use `option reset <key>`
  to wipe inherited values (e.g. after `source`).

```bash
option progress false
option skill-path ./skills
option disable-skill crush-config
option attribution-trailer-style assisted-by
option attribution-generated-with true
option ui compact true
option ui diff unified
option ui exit-banner compact
option ui timestamps 12h
```

Completion timestamps use the local timezone and include the date for replies
from an earlier day. `timestamps off` hides them.
The JSON equivalent is `options.tui.timestamps`.

> [!IMPORTANT] These skill paths are loaded by default and do NOT need
> `skill-path`: `.agents/skills`, `.crush/skills`, `.claude/skills`,
> `.cursor/skills`.

## Hooks runtime

Hooks are user-defined shell commands that fire on agent events. Crush supports
13 events: `PreToolUse`, `PostToolUse`, `PostToolUseFailure`,
`PermissionRequest`, `PermissionResult`, `SessionStart`, `SessionEnd`,
`TurnStart`, `TurnEnd`, `StopFailure`, `Interrupt`, `PreCompact`, and
`PostCompact`. `--matcher` is only accepted on the first five. This behavior
is the same however the hook is defined (`hook add` or JSON).

### How hooks work

1. When a tool is about to be called, all `PreToolUse` hooks with a matching
   `matcher` (or no matcher) run in parallel.
2. Duplicate commands are deduplicated — each unique command runs at most once.
3. The hook receives JSON on **stdin** and hook-specific **environment
   variables**.

Event names are case-insensitive and accept snake_case: `PreToolUse`,
`pretooluse`, `pre_tool_use`, `PRE_TOOL_USE` all work.

### Hook input (stdin)

```json
{
  "event": "PreToolUse",
  "hook_event_name": "PreToolUse",
  "session_id": "abc-123",
  "cwd": "/path/to/project",
  "tool_name": "bash",
  "tool_input": { "command": "ls -la" },
  "tool_use_id": "call_01"
}
```

Events without a tool call omit the `tool_*` fields. Some add one of their
own: `tool_response` (PostToolUse), `error` (PostToolUseFailure,
StopFailure), `last_assistant_message` (TurnEnd), `decision`
(PermissionResult), `source` (SessionStart), `reason` (SessionEnd), and
`trigger` (PreCompact, PostCompact).

### Hook environment variables

| Variable                     | Description                                       |
| ---------------------------- | ------------------------------------------------- |
| `CRUSH_EVENT`                | Event name (e.g. `PreToolUse`)                    |
| `CRUSH_TOOL_NAME`            | Name of the tool being called                     |
| `CRUSH_SESSION_ID`           | Current session ID                                |
| `CRUSH_CWD`                  | Current working directory                         |
| `CRUSH_PROJECT_DIR`          | Project root directory                            |
| `CLAUDE_PROJECT_DIR`         | Same value, for scripts written for Claude Code   |
| `CRUSH_TOOL_INPUT_COMMAND`   | Value of `command` from tool input (if present)   |
| `CRUSH_TOOL_INPUT_FILE_PATH` | Value of `file_path` from tool input (if present) |

### Hook output

**Exit code 0** — hook succeeded. Stdout is parsed as JSON:

```json
{ "decision": "allow", "context": "optional context appended to tool result" }
```

- `decision`: `allow` to explicitly allow, `deny` to block, `none` (or omit).
- `reason`: explanation (used when denying).
- `context`: extra context appended to the tool result.
- `updated_input`: on PreToolUse, a shallow-merge patch against the tool
  input.
- `updated_output`: on PostToolUse, a string that replaces the tool output.
- `halt`: `true` ends the turn (blocks compaction on PreCompact).

**Exit code 2** — the tool call is blocked; stderr is the deny reason.

**Exit code 49** — the whole turn is halted; stderr is the reason.

**Any other exit code** — non-blocking error; the tool call proceeds, unless
stdout holds a JSON object, which is applied anyway.

### Decision aggregation

- **Deny wins over allow** — any deny blocks the call.
- **Allow wins over none** — a lone allow lets it proceed.
- Deny reasons and context strings are concatenated (newline-separated).
- `updated_input` patches shallow-merge in config order on PreToolUse;
  `updated_output` on PostToolUse is last-one-wins.

### Claude Code compatibility

Crush also accepts the Claude Code hook output formats (`hookSpecificOutput`,
top-level `decision: "block"` with `reason`, `continue: false`), so existing
hooks work unchanged:

```json
{
  "hookSpecificOutput": {
    "permissionDecision": "allow",
    "permissionDecisionReason": "Auto-approved",
    "updatedInput": { "command": "echo rewritten" }
  }
}
```

## User-invocable skills

Skills can be invoked as commands. Add `user-invocable: true` to the skill's
YAML frontmatter:

```yaml
---
name: my-skill
description: A skill that can be invoked as a command.
user-invocable: true
---
```

- Global skills appear as `user:skill-name`; project skills as
  `project:skill-name`.
- Add `disable-model-invocation: true` to keep a skill user-only (hidden from
  the model's available-skills list but still manually invocable).

## Environment variables

- `CRUSH_VERSION` — exported into `crushrc` at load; the running version (or
  `devel` for local builds).
- `CRUSH_GLOBAL_CONFIG` — override global config location.
- `CRUSH_GLOBAL_DATA` — override data directory location.
- `CRUSH_SKILLS_DIR` — override default skills directory.

## Legacy JSON format

`crush.json` is the original static format. It still works and merges with
`crushrc`. Basic structure:

```json
{
  "$schema": "https://charm.land/crush.json",
  "models": {},
  "providers": {},
  "mcp": {},
  "lsp": {},
  "hooks": {},
  "options": {},
  "permissions": {},
  "custom_tools": {},
  "widgets": {},
  "schedules": {},
  "palette_commands": {}
}
```

The `$schema` property enables IDE autocomplete but is optional.

### crushrc ↔ crush.json mapping

| crushrc                             | crush.json                                             |
| ------------------------------------ | ------------------------------------------------------ |
| `provider add openai --api-key "$K"` | `providers.openai = {"api_key": "$K"}`                 |
| `model add openai/gpt-x --name X`    | append to `providers.openai.models[]`                  |
| `model large openai/gpt-x`           | `models.large = {"provider":"openai","model":"gpt-x"}` |
| `mcp add gh --type http --url U`     | `mcp.gh = {"type":"http","url":"U"}`                   |
| `lsp add go --command gopls`         | `lsp.go = {"command":"gopls"}`                         |
| `hook add PreToolUse --command C`    | append to `hooks.PreToolUse[]`                         |
| `router add r --classifier p/m`      | `routers.r = {"classifier":{"provider":"p","model":"m"}}` |
| `router route r x p/m --description D` | append to `routers.r.routes[]`                       |
| `router use r`                       | `active_router = "r"`                                  |
| `widget add w --command C --every 30s` | `widgets.w = {"command":"C","every":"30s"}`        |
| `widget frame w --text T`            | append `{"text":"T"}` to `widgets.w.frames[]`          |
| `schedule add s --cron "@daily" --prompt P` | `schedules.s = {"cron":"@daily","prompt":"P"}` |
| `palette add p --param n D --required n --prompt P` | `palette_commands.p = {"params":{"n":"D"},"required":["n"],"prompt":"P"}` |
| `permissions allow view ls`          | `permissions.allowed_tools = ["view","ls"]`            |
| `permissions deny bash`              | `options.disabled_tools = ["bash"]`                    |
| `option skill-path ./skills`         | `options.skills_paths = ["./skills"]`                  |
| `option metrics false`               | `options.disable_metrics = true`                       |
| `option redact-secrets false`        | `options.redact_secrets = false`                       |
| `option request-timeout 300`          | `options.request_timeout = 300`                        |
| `option max-background-jobs 200`     | `options.max_background_jobs = 200`                    |
| `export AWS_PROFILE=work`            | `env.AWS_PROFILE = "work"`                             |
| `option prompt coder ./coder.md.tpl` | `options.prompts.coder = "./coder.md.tpl"`             |
| `option save-plans false`             | `options.save_plans = false`                           |
| `option compact-prompt false`         | `options.compact_prompt = false`                       |
| `option cache-warming`                | `options.cache_warming = true`                         |
| `option cache-warming-interval 240`   | `options.cache_warming_interval = 240`                 |
| `option auto-summarize-threshold 90`  | `options.auto_summarize_threshold = 90`                |
| `option compaction tail-tokens 40000` | `options.compaction.tail_tokens = 40000`               |
| `option compaction observe-memory true` | `options.compaction.observe_memory = true`           |
| `option attribution-trailer-style none` | `options.attribution.trailer_style = "none"`        |
| `option attribution-generated-with false` | `options.attribution.generated_with = false`       |

### Shell expansion in crush.json

In JSON, only selected string fields are run through the embedded shell at load
time (in `crushrc`, everything is native Bash so this table does not apply):

| Surface                                                         | Expansion                          |
| --------------------------------------------------------------- | ---------------------------------- |
| Provider `api_key`, `base_url`, `api_endpoint`, `extra_headers` | yes                                |
| Provider `extra_body`                                           | **no** (JSON passthrough)          |
| MCP `command`, `args`, `env`, `headers`, `url`                  | yes                                |
| LSP `command`, `args`, `env`                                    | yes                                |
| Hook `command`                                                  | runs via `sh -c`, not the resolver |

Supported constructs: `$VAR`, `${VAR}`, `${VAR:-default}`, `${VAR:+alt}`,
`${VAR:?message}`, `$(command)`. An unset variable expands to empty; a failing
`$(command)` is a hard error. A header that resolves to empty is dropped from
the request.

### Security note

Both formats are trusted code. `crushrc` runs entirely, and any `$(...)` in
`crush.json` runs at load time, with the invoking user's shell privileges,
before the UI appears. Don't launch Crush in a directory whose config you
haven't reviewed.
