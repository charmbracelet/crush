# Config

> [!NOTE]
> This document was designed for both humans and agents.

> [!TIP]
>
> Crush can configure itself via a builtin config skill. That is to say,
> can generally just tell Crush want you want to configure using natural
> language.
>
> If you're migrating from the old JSON format, you can also ask Crush to
> convert the config for you.

Crush is configured with Bash via a set of Crush-specific builtin commands. By
default, global config lives at `~/.config/crush/crushrc` on Unix-like systems
and `%USERPROFILE%\.config\crush\crushrc` on Windows. It works like a `.bashrc`:
it runs when Crush starts and configures the agent.

```bash
# Add Ollama.
provider add ollama --type ollama --base-url "http://localhost:11434/v1"

# Register a model on Ollama.
model add ollama/llama3.3 --name "Llama 3.3" --context-window 128000

# Auto-approve some tools.
permissions allow read edit

# Add an MCP server
mcp add github \
  --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GITHUB_TOKEN"
```

Since it’s Bash, so you can use logic, `source` other files, and so on. It’s
really handy.

```bash
# Change config based on the machine you're on.
if [[ $HOSTNAME == "babysquid" ]]; then
    option skill-path "$HOME/squid-skills"
fi

# Load some extra config
source "$XDG_CONFIG_HOME/squid-config.sh"

# Get API keys from your password manager.
provider add my-secret-provider \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --api-key "$(op read my-secret-key)"
```

## Why Bash?

Two reasons:

1. Crush ships with a first-class Bash interpreter, so we get the logic for
   free.
2. Ultimately, Crush needs to be able to configure itself, and command-based
   config allows both users and the agent to use the same tools.

## What about JSON?

