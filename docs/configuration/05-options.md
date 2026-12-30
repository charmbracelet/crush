---
title: Options
summary: Tune logging, providers, context, caching, skills, attribution, and terminal behavior from one config surface.
description: Reference Crush settings for core utilities, startup modes, cache warming, environment exports, prompt overrides, completions, terminal UI, scrollbars, and exit banners.
tags: option, coreutils, option reset, Environment variables, option ui
---

Configure general Crush behavior, paths, attribution, and the terminal UI.
Boolean values are optional and default to `true`.

```text
Usage:
  option <key> [value]
  option [command]

Available Commands:
  reset       Clear every value from a list option
  ui          Configure terminal UI behavior
  compaction  Configure how sessions are compacted
  tracing     Configure where runs are traced to

Boolean Keys:
  debug                          enable debug logging
  debug-lsp                      enable LSP debug logging
  auto-lsp                       automatically configure language servers
  progress                       show progress indicators
  pinentry-integrated            render GPG passphrase prompts as a native
                                 Crush dialog instead of an external
                                 pinentry program; never modifies GPG or
                                 git configuration (default true)
  save-plans                     save finished plans to .crush/plans
                                 (default true)
  compact-prompt                 use the compact coder prompt; false restores
                                 the full one (default true)
  redact-secrets                 hide API keys, tokens, and passwords from
                                 the model (default true)
  cache-warming                  keep the prompt cache warm during long tool
                                 runs (default false)
  metrics                        send anonymous usage metrics
  auto-summarize                 automatically summarize long conversations
  provider-auto-update           update the provider catalog automatically
  default-providers              include built-in providers
  subagents                      let agents start subagents (agent,
                                 agent_dispatch, agentic_fetch)
  attribution-generated-with     add the Generated with Crush line

String Keys:
  data-directory string            directory for project data and state
  initialize-as string             context filename created by crush init
  notifications string             notification style: auto, native, osc, bell,
                                   or disabled
  coreutils string                 core utilities used by shell commands:
                                   turtle, system, auto, or off (default
                                   turtle)
  default-mode string              mode Crush starts in: normal, yolo,
                                   sysadmin, or plan (default normal)
  attribution-trailer-style string attribution trailer: none, co-authored-by,
                                   or assisted-by

Integer Keys:
  request-timeout int              seconds before an LLM request is aborted;
                                   streaming responses are only aborted after
                                   this much inactivity between tokens, while
                                   the wait for the first token gets at least
                                   five minutes; 0 waits forever
                                   (default 60)
  max-background-jobs int          background shell jobs allowed to run at
                                   once; finished jobs never count against it
                                   (default 50)
  max-subagent-steps int           model steps a subagent may take in one
                                   turn before it must wrap up and report
                                   (default 350)
  pinentry-cache-timeout int       seconds Crush keeps an entered GPG
                                   passphrase in memory so repeated signing
                                   does not re-prompt; 0 disables it
                                   (default 0)
  cache-warming-interval int       seconds since the last request before
                                   the cache is warmed while a tool runs;
                                   Claude models use 240 when it is 300 or
                                   more (default 240)
  auto-summarize-threshold int     percentage of the context window that may
                                   fill before the conversation is
                                   summarized, 1 to 99 (default: 20k tokens
                                   left on windows over 200k, otherwise 80)

List Keys:
  context-path string             append a project context path
  global-context-path string      append a global context path
  skill-path string               append a skill directory
  global-skill-path string        replace the default global skill
                                   directories (repeatable)
  disable-skill string            hide a skill from the agent
  enable-tool string              give the agent an opt-in tool (the LSP
                                   refactoring and lookup tools)
```

<code-group>

```bash title="crushrc"
option progress false
option skill-path ./skills
option attribution-trailer-style assisted-by
```

```json title="crush.json"
{
  "options": {
    "progress": false,
    "skills_paths": ["./skills"],
    "attribution": { "trailer_style": "assisted-by" }
  }
}
```

</code-group>

List keys take one value per call. Repeat the line to add more.

A few details worth knowing:

- `subagents false` removes the tools agents use to start and manage other
  agents (`agent`, `agent_dispatch`, `agent_send`, `agent_status`,
  `agent_stop`, and `agentic_fetch`).
