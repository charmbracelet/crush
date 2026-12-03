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
                                   turtle, system, auto, or off (default auto)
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
  pinentry-cache-timeout int       seconds Crush keeps an entered GPG
                                   passphrase in memory so repeated signing
                                   does not re-prompt; 0 disables it
                                   (default 0)
  cache-warming-interval int       seconds a tool runs before each cache
                                   warming request (default 240)

List Keys:
  context-path string             append a project context path
  global-context-path string      append a global context path
  skill-path string               append a skill directory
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

The setting applies to the agent's bash tool, `!` commands, and hooks. A
`crushrc` itself always runs with Turtle while its own configuration is
being read.

#### `option default-mode`

Select the mode Crush starts in.

- `normal` (default): ask before running anything that needs permission.
- `yolo`: skip permission prompts; dangerous commands stay blocked. Same as
  `-y`.
- `sysadmin`: skip permission prompts and allow dangerous commands too.
  Same as `-yy`.
- `plan`: start with the planning agent. New sessions start in plan mode
  too.

```bash
option default-mode plan
```

The `-y` and `-yy` flags take precedence over the configured mode, and
`--normal` brings back permission prompts for one launch when the configured
mode is `yolo` or `sysadmin`. The configured mode only shapes interactive
sessions: `crush run` always codes, and skips the dangerous command block
list only when `-yy` is given. In client/server mode a project the server
already has open keeps the mode it is running in.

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
option ui scrollbar always
option ui exit-banner compact
option ui completions-max-depth 4
option ui completions-max-items 200
```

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
