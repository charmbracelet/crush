---
title: Widget, Schedule & Palette Reference
summary: The widget, schedule, and palette commands add text, timed jobs, and command palette entries to Crush, and the crush command lets their jobs call back into it.
description: Reference for Crush's widget, schedule, and palette commands, covering every crushrc flag and JSON field, cron expressions, the crush callback verbs, and the environment plugin jobs run with.
tags: plugins, widgets, schedules, command-palette, reference
---

The `widget`, `schedule`, and `palette` commands declare what a plugin adds to
Crush itself rather than to the agent: text drawn in the TUI, jobs run on a
timer, and entries in the command palette. They work in any `crushrc`, but
they're mostly what plugins are made of. For a gentler walkthrough, see
[Widgets](/plugins/widgets), [Schedules](/plugins/schedules), [Palette
Commands](/plugins/palette-commands), and [Plugin Jobs](/plugins/jobs).

In JSON, they live under the top-level `widgets`, `schedules`, and
`palette_commands` objects, keyed by name.

## `widget`

```text
Usage:
  widget [command]

Available Commands:
  add       Add or update a widget
  frame     Add a frame to a widget
  remove    Remove a widget
  rm        Alias for remove
```

### `widget add`

Add a widget, or update an existing widget with the same name. A widget shows
its frames, its command's output, or the frames until that output arrives.

```text
Usage:
  widget add <name> [flags]

Flags:
      --slot string              where the widget is drawn (default above-prompt)
      --align string             left, center, or right (default left)
      --color string             a hex code, an ANSI index (0-255), or a
                                 Charmtone name
      --command string           shell command whose output becomes the text
      --every duration           run the command again this often, at least 1s
                                 (default: run it once)
      --timeout int              timeout in seconds for one run (default 10)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            hide the widget
```

<code-group>

```bash title="crushrc"
widget add clock --align right --color Squid \
  --command 'date +%H:%M' --every 30s
```

```json title="crush.json"
{
  "widgets": {
    "clock": {
      "align": "right",
      "color": "Squid",
      "command": "date +%H:%M",
      "every": "30s"
    }
  }
}
```

</code-group>

The flags map to JSON fields of the same name; `--env` fills the `env` object.
Durations are strings with a unit, like `150ms`, `30s`, or `1h30m`.

- `above-prompt`, the strip between the chat and the prompt editor, is the
  only slot for now.
- `--align` moves the widget as one block, so ASCII art keeps its shape.
  Lines wider than the slot are cut with `…`, not wrapped.
- Charmtone names, like `Dolly` or `Guac`, are case-insensitive. A color that
  isn't recognized is ignored.
- The command runs as soon as the landing screen or a chat shows, then every
  `--every`. Its output, trailing newlines trimmed and cut to 20 lines,
  replaces the frames, and empty output hides the widget. A run that fails or
  times out keeps the last text and logs a warning.
- Widgets show on the landing screen and in a chat, stacked in name order.
  Each takes the height of its tallest frame, or of its text. A widget that
  would leave the pane above it fewer than 5 rows is left out, and all of
  them hide while an inline editor, like the agent's questions or the plan
  handoff, holds the prompt area.
- Animations pause while the terminal reports that its window isn't focused.

### `widget frame`

Add a frame to a widget, creating the widget if needed. Frames show in turn,
each for its duration, and loop, so one frame is a still widget and several
are an animation.

```text
Usage:
  widget frame <name> [flags]

Flags:
      --text string              the frame's text (default: read from stdin)
      --duration duration        how long the frame shows (default 1s)
      --color string             text color of this frame (default: the
                                 widget's)
```

<code-group>

```bash title="crushrc"
widget frame face --duration 2s <<'EOF'
(o o)
 ---
EOF
widget frame face --duration 150ms --text $'(- -)\n ---'
```