- `redact-secrets false` sends tool output, `!` commands, and attachments to
  the model without hiding the secrets in them. See
  [Secret Redaction](/advanced/secret-redaction).
- `default-providers false` ignores every built-in provider, so each provider
  must be fully defined in your config, with its base URL, models, and API key.
- `data-directory` is resolved against the working directory when it's
  relative. By default Crush uses the closest existing `.crush` directory up to
  the root of the Git repository, or creates one in the working directory.
- `max-background-jobs` applies per session. Across all sessions, at most 500
  jobs run at once, or this many if it is higher.
- `max-subagent-steps` caps one subagent turn. A subagent that reaches the cap
  gets one final tool-free step to report progress, and the parent can continue
  it with `agent_send`. Zero or negative restores the default.
- `auto-summarize-threshold` sets how full the model's context window may get,
  in percent, before Crush summarizes the conversation. `option
  auto-summarize-threshold 90` summarizes once 90% of the window is used.
  Without it, Crush summarizes when 20k tokens are left on windows larger
  than 200k tokens, and at 80% on smaller ones. It has no effect when
  `auto-summarize` is off.
- To tune what a compaction keeps, see [`option compaction`](#option-compaction).
- For `export`ed variables, see [Environment variables](#environment-variables).

## In crush.json

Option keys are kebab-case in `crushrc` and snake_case under `options` in
`crush.json`. Keys phrased positively in `crushrc` are stored negated in JSON:
`option metrics false` is `"disable_metrics": true`.

| crushrc                              | crush.json                                  |
| ------------------------------------ | ------------------------------------------- |
| `option debug`                       | `options.debug`                             |
| `option debug-lsp`                   | `options.debug_lsp`                         |
| `option auto-lsp`                    | `options.auto_lsp`                          |
| `option progress`                    | `options.progress`                          |
| `option pinentry-integrated`         | `options.pinentry_integrated`               |
| `option save-plans`                 | `options.save_plans`                        |
| `option redact-secrets`              | `options.redact_secrets`                    |
| `option compact-prompt`             | `options.compact_prompt`                    |
| `option cache-warming`               | `options.cache_warming`                     |
| `option metrics false`               | `options.disable_metrics: true`             |
| `option auto-summarize false`        | `options.disable_auto_summarize: true`      |
| `option provider-auto-update false`  | `options.disable_provider_auto_update: true` |
| `option default-providers false`     | `options.disable_default_providers: true`   |
| `option subagents false`             | `options.disable_subagents: true`           |
| `option attribution-generated-with`  | `options.attribution.generated_with`        |
| `option attribution-trailer-style`   | `options.attribution.trailer_style`         |
| `option data-directory`              | `options.data_directory`                    |
| `option initialize-as`               | `options.initialize_as`                     |
| `option notifications`               | `options.notifications`                     |
| `option coreutils`                   | `options.coreutils`                         |
| `option default-mode`                | `options.default_mode`                      |
| `option request-timeout`             | `options.request_timeout`                   |
| `option max-background-jobs`         | `options.max_background_jobs`               |
| `option max-subagent-steps`          | `options.max_subagent_steps`                |
| `option pinentry-cache-timeout`      | `options.pinentry_cache_timeout`            |
| `option cache-warming-interval`      | `options.cache_warming_interval`            |
| `option auto-summarize-threshold`    | `options.auto_summarize_threshold`          |
| `option compaction tail-tokens`      | `options.compaction.tail_tokens`            |
| `option compaction prune-tool-results` | `options.compaction.prune_tool_results`   |
| `option compaction observe-memory`   | `options.compaction.observe_memory`         |
| `option tracing endpoint`            | `options.tracing.endpoint`                  |
| `option tracing protocol`            | `options.tracing.protocol`                  |
| `option tracing header`              | `options.tracing.headers`                   |
| `option tracing service-name`        | `options.tracing.service_name`              |
| `option tracing capture-content`     | `options.tracing.capture_content`           |
| `option context-path`                | `options.context_paths`                     |
| `option global-context-path`         | `options.global_context_paths`              |
| `option skill-path`                  | `options.skills_paths`                      |
| `option global-skill-path`           | `options.global_skills_paths`               |
| `option disable-skill`               | `options.disabled_skills`                   |
| `option enable-tool`                 | `options.enabled_tools`                     |
| `option prompt <name> <path>`        | `options.prompts.<name>`                    |
| `option ui compact`                  | `options.tui.compact_mode`                  |
| `option ui diff`                     | `options.tui.diff_mode`                     |
| `option ui transparent`              | `options.tui.transparent`                   |
| `option ui mouse`                    | `options.tui.mouse`                         |
| `option ui nerd-fonts`               | `options.tui.nerd_fonts`                    |
| `option ui key-glyphs`               | `options.tui.key_glyphs`                    |
| `option ui images`                   | `options.tui.images`                        |
| `option ui scrollbar`                | `options.tui.scrollbar`                     |
| `option ui exit-banner`              | `options.tui.exit_banner`                   |
| `option ui timestamps`               | `options.tui.timestamps`                    |
| `option ui completions-max-depth`    | `options.tui.completions.max_depth`         |
| `option ui completions-max-items`    | `options.tui.completions.max_items`         |

#### `option coreutils`

Select which implementation of the Unix core utilities Crush's shell runs
for commands like `ls`, `find`, or `sed`.

- `turtle` (default): always run
  [`charm.land/turtle`](https://github.com/charmbracelet/turtle)'s
  implementations.
- `system`: prefer the system utilities found in PATH, falling back to
  Turtle when one is missing.
- `auto`: Turtle on Windows, the system utilities elsewhere.
- `off`: skip the coreutils middleware entirely, so every core utility
  resolves through the host system.

<code-group>

```bash title="crushrc"
option coreutils turtle
```

```json title="crush.json"
{
  "options": { "coreutils": "turtle" }
}
```

</code-group>

The setting applies to the agent's bash tool, `!` commands, and hooks. A
`crushrc` itself always runs with Turtle while its own configuration is
being read.

#### `option default-mode`

Select the mode Crush starts in.

- `normal` (default): ask before running anything that needs permission.
- `yolo`: skip permission prompts; dangerous commands stay blocked. Same as
  `-y`.
- `sysadmin`: skip permission prompts and allow dangerous commands too.
  Same as `-yy` or `--sysadmin`.
- `plan`: start with the planning agent. New sessions start in plan mode
  too.

<code-group>

```bash title="crushrc"
option default-mode plan
```

```json title="crush.json"
{
  "options": { "default_mode": "plan" }
}
```

</code-group>

The `-y`, `-yy`, and `--sysadmin` flags take precedence over the configured
mode, and `--normal` brings back permission prompts for one launch when the
configured mode is `yolo` or `sysadmin`. The configured mode only shapes
interactive sessions: `crush run` always codes, and skips the dangerous
command block list only when `-yy` or `--sysadmin` is given. In client/server
mode a project the server already has open keeps the mode it is running in.
To change which commands count as dangerous, see
[Permissions](/configuration/permissions#shell-commands).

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
  global-skill-path     restore the default global skill directories
  disable-skill         clear disabled skill names
  enable-tool           clear enabled opt-in tools
```

`option reset` is most useful after a `source`, to drop values a shared base
config added. See [Composing configs](/configuration#composing-configs).

#### `option compaction`

Tune what Crush keeps when it compacts a long session into a checkpoint.

```text
Usage:
  option compaction <key> <value>

Available Keys:
  tail-tokens int               tokens of the most recent conversation a
                                compaction keeps word for word instead of
                                summarizing; capped at 25% of the model's
                                context window, 0 keeps the default (15% of
                                the window)
  prune-tool-results bool       once the context window is 60% full, replace
                                the output of older tool calls with a
                                one-line note naming what ran; stored history
                                is never changed (default true)
  observe-memory bool           record the session's decisions and
                                constraints after each turn and keep them
                                word for word beside every checkpoint; costs
                                one small-model call per turn (default false)
```

Like `option ui`, `option compaction` keys always take a value.

<code-group>

```bash title="crushrc"
option compaction tail-tokens 40000
option compaction prune-tool-results false
option compaction observe-memory true
```

```json title="crush.json"
{
  "options": {
    "compaction": {
      "tail_tokens": 40000,
      "prune_tool_results": false,
      "observe_memory": true
    }
  }
}
```

</code-group>

#### `option tracing`

Send OpenTelemetry traces of each run to a collector: one span for the run,
with one per model step and one per tool call under it. Tracing is off until
an endpoint is set. [Tracing](/integrations/tracing) describes the spans, the
environment variables, and what to know before turning it on.

```text
Usage:
  option tracing <key> <value>

Available Keys:
  endpoint string               OTLP/HTTP address traces are sent to; a base
                                URL takes the usual /v1/traces path
  protocol string               http/protobuf (default) or json
  header string                 one "Name=value" header per call, sent with
                                every export; a collector that wants a
                                credential gets it here
  service-name string           the service in the traces, and the agent name
                                each run is listed under (default crush)
  capture-content bool          keep what the model and the tools read and
                                wrote in the spans (default true)
```

Like `option ui`, `option tracing` keys always take a value.

<code-group>

```bash title="crushrc"
option tracing endpoint https://collector.example
option tracing service-name my-agent
option tracing header 'Authorization=Bearer my-token'
option tracing capture-content false
```

```json title="crush.json"
{
  "options": {
    "tracing": {
      "endpoint": "https://collector.example",
      "service_name": "my-agent",
      "headers": {
        "Authorization": "Bearer my-token"
      },
      "capture_content": false
    }
  }
}
```

</code-group>

#### Environment variables

Variables you `export` in a `crushrc` are set in Crush's environment when it
starts, before providers are configured, the same as the `env` object in
`crush.json`. This is useful for variables that affect provider
authentication (e.g. the AWS SDK credential chain) without wrapping the
`crush` command in a shell script or exporting them in your shell profile.
Only variables the script exports or changes count; the environment Crush
inherited is left alone.

<code-group>

```bash title="crushrc"
export AWS_PROFILE=work
```

```json title="crush.json"
{
  "env": {
    "AWS_PROFILE": "work"
  }
}
```

</code-group>

Anything a sourced script exports comes along too. To override it, export
again after the `source`; the last assignment wins, as in any shell.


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
  key-glyphs bool               show ctrl, alt, and shift as glyphs (⌃ ⌥ ⇧)
                                in key hints (default: false)
  images bool                   show pictures the agent views (default
                                true); terminals without graphics get
                                colored half blocks
  scrollbar string              control chat scrollbar visibility: default,
                                always, or never
  exit-banner default|compact|none
                                control the post-session banner: default shows
                                the Crush logo, compact shows only the resume
                                hint, none hides it entirely
  timestamps 12h|24h|off        choose the completion timestamp format (default
                                24h); off hides the timestamp
  completions-max-depth int     maximum directory depth shown by completions
  completions-max-items int     maximum items returned to completions
```

Unlike other boolean options, `option ui` keys always take a value.

<code-group>

```bash title="crushrc"
option ui compact true
option ui diff unified
option ui transparent true
option ui mouse false
option ui nerd-fonts false
option ui key-glyphs false
option ui images false
option ui scrollbar always
option ui exit-banner compact
option ui timestamps 12h
option ui completions-max-depth 4
option ui completions-max-items 200
```

```json title="crush.json"
{
  "options": {
    "tui": {
      "compact_mode": true,
      "diff_mode": "unified",
      "transparent": true,
      "mouse": false,
      "nerd_fonts": false,
      "key_glyphs": false,
      "images": false,
      "scrollbar": "always",
      "exit_banner": "compact",
      "timestamps": "12h",
      "completions": {
        "max_depth": 4,
        "max_items": 200
      }
    }
  }
}
```

</code-group>

Completion timestamps use the local timezone and include the date for replies
from an earlier day. The JSON equivalent is `options.tui.timestamps`.

<callout type="warn">
These skill paths load by default — you do NOT need `skill-path`
for them: `.agents/skills`, `.crush/skills`, `.claude/skills`,
`.cursor/skills`.
</callout>

<callout type="note">
The command palette's "Disable Background Color" and "Disable Mouse"
toggles always write to the global config. If a project config
also sets `transparent` or `mouse`, project settings win on the next
launch (see [Where config lives](/configuration#where-config-lives)), so the
toggle can look like it silently reverted.
</callout>
