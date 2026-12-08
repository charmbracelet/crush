---
title: Options
summary: Configure general Crush behavior, paths, attribution, and the terminal UI.
description: Reference for Crush's option command, covering boolean, string, integer, and list keys, coreutils, the default mode, prompt overrides, and terminal UI settings.
tags: configuration, options, terminal-ui, reference
---

Boolean values are optional and default to `true`.

```text
Usage:
  option <key> [value]
  option [command]

Available Commands:
  reset     Clear every value from a list option
  prompt    Replace a built-in prompt with your own file
  ui        Configure terminal UI behavior

Boolean Keys:
  debug                          enable debug logging
  debug-lsp                      enable LSP debug logging
  auto-lsp                       automatically configure language servers
                                 (default true)
  progress                       show progress indicators (default true)
  pinentry-integrated            render GPG passphrase prompts as a native
                                 Crush dialog instead of an external
                                 pinentry program; never modifies GPG or
                                 git configuration (default true)
  cache-warming                  keep the prompt cache warm during long tool
                                 runs (default false)
  auto-update                    install new versions of Crush in the
                                 background when it starts (default false)
  metrics                        send anonymous usage metrics (default true)
  auto-summarize                 automatically summarize long conversations
                                 (default true)
  provider-auto-update           update the provider catalog automatically
                                 (default true)
  default-providers              include built-in providers (default true)
  subagents                      let agents start subagents (default true)
  attribution-generated-with     add the Generated with Crush line
                                 (default true)

String Keys:
  data-directory string            directory for project data and state
                                   (default .crush)
  initialize-as string             context filename created by crush init
                                   (default AGENTS.md)
  notifications string             notification style: auto, native, osc, bell,
                                   or disabled (default auto)
  coreutils string                 core utilities used by shell commands:
                                   turtle, system, auto, or off (default auto)
  default-mode string              mode Crush starts in: normal, yolo,
                                   sysadmin, or plan (default normal)
  attribution-trailer-style string attribution trailer: none, co-authored-by,
                                   or assisted-by (default assisted-by)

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
  pinentry-cache-timeout int       seconds Crush keeps an entered GPG
                                   passphrase in memory so repeated signing
                                   does not re-prompt; 0 disables it
                                   (default 0)
  cache-warming-interval int       seconds a tool runs before each cache
                                   warming request (default 240)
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
```

List keys take one value per call. Repeat the line to add more.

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

A few details worth knowing:

- `subagents false` removes the tools agents use to start and manage other
  agents (`agent`, `agent_dispatch`, `agent_send`, `agent_status`,
  `agent_stop`, and `agentic_fetch`).
- `default-providers false` ignores every built-in provider, so each provider
  must be fully defined in your config, with its base URL, models, and API key.
- `data-directory` is resolved against the working directory when it's
  relative. By default Crush uses the closest existing `.crush` directory up to
  the root of the Git repository, or creates one in the working directory.
- `auto-update` installs a new version of Crush as soon as Crush starts,
  while you keep working, and the status bar says when it is ready. Updates
  that need your password or a terminal are offered in the popup instead.
  See [Updating Crush](/advanced/updates).
- `max-background-jobs` applies per session. Across all sessions, at most 500
  jobs run at once, or this many if it is higher.
- `auto-summarize-threshold` sets how full the model's context window may get,
  in percent, before Crush summarizes the conversation. `option
  auto-summarize-threshold 90` summarizes once 90% of the window is used.
  Without it, Crush summarizes when 20k tokens are left on windows larger
  than 200k tokens, and at 80% on smaller ones. It has no effect when
  `auto-summarize` is off.