```json title="crush.json"
{
  "widgets": {
    "face": {
      "frames": [
        { "text": "(o o)\n ---", "duration": "2s" },
        { "text": "(- -)\n ---", "duration": "150ms" }
      ]
    }
  }
}
```

</code-group>

- Without `--text`, the frame is all of stdin, so a quoted here-document passes
  ASCII art untouched. The newline that ends the input is dropped, and leading
  spaces stay. With no text either way, the command fails.
- In JSON, the frames are the `frames` array, in order.
- A frame shows for at least 50ms, however short its duration.
- Frames from different config files add up: a later file appends frames
  rather than replacing them.

### `widget remove`

Remove a widget declared earlier in the same file. To turn off a widget
another file declares, use `widget add <name> --disabled true`.

```text
Usage:
  widget remove <name>
  widget rm <name>
```

## `schedule`

```text
Usage:
  schedule [command]

Available Commands:
  add       Add or update a scheduled job
  remove    Remove a scheduled job
  rm        Alias for remove
```

### `schedule add`

Add a job the TUI runs while it's open, or update an existing one with the
same name. A job needs `--every` or `--cron`, and a `--command`, a
`--prompt`, or both.

```text
Usage:
  schedule add <name> [flags]

Flags:
      --every duration           run at this interval, at least 1m
      --cron string              run whenever this cron expression matches
      --command string           shell command to run
      --prompt string            prompt sent to the agent, expanded when the
                                 job runs
      --timeout int              timeout in seconds for one run (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            stop the job from running
```

<code-group>

```bash title="crushrc"
schedule add standup --cron "0 9 * * mon-fri" \
  --command 'git fetch --quiet' \
  --prompt 'Summarize the commits on origin/main since yesterday:

$(git log --oneline --since=yesterday origin/main)'
```

```json title="crush.json"
{
  "schedules": {
    "standup": {
      "cron": "0 9 * * mon-fri",
      "command": "git fetch --quiet",
      "prompt": "Summarize the commits on origin/main since yesterday:\n\n$(git log --oneline --since=yesterday origin/main)"
    }
  }
}
```

</code-group>

The flags map to JSON fields of the same name; `--env` fills the `env` object.

- Jobs run while the TUI shows the landing screen or a chat. The first run
  comes after the first interval or at the next cron match, never at startup,
  and runs missed while Crush was closed aren't made up. A job that came due
  while the computer slept runs once, within about a minute of waking, without
  repeating the runs it missed.
- A run still going when the next one is due makes that one skip.
- With both `--command` and `--prompt`, the prompt is only expanded and sent
  once the command succeeds.
- A run that fails or times out shows in the status bar, naming the schedule.
- Every prompt is a real agent turn and costs tokens like one you type.

### Cron expressions

`--cron` takes five fields, matched in local time:

| Field        | Values                                          |
| ------------ | ----------------------------------------------- |
| minute       | `0`-`59`                                        |
| hour         | `0`-`23`                                        |
| day of month | `1`-`31`                                        |
| month        | `1`-`12` or `jan`-`dec`                         |
| day of week  | `0`-`7` or `sun`-`sat` (`0` and `7` are Sunday) |

- Each field is a comma-separated list of `*`, a value, or a range like
  `9-17`, and each of those can take a step, like `*/15` or `9-17/2`. A value
  with a step, like `5/15`, runs to the end of the field.
- Names are case-insensitive and work in ranges, as in `mon-fri`.
- When both day fields are restricted (neither starts with `*`), a day
  matches if either one does, as in crontab. Otherwise both must.
- `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly`, and
  `@annually` stand in for whole expressions.

### `schedule remove`

Remove a job declared earlier in the same file. To turn off a job another
file declares, use `schedule add <name> --disabled true`.

```text
Usage:
  schedule remove <name>
  schedule rm <name>
```

## `palette`

```text
Usage:
  palette [command]

Available Commands:
  add       Add or update a palette command
  remove    Remove a palette command
  rm        Alias for remove
```