JSON is still supported but is deprecated and, while it's supported, it won't
be receiving new features. For more see [Legacy JSON](#legacy-json).

## Config versioning

Not breaking the config API is really important to us! That said, you can
target specific Crush versions with `$CRUSH_VERSION`:

```bash
if [[ $CRUSH_VERSION == "0.85.*" ]]; then
    option debug true
fi
```

## Security

Just like `crush.json`, `crushrc` is a trusted file. Guard it carefully and
don't download random configs without reading them first.

## Where config lives

Crush looks for config in the following places, with lower numbers taking
precedence:

| Priority | Unix-like                        | Windows                           |
| -------- | -------------------------------- | --------------------------------- |
| 1        | `./.crushrc`                     | `.\.crushrc`                      |
| 2        | `./crushrc`                      | `.\crushrc`                       |
| 3        | `$XDG_CONFIG_HOME/crush/crushrc` | `%XDG_CONFIG_HOME%\crush\crushrc` |

Legacy JSON uses `.crush.json` / `crush.json` in the same directories as the
above. Everything found is merged, with project settings overriding global ones
and `crushrc` overriding JSON in the same directory. If a folder has both, they
merge and Crush logs a warning.

Data directories (`~/.local/share/crush` on Unix-like systems and
`%LOCALAPPDATA%\crush` on Windows) contain machine-owned JSON state. Crush does
not discover or execute a `crushrc` from those locations.

> [!NOTE]
> Crush also stores state data in `$XDG_DATA_HOME/crush`
> (`%LOCALAPPDATA%\crush` on Windows). This is application state, and should
> not be edited by hand.

## Command Reference

The sections below read like CLI help. Entity commands use `add` to create or
update something and `remove` (or `rm`) to delete it. Booleans accept
`true/false/1/0/yes/no`, in any case.

```text
Available Commands:
  provider      Manage model providers
  model         Manage models and model selection
  mcp           Manage MCP servers
  lsp           Manage language servers
  hook          Manage hooks
  permissions   Configure tool permissions
  option        Configure general Crush behavior
```

### provider

Manage model providers.

```text
Usage:
  provider [command]

Available Commands:
  add       Add or update a provider
  remove    Remove a provider and its custom models
  rm        Alias for remove
```

#### `provider add`

Add a provider, or update an existing provider with the same ID.

```text
Usage:
  provider add <id> [flags]

Flags:
      --name string                 display name
      --type string                 provider type (completions, responses, messages, ollama, …)
      --api-key string              API key
      --base-url string             API base URL
      --disable bool                disable without removing
      --flat-rate bool              use flat-rate billing
      --discover-models bool        auto-discover and merge provider models
      --system-prompt-prefix string text prepended to the system prompt
      --extra-header key value      add an HTTP header (repeatable)
      --extra-body JSON             merge a JSON object into request bodies
      --provider-options JSON       merge a provider-specific JSON object
      --aws-auth-refresh string     command run when AWS credentials expire (Bedrock only)
      --tool-alias NAME TOOL        expose TOOL to the model as NAME (repeatable, provider-scoped)
      --tool-param-alias NAME PARAM TOOL_PARAM
                                    map a parameter name the model sends for
                                    NAME to TOOL_PARAM (repeatable)
```

Tool aliases are configured per provider. Either argument order is accepted
when exactly one name is a built-in tool, so `--tool-alias bash shell` and
`--tool-alias shell bash` both make the model call `shell` while the original
`shell` tool and its arguments are used for execution. Aliases must not
conflict with existing tool names; invalid or ambiguous pairs are ignored
with a warning. The original tool name stays available.

Parameter names can be remapped per alias with `--tool-param-alias`. Here
`PARAM` is the name the model sends and `TOOL_PARAM` is the original tool's
parameter; either order is accepted when only one name exists in the tool's
schema. Both the schema shown to the model and the arguments passed to the
tool are rewritten, and parameters you do not remap pass through unchanged.
For a ready-made mapping of OpenCode / Code Mode tool names and parameters
onto Crush's tools, see [OpenCode-style tool aliases](../opencode-aliases/).

```bash
provider add deepseek \
  --type completions \
  --base-url "https://api.deepseek.com/v1" \
  --api-key "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
```

The type describes the API format the provider speaks: `completions`
(OpenAI chat completions), `responses` (OpenAI responses), or `messages`
(Anthropic messages). Local providers with a registered enricher (ollama,
litellm, lmstudio, …) keep their own type. Legacy values (`openai`,
`openai-compat`, `anthropic`, …) are migrated automatically at load.

Headers whose value resolves to the empty string (an unset `$VAR`, a
`$(...)` that prints nothing, or a literal `""`) are dropped from the
outgoing request. This makes env-gated headers safe:

```bash
provider add openai \
  --extra-header OpenAI-Organization "$OPENAI_ORG_ID"
```

If `OPENAI_ORG_ID` is unset, the header is simply not sent.

#### `provider remove`

Remove a provider and all custom models registered on it.

```text
Usage:
  provider remove <id>
  provider rm <id>
```

### model

Manage custom models and the large/small model slots. Model references use the
same `<provider>/<id>` form printed by `crush models`.

```text
Usage:
  model [command]

Available Commands:
  add       Register a custom model on an existing provider
  remove    Remove a custom model
  rm        Alias for remove
  large     Set or print the large model
  small     Set or print the small model
```

#### `model add`

Register a custom model on an existing provider.

```text
Usage:
  model add <provider>/<id> [flags]

Flags:
      --name string                 display name
      --context-window int          context window in tokens
      --default-max-tokens int      default maximum output tokens
      --thinking string             always, never, or toggleable
      --supports-images bool        model accepts image input
      --price-input float           input price per 1M tokens
      --price-output float          output price per 1M tokens
      --price-cache-create float    cache-creation price per 1M tokens
      --price-cache-hit float       cache-hit price per 1M tokens
      --reasoning-effort string     low, medium, or high
      --max-attachments int         maximum attachments per request
```

#### `model remove`

Remove a custom model from its provider.

```text
Usage:
  model remove <provider>/<id>
  model rm <provider>/<id>
```

#### `model large`, `model small`

Set the large or small model slot. With no model argument, print the current
selection.

```text
Usage:
  model large [<provider>/<id>] [flags]
  model small [<provider>/<id>] [flags]

Flags:
      --think                       enable thinking mode
      --reasoning-effort string     low, medium, or high
      --max-tokens int              maximum output tokens
      --temperature float           sampling temperature
      --top-p float                 top-p sampling (0–1)
      --top-k int                   top-k sampling
      --frequency-penalty float     frequency penalty
      --presence-penalty float      presence penalty
      --provider-options JSON       merge a provider-specific JSON object
```

```bash
model large openai/gpt-4o --think
echo "coding with: $(model large)"   # prints: openai/gpt-4o
```

### mcp

Manage Model Context Protocol servers.

```text
Usage:
  mcp [command]

Available Commands:
  add       Add or update an MCP server
  remove    Remove an MCP server
  rm        Alias for remove
```

#### `mcp add`

Add an MCP server, or update an existing server with the same name.

```text
Usage:
  mcp add <name> [flags]

Flags:
      --type string              stdio, sse, or http (default "stdio")
      --command string           executable for stdio servers
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --url string               URL for HTTP/SSE servers
      --header key value         HTTP header (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --disabled-tools string       deny a server tool (repeatable)
      --enabled-tools string        allow only these server tools (repeatable)
      --oauth bool                  enable OAuth 2.1 flow (HTTP only)
      --oauth-client-id string      pre-registered OAuth client ID
      --oauth-client-secret string  pre-registered OAuth client secret
      --oauth-callback-port int     fixed localhost port for the OAuth callback
```

```bash
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"
```

As with providers, a header whose value resolves to the empty string is
dropped from the outgoing request.

#### `mcp remove`

Remove an MCP server.

```text
Usage:
  mcp remove <name>
  mcp rm <name>
```

### lsp

Manage language servers.

```text
Usage:
  lsp [command]

Available Commands:
  add       Add or update a language server
  remove    Remove a language server
  rm        Alias for remove
```

#### `lsp add`

Add a language server, or update an existing server with the same name.

```text
Usage:
  lsp add <name> --command <command> [flags]

Flags:
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --filetypes string         file type to attach to (repeatable)
      --root-markers string      root marker file (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --init-options JSON        initialization options
      --options JSON             server settings
```

```bash
lsp add go --command gopls --env GOPATH "$HOME/go"
```

#### `lsp remove`

Remove a language server.

```text
Usage:
  lsp remove <name>
  lsp rm <name>
```

### hook

Manage hooks. See the [hooks docs](../hooks/) for what they can do and how
they run.

```text
Usage:
  hook [command]

Available Commands:
  add       Add a hook to an event
  remove    Remove a named hook, or clear an event
  rm        Alias for remove
```

#### `hook add`

Add a shell command that runs when the given hook event fires.

```text
Usage:
  hook add <event> --command <command> [flags]

Flags:
      --command string           shell command to run (required)
      --name string              name used for later removal
      --matcher string           regex tested against the tool name
      --timeout int              timeout in seconds (default 30)
```

```bash
hook add PreToolUse --matcher "^shell$" \
  --command "./hooks/no-haskell.sh" --name no-haskell
```

#### `hook remove`

Remove hooks from an event. Without `--name`, remove every hook for the event.

```text
Usage:
  hook remove <event> [--name <name>]
  hook rm <event> [--name <name>]

Flags:
      --name string              remove hooks with this name
```

### permissions

Configure tool permissions. `allow` skips approval prompts; `deny` hides tools
from the agent entirely.

```text
Usage:
  permissions [command]

Available Commands:
  allow     Allow tools without prompting
  deny      Hide tools from the agent
```

#### `permissions allow`

Allow one or more tools to run without prompting.

```text
Usage:
  permissions allow <tool> [<tool> ...]
```

#### `permissions deny`

Hide one or more tools from the agent so they cannot be called.

```text
Usage:
  permissions deny <tool> [<tool> ...]
```

```bash
permissions allow read glob grep edit
permissions deny shell
```

### option

Configure general Crush behavior, paths, attribution, and the terminal UI.
Boolean values are optional and default to `true`.

```text
Usage:
  option <key> [value]
  option [command]

Available Commands:
  reset     Clear every value from a list option
  ui        Configure terminal UI behavior

Boolean Keys:
  debug                          enable debug logging
  debug-lsp                      enable LSP debug logging
  auto-lsp                       automatically configure language servers
  progress                       show progress indicators
  pinentry-integrated            render GPG passphrase prompts as a native
                                 Crush dialog instead of an external
                                 pinentry program; never modifies GPG or
                                 git configuration (default true)
  metrics                        send anonymous usage metrics
  auto-summarize                 automatically summarize long conversations
  provider-auto-update           update the provider catalog automatically
  default-providers              include built-in providers
  subagents                      let agents start subagents (agent,
                                 subagent)
  attribution-generated-with     add the Generated with Crush line

String Keys:
  data-directory string            directory for project data and state
  initialize-as string             context filename created by crush init
  notifications string             notification style: auto, native, osc, bell,
                                   or disabled
  coreutils string                 core utilities used by shell commands:
                                   turtle, system, auto, or off (default auto)
  attribution-trailer-style string attribution trailer: none, co-authored-by,
                                   or assisted-by

Integer Keys:
  request-timeout int              seconds before an LLM request is aborted;
                                   streaming responses are only aborted after
                                   this much inactivity between tokens, while
                                   the wait for the first token gets at least
                                   five minutes; 0 waits forever
                                   (default 60)
  retry-max-attempts int           total attempts for one LLM request,
                                   including the first; 0 or negative keeps
                                   retrying while the error is retryable, so
                                   set a limit to give up on a dead provider
                                   (default 0)
  retry-initial-delay int          seconds before the first retry; each later
                                   retry doubles the wait (default 2)
  retry-max-delay int              ceiling in seconds for exponential retry
                                   waits without a Retry-After header; header
                                   waits are honored as given (default 30)
  max-background-jobs int          background shell jobs allowed to run at
                                   once; finished jobs never count against it
                                   (default 50)
  pinentry-cache-timeout int       seconds Crush keeps an entered GPG
                                   passphrase in memory so repeated signing
                                   does not re-prompt; 0 disables it
                                   (default 0)

List Keys:
  context-path string             append a project context path
  global-context-path string      append a global context path
  skill-path string               append a skill directory
  agent-path string               append a custom agent directory
  disable-skill string            hide a skill from the agent
```

```bash
option progress false
option skill-path ./skills
option attribution-trailer-style assisted-by
```

#### `option coreutils`

Select which implementation of the Unix core utilities Crush's shell runs
for commands like `ls`, `find`, or `sed`.

- `turtle`: always run
  [`charm.land/turtle`](https://github.com/charmbracelet/turtle)'s
  implementations.
- `system`: prefer the system utilities found in PATH, falling back to
  Turtle when one is missing.
- `auto` (default): Turtle on Windows, the system utilities elsewhere.
- `off`: skip the coreutils middleware entirely, so every core utility
  resolves through the host system.

```bash
option coreutils turtle
```

The setting applies to the agent's shell tool, `!` commands, and hooks. A
`crushrc` itself always runs with Turtle while its own configuration is
being read.

#### `option reset`

Clear every value previously added to a list option. Values added after the
reset are kept.

```text
Usage:
  option reset <key>

Available Keys:
  context-path          clear project context paths
  global-context-path   clear global context paths
  skill-path            clear additional skill directories
  agent-path            clear additional custom agent directories
  disable-skill         clear disabled skill names
```

#### Environment variables

Variables you `export` in a `crushrc` are set in Crush's environment when it
starts, the same as the `env` object in `crush.json`. Only variables the
script exports or changes count; the environment Crush inherited is left
alone.

```bash
export AWS_PROFILE=work
```

Anything a sourced script exports comes along too. To override it, export
again after the `source`; the last assignment wins, as in any shell.


#### `option prompt`

Replace one of Crush's built-in prompts with your own file.

```text
Usage:
  option prompt <name> <path>

Available Names:
  coder        the main agent's system prompt
  task         the sub-agent's system prompt
  plan         the planning agent's system prompt
  summary      the instructions used to compact a long conversation
  title        the instructions used to name a session
  initialize   the instructions used by crush init
```

```bash
option prompt coder ~/.config/crush/prompts/coder.md.tpl
option prompt summary ~/.config/crush/prompts/summary.md
```

Paths go through the shell, so `~` and `$VARS` work. A relative path is
resolved against the directory of the config file that sets it. So
`option prompt coder .crush/coder.md.tpl` in a project's `crushrc` finds the
project's file, and `option prompt summary prompts/summary.md` in your global
`~/.config/crush/crushrc` finds `~/.config/crush/prompts/summary.md` from every
project. Both hold when Crush starts with `--cwd` or runs on a server.

Overrides layer like every other option: one in your global
`~/.config/crush/crushrc` applies everywhere, and a project config replaces
it name by name. Overriding `coder` in a project leaves a global `summary`
override in place.

In `crush.json`, the same settings live under `options.prompts`:

```json
{
  "options": {
    "prompts": {
      "coder": "~/.config/crush/prompts/coder.md.tpl",
      "summary": ".crush/summary.md"
    }
  }
}
```

For a single run, pass `--prompt name=path`. It can be repeated, wins over
any configured override, and resolves relative paths against the directory
you ran the command from:

```bash
crush --prompt coder=./terse-coder.md.tpl
crush run --prompt summary=./summary.md "tidy up the changelog"
```

When Crush runs through a server, every session in a directory shares one
workspace, so `--prompt` only applies to the session that opens it. A later
`--prompt` asking for different prompts fails rather than being ignored; close
the other sessions in that directory first.

Start from the prompt you are replacing rather than a blank file:
[coder][coder], [task][task], [plan][plan], [summary][summary], [title][title],
[initialize][initialize]. They all live in
[`internal/agent/templates`](https://github.com/charmbracelet/crush/tree/main/internal/agent/templates).

[coder]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/coder.md.tpl
[task]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/task.md.tpl
[plan]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/plan.md.tpl
[summary]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/summary.md
[title]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/title.md
[initialize]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/initialize.md.tpl

The `coder`, `task`, `plan`, and `initialize` prompts are Go templates. Your file
replaces the built-in one completely, so anything the built-in asked for is gone
unless you ask for it too. That includes the pieces you probably want:

```text
{{.AvailSkillXML}}        available skills
{{.WorkingDir}}           where Crush is running
{{.Platform}}             the host OS
{{.GitStatus}}            branch, status, and recent commits
```

Context files and language servers are lists rather than text, so pasting
`{{.ContextFiles}}` or `{{.Config.LSP}}` as-is prints raw Go data. Use the
blocks the built-in `coder` prompt uses instead. For AGENTS.md and friends from
the project (use `.GlobalContextFiles` for the ones from your global config):

```text
{{range .ContextFiles}}
<file path="{{.Path}}">
{{.Content}}
</file>
{{end}}
```

And to mention LSP diagnostics only when a language server is configured:

```text
{{if .Config.LSP}}
Diagnostics (lint/typecheck) are included in tool output.
{{end}}
```

A name that is not on the list above, a file that cannot be read, and a
template Crush cannot parse all fail at startup rather than mid-conversation.

#### `option ui`

Configure terminal UI presentation and completion-list limits.

```text
Usage:
  option ui <key> <value>

Available Keys:
  compact bool                  use the compact chat layout
  diff unified|split            choose unified or side-by-side diffs
  transparent bool              use the terminal background
  mouse bool                    enable terminal mouse capture for clicks,
                                selection, and scrolling in the TUI (default
                                true); disable to let the terminal emulator
                                or tmux handle text selection and copy/paste
  nerd-fonts bool               override Nerd Font glyph detection: true
                                forces glyphs on, false forces them off, and
                                unset keeps automatic detection (the NERDFONT
                                environment variable wins when both are set);
                                detection checks fonts on this machine, so
                                set it when running over SSH or when a Nerd
                                Font is installed but not used by the terminal
  reduce-motion bool            disable TUI animations, including spinners
                                and the home prompt transitions
  scrollbar string              control chat scrollbar visibility: default,
                                always, or never
  exit-banner default|compact|none
                                control the post-session banner: default shows
                                the Crush logo, compact shows only the resume
                                hint, none hides it entirely
  completions-max-depth int     maximum directory depth shown by completions
  completions-max-items int     maximum items returned to completions
```

```bash
option ui compact true
option ui diff unified
option ui transparent true
option ui mouse false
option ui nerd-fonts false
option ui reduce-motion true
option ui scrollbar always
option ui exit-banner compact
option ui completions-max-depth 4
option ui completions-max-items 200
```

> [!IMPORTANT]
> These skill paths load by default — you do NOT need `skill-path`
> for them: `.agents/skills`, `.crush/skills`, `.claude/skills`,
> `.cursor/skills`.

> [!NOTE]
> The command palette's "Disable Background Color" and "Disable Mouse"
> toggles always write to the global config. If a project config
> also sets `transparent` or `mouse`, project settings win on the next
> launch (see [Where config lives](#where-config-lives)), so the toggle can
> look like it silently reverted.

## Custom agents

Custom agents are Markdown files with YAML frontmatter. Crush discovers them
recursively from the directories listed in `agents_paths`, which you populate
with `option agent-path`.

```bash
option agent-path ~/.config/crush/agents
option agent-path ./.crush/agents
```

These directories load by default, so you do not need `agent-path` for them:
`$CRUSH_AGENTS_DIR` (when set), `~/.config/crush/agents`, and `.crush/agents`
in the working directory and each ancestor up to the git root. User paths are
searched first, then the global default, then the project directories; a later
definition of the same id wins.

```markdown
---
name: reviewer          # optional; defaults to the filename stem
description: Reviews code changes for correctness and style
base: coder             # optional; defaults to coder (primary) or task (subagent)
model: anthropic/claude#high  # optional provider/model#effort
mode: subagent          # subagent (default), primary, or all
tools: [read, grep, glob]     # optional; defaults to the base agent's tools
disabled: false
---
You are a meticulous code reviewer. Focus on correctness, edge cases, and
consistency with the surrounding code.
```

The body becomes the agent's instructions and is rendered as literal template
data, so `{{` sequences in it are preserved.

- `mode: subagent` agents are invokable by name through the `subagent` tool.
- `mode: primary` and `mode: all` agents appear in the agent picker.
- `tools` is an explicit allow-list; omit it to inherit the base agent's tools.
- `model` applies only when a subagent call does not pass its own `model`
  argument.

The ids `coder`, `task`, `plan`, `read`, and `write` are reserved. A custom
agent that uses one is ignored with a warning.

Plan mode only delegates to custom agents whose effective tools are all
read-only (`glob`, `grep`, `read`). Agents that can run `shell` or MCP tools are
refused under a plan parent, even though the built-in task subagent is allowed
there. This strictness is intentional; plan mode can still use the built-in
task subagent.

Editing an agent file triggers a hot reload within a couple of seconds: the
config is reloaded, custom primary agents are reconciled, and open clients are
notified. Hooks are not re-run with a dedicated event; they read the current
config lazily on the next event.

## Composing configs

Because it's Bash, a shared base config is just a `source`:

```bash
# Unix-like: ~/.config/crush/crushrc
# Windows:   %USERPROFILE%\.config\crush\crushrc
source ~/team/crush-base.sh    # sets up providers, a few skills

# …but on this machine, drop a skill path the base added and add my own.
option reset skill-path
option skill-path ~/my/skills
```

`remove`, `rm`, and `option reset` all act on whatever was set earlier in the
script or pulled in via `source`. Later lines win, just like a shell.

## Legacy JSON

`crush.json` is the original format and is now deprecated. We plan to support
it for the forseeable future, but new configuration options will only be added
to Bash-based config.

```jsonc
{
  "$schema": "https://charm.land/crush.json",
  "providers": {
    "anthropic": { "api_key": "$ANTHROPIC_API_KEY" },
  },
  "models": {
    "large": { "provider": "anthropic", "model": "claude-sonnet-4-20250514" },
  },
  "permissions": { "allowed_tools": ["read", "glob", "grep"] },
}
```

For a full reference, See the [JSON schema](../../schema.json).

### `options.working_dir`

`options.working_dir` is no longer honored. A working directory is now
session state: use the `/worktree` command to create or switch the active
session's worktree, or start a new session in the directory you want. An
existing value is ignored with a warning and left in place for one release.

In JSON, only selected string fields (API keys, URLs, MCP/LSP commands and args,
headers) are shell-expanded at load time. In `crushrc` there's no such list —
it's all just Bash, and values are expanded once, by Bash. A single-quoted
`'$FOO'` stays the literal text `$FOO`.

Both formats are trusted code: they run with your shell privileges before the UI
appears. Don't launch Crush in a directory whose config you haven't read.

---

## Whatcha think?

We'd love to hear your thoughts on this project. Need help? We gotchu. You can
find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

---

Part of [Charm](https://charm.land).

<a href="https://charm.land/"><img alt="The Charm logo" width="400" src="https://stuff.charm.sh/charm-banner-softy.jpg" /></a>

<!--prettier-ignore-->
Charm热爱开源 • Charm loves open source