- For `export`ed variables, see
  [Environment variables](/configuration/index#environment-variables).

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
| `option cache-warming`               | `options.cache_warming`                     |
| `option auto-update`                 | `options.auto_update`                       |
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
| `option pinentry-cache-timeout`      | `options.pinentry_cache_timeout`            |
| `option cache-warming-interval`      | `options.cache_warming_interval`            |
| `option auto-summarize-threshold`    | `options.auto_summarize_threshold`          |
| `option context-path`                | `options.context_paths`                     |
| `option global-context-path`         | `options.global_context_paths`              |
| `option skill-path`                  | `options.skills_paths`                      |
| `option global-skill-path`           | `options.global_skills_paths`               |
| `option disable-skill`               | `options.disabled_skills`                   |
| `option prompt <name> <path>`        | `options.prompts.<name>`                    |
| `option ui compact`                  | `options.tui.compact_mode`                  |
| `option ui diff`                     | `options.tui.diff_mode`                     |
| `option ui transparent`              | `options.tui.transparent`                   |
| `option ui mouse`                    | `options.tui.mouse`                         |
| `option ui nerd-fonts`               | `options.tui.nerd_fonts`                    |
| `option ui key-glyphs`               | `options.tui.key_glyphs`                    |
| `option ui scrollbar`                | `options.tui.scrollbar`                     |
| `option ui exit-banner`              | `options.tui.exit_banner`                   |
| `option ui release-notes`            | `options.tui.release_notes`                 |
| `option ui update-prompt`            | `options.tui.update_prompt`                 |
| `option ui completions-max-depth`    | `options.tui.completions.max_depth`         |
| `option ui completions-max-items`    | `options.tui.completions.max_items`         |

## `option coreutils`

Select which implementation of the Unix core utilities Crush's shell runs
for commands like `ls`, `find`, or `sed`.

- `turtle`: always run
  [`charm.land/turtle`](https://github.com/charmbracelet/turtle)'s
  implementations.
- `system`: prefer the system utilities found in `PATH`, falling back to
  Turtle when one is missing.
- `auto` (default): Turtle on Windows, the system utilities elsewhere.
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

## `option default-mode`

Select the mode Crush starts in.

- `normal` (default): ask before running anything that needs permission.
- `yolo`: skip permission prompts; dangerous commands stay blocked. Same as
  `-y`.
- `sysadmin`: skip permission prompts and allow dangerous commands too.
  Same as `-yy`.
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

The `-y` and `-yy` flags take precedence over the configured mode, and
`--normal` brings back permission prompts for one launch when the configured
mode is `yolo` or `sysadmin`. The configured mode only shapes interactive
sessions: `crush run` always codes, and skips the dangerous command block
list only when `-yy` is given. In client/server mode a project the server
already has open keeps the mode it is running in. To change which commands
count as dangerous, see [Permissions](/configuration/permissions#shell-commands).

## `option reset`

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
```

`option reset` is most useful after a `source`, to drop values a shared base
config added. See [Composing configs](/configuration/index#composing-configs).

## `option prompt`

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

<code-group>

```bash title="crushrc"
option prompt coder ~/.config/crush/prompts/coder.md.tpl
option prompt summary ~/.config/crush/prompts/summary.md
```

```json title="crush.json"
{
  "options": {
    "prompts": {
      "coder": "~/.config/crush/prompts/coder.md.tpl",
      "summary": "~/.config/crush/prompts/summary.md"
    }
  }
}
```

</code-group>

`~` and `$VARS` work in paths. A relative path is resolved against the
directory of the config file that sets it. So `option prompt coder
.crush/coder.md.tpl` in a project's `crushrc` finds the project's file, and
`option prompt summary prompts/summary.md` in your global
`~/.config/crush/crushrc` finds `~/.config/crush/prompts/summary.md` from every
project. Both hold when Crush starts with `--cwd` or runs on a server.

Overrides layer like every other option: one in your global
`~/.config/crush/crushrc` applies everywhere, and a project config replaces
it name by name. Overriding `coder` in a project leaves a global `summary`
override in place.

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

## `option ui`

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
  key-glyphs bool                show ctrl, alt, and shift as glyphs (⌃ ⌥ ⇧)
                                 in key hints: true forces glyphs on, false
                                 forces them off, and unset keeps the
                                 platform default (glyphs on macOS, spelled
                                 out elsewhere)
  scrollbar string              control chat scrollbar visibility: default,
                                always, or never
  exit-banner default|compact|none
                                control the post-session banner: default shows
                                the Crush logo, compact shows only the resume
                                hint, none hides it entirely
  release-notes bool            offer the release notes on the first start of
                                a new stable version (default true); they stay
                                available under What's New in the commands
  update-prompt bool            offer new versions of Crush in a popup
                                (default true); when off, the status bar says
                                one is available and Update Crush in the
                                commands opens the popup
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
option ui scrollbar always
option ui exit-banner compact
option ui release-notes false
option ui update-prompt false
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
      "scrollbar": "always",
      "exit_banner": "compact",
      "release_notes": false,
      "update_prompt": false,
      "completions": { "max_depth": 4, "max_items": 200 }
    }
  }
}
```

</code-group>

<callout type="warn">
These skill paths load by default — you do NOT need `skill-path`
for them: `.agents/skills`, `.crush/skills`, `.claude/skills`,
`.cursor/skills`.
</callout>

<callout type="note">
The command palette's "Disable Background Color" and "Disable Mouse"
toggles always write to the global config. If a project config
also sets `transparent` or `mouse`, project settings win on the next
launch (see [Where config lives](/configuration/index#where-config-lives)),
so the toggle can look like it silently reverted.
</callout>