### `palette add`

Add an entry to the command palette, or update an existing one with the same
name. An entry needs a `--command`, a `--prompt`, or both.

```text
Usage:
  palette add <name> [flags]

Flags:
      --title string             name shown in the palette (default: <name>)
      --description string       shown beside the name
      --command string           shell command to run
      --prompt string            prompt sent to the agent, expanded once the
                                 command succeeds
      --param NAME DESC          a parameter asked for before it runs
                                 (repeatable)
      --required string          a parameter that can't be left empty
                                 (repeatable)
      --timeout int              timeout in seconds for one run (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            hide the command from the palette
```

<code-group>

```bash title="crushrc"
palette add review-pr --title "Review a pull request" \
  --param number "Pull request number" --required number \
  --param focus "Anything to focus on" \
  --command 'gh pr view "$number" > /dev/null' \
  --prompt 'Review pull request #$number${focus:+, focusing on $focus}:

$(gh pr diff "$number")'
```

```json title="crush.json"
{
  "palette_commands": {
    "review-pr": {
      "title": "Review a pull request",
      "params": {
        "number": "Pull request number",
        "focus": "Anything to focus on"
      },
      "required": ["number"],
      "command": "gh pr view \"$number\" > /dev/null",
      "prompt": "Review pull request #$number${focus:+, focusing on $focus}:\n\n$(gh pr diff \"$number\")"
    }
  }
}
```

</code-group>

The flags map to JSON fields of the same name, with two exceptions: `--param`
fills the `params` object and `--env` the `env` object. `--required` appends
to the `required` array.

- The entry is in the command palette's **User** list (<kbd>ctrl+p</kbd>,
  then <kbd>tab</kbd>), under its title, with its description beside it.
- Picking it opens a dialog for its parameters: the required ones first, in
  the order listed, then the rest by name. A required field can't be left
  empty. Without parameters, it runs right away.
- Every parameter is a shell variable of the same name for the command and
  the prompt, empty when left blank. Values are quoted, so input never runs as
  code.
- An entry that's still running isn't started again; picking it shows a
  warning instead.
- A run that fails or times out shows in the status bar, naming the command.

### `palette remove`

Remove an entry declared earlier in the same file. To hide an entry another
file declares, use `palette add <name> --disabled true`.

```text
Usage:
  palette remove <name>
  palette rm <name>
```

## Jobs

Widget commands, schedules, and palette commands run as jobs, in the TUI:

- The command runs in the embedded shell, in the project directory, as
  trusted code, without a permission prompt. Stdin is empty.
- A job past its timeout is stopped. Defaults are 10 seconds for widgets and
  60 for schedules and palette commands.
- Only a widget's output is used. A failure in a schedule or palette command
  is reported in the status bar with the exit code and the first line of
  stderr; a widget's is logged.
- `--prompt` is expanded like the body of an unquoted here-document once the
  command succeeds, except that backticks stay literal: parameters, `$VARS`,
  and `$(commands)` expand, and `\$` is a literal dollar sign. It runs in its
  own shell, so variables the command set aren't visible. A prompt that
  expands to nothing isn't sent.
- Prompts, from `--prompt` or `crush prompt`, go to the session on screen when
  the job ends, or to a new session from the landing screen, and queue behind
  a busy agent like typed prompts. Only schedules and palette commands send
  them.

The environment is Crush's own, plus `--env`, `CRUSH=1`, `AGENT=crush`,
`AI_AGENT=crush`, and:

| Variable             | Value                                                                   |
| -------------------- | ----------------------------------------------------------------------- |
| `CRUSH_TRIGGER`      | `widget`, `schedule`, or `palette`                                      |
| `CRUSH_TRIGGER_NAME` | The widget's, schedule's, or palette command's name                     |
| `CRUSH_SESSION_ID`   | The session on screen when the job started; empty on the landing screen |
| `CRUSH_PROJECT_DIR`  | The project directory                                                   |
| `CRUSH_VERSION`      | The running Crush version                                               |
| `CRUSH_PLUGIN_FILE`  | The script that declared the code being run                             |
| `CRUSH_PLUGIN_DIR`   | The directory of that script                                            |

The command sees the script that set `--command`, and the prompt's `$(...)`
the one that set `--prompt`, falling back to the command's, so rewording a
plugin's prompt in a `crushrc` doesn't move where the plugin's command finds
its files. A command from a `crush.json` runs without these two.

In `crush.json`, commands, prompts, and `env` values are used as written; they
aren't expanded when the file loads.

## The `crush` command

Inside a job, `crush` calls back into the Crush running it:

```text
Usage:
  crush prompt [TEXT...]
  crush notify [--info|--success|--warn|--error] [--] [TEXT...]
  crush widget NAME [TEXT...]
  crush widget NAME --clear
```

- `crush prompt` sends TEXT to the agent. From a widget's command, which may
  refresh every second, it's ignored and logged.
- `crush notify` shows TEXT in the status bar, styled by its level: `--info`
  (the default), `--success`, `--warn`, or `--error`. `--` ends the flags.
- `crush widget NAME` sets a declared widget's text in place of its frames;
  empty text hides it, and calls for a name no widget declares are ignored.
  `--clear` hands the widget back to its frames, and a widget command's next
  run replaces the text again.

TEXT is the arguments joined by spaces or, with none, all of stdin, so
`git diff | crush prompt` works. Trailing newlines are trimmed, and very long
input keeps its start and end. Empty prompts and notifications are ignored.

Calls are applied in order when the job ends, followed by the job's
`--prompt`. Calls made before a failure or a timeout still apply; calls from a
background command after the job ends are lost. Outside a job, in the `bash`
tool, hooks, and custom tools, and for any other arguments, `crush` runs the
real `crush` program.

## Validation

Entries are checked once every config file has merged. A broken one stops
Crush from loading with an error naming it:

- A name must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`.
- A widget's slot and alignment must be known, `every` needs a `command`, and
  durations must parse: `every` at least `1s`, a frame's `duration` at least
  `1ms`.
- A schedule needs exactly one of `every` and `cron`. `every` must be at least
  `1m`, and `cron` must parse and match within the next five years, so
  `0 0 30 2 *` fails.
- A palette command's parameter names must be lowercase shell identifiers
  (`^[a-z_][a-z0-9_]*$`), and every required one must be declared.
- No timeout may be negative.

In a `crushrc`, unknown flags and values that don't parse, like `--every 5`,
`--cron "0 25 * * *"`, or `--slot sidebar`, fail at the line that wrote them.

## Overrides and precedence

Entries merge across config files like tools: a later file changes only the
settings it names, so `schedule add standup --cron "30 8 * * mon-fri"` retimes
a plugin's job and `widget add heartbit --disabled true` turns a widget off.
An empty value clears one, which is how you switch a schedule between an
interval and a cron expression: `schedule add standup --every 2h --cron ""`.
Lists add up instead: frames, and `--required`.

Plugins load after your global config but before your project's. The global
config's tools, widgets, schedules, and palette commands are the exception:
they're applied after the plugins, so they win over them, and the project
config wins over both.

An entry with nothing to show or run, like a widget with no frames and no
command, or a schedule or palette command with no command and no prompt, only
carries settings for one declared elsewhere. When nothing declares it, say
after its plugin is removed, it's ignored with a warning.

## Compatibility

- A Crush from before these commands doesn't know them, so a plugin using them
  can stop it from starting. Begin the plugin with a line like
  `widget remove NAME 2>/dev/null || exit 0`: an older Crush skips the rest of
  the file, and a newer one has nothing to remove yet.
- In [client/server mode](/server/index), jobs run in the TUI but the config
  comes from the server, so both need a version with these commands.
