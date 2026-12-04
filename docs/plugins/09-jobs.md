---
title: Plugin Jobs
summary: Widget commands, schedules, and palette commands run as jobs in your project, and a job can call back into Crush to send prompts, show notifications, and update widgets.
description: Learn how Crush runs plugin jobs for widgets, schedules, and palette commands, which environment they get, how their prompts expand, and how the crush command calls back into Crush.
tags: plugins, jobs, shell, prompts, environment-variables
---

[Widgets](/plugins/widgets), [schedules](/plugins/schedules), and [palette
commands](/plugins/palette-commands) all run plugin code while Crush is open:
a widget's command on its interval, a schedule when it's due, a palette
command when you pick it. Each run is a _job_, and every job works the same
way.

## How a job runs

- It runs in your project folder, inside the TUI, with Crush's embedded shell,
  the same one the `bash` tool and hooks use. A job behaves the same on every
  platform, Windows included, and core utilities like `date` follow
  [`option coreutils`](/configuration/options#option-coreutils).
- It's trusted code, like a hook. It never asks for permission, and the agent
  doesn't see it run.
- Its stdin is empty.
- A widget's command gets 10 seconds, and a schedule or palette command gets a
  minute. `--timeout` changes that, in seconds. A job that runs out of time is
  stopped.
- A widget's command output becomes the widget's text. Schedules and palette
  commands throw their output away; to tell you something, they use
  [`crush notify`](#crush-notify).
- When a schedule or palette command fails or times out, the status bar shows
  an error like `Schedule standup: exited with code 1: no upstream branch`,
  with the first line the command wrote to stderr. A failing widget command
  only logs a warning (see [Logging](/advanced/logging)), since widgets refresh
  often.

## Environment

A job gets Crush's environment, the variables you pass with `--env KEY VALUE`,
and these:

| Variable             | Value                                                                   |
| -------------------- | ----------------------------------------------------------------------- |
| `CRUSH_TRIGGER`      | What started the job: `widget`, `schedule`, or `palette`                |
| `CRUSH_TRIGGER_NAME` | The name of that widget, schedule, or palette command                   |
| `CRUSH_SESSION_ID`   | The session on screen when the job started; empty on the landing screen |
| `CRUSH_PROJECT_DIR`  | The project directory                                                   |
| `CRUSH_VERSION`      | The running Crush version                                               |
| `CRUSH_PLUGIN_FILE`  | The script that declared the code being run (see below)                 |
| `CRUSH_PLUGIN_DIR`   | The directory of that script                                            |

`CRUSH=1`, `AGENT=crush`, and `AI_AGENT=crush` are set too, as in every shell
Crush starts.

`CRUSH_PLUGIN_FILE` and `CRUSH_PLUGIN_DIR` point at the file that declared the
code being run. The command sees the file that set `--command`, and a prompt's
`$(...)` sees the file that set `--prompt`, falling back to the command's
file. So a `crushrc` that rewords a plugin's prompt doesn't break the plugin's
command, which still finds the files shipped next to it. A command from a
`crush.json` runs without them, since that file isn't a script.

`CRUSH_PLUGIN_DIR` is how a plugin runs helper scripts it ships with. Keep
them in a subfolder, like `scripts/`, or give them another extension: every
`.sh` file in a plugins folder, and one folder down, runs as a plugin when
Crush starts.

## Prompts

Schedules and palette commands can send the agent a `--prompt`. Crush expands
it when the job runs, much like the body of an unquoted here-document:

- `$name` is a palette command's parameter, `$VAR` an environment variable,
  and `$(command)` the output of a command run in the project folder. Write
  `\$` for a literal dollar sign.
- Backticks stay literal, so a prompt like `` Review `main.go` `` reads as
  written. To run a command inside a prompt, use `$(...)`.
- With a `--command`, the prompt is only expanded and sent once the command
  succeeds. Variables the command sets don't carry over, since the two run in
  separate shells.
- A prompt that expands to nothing but whitespace isn't sent.

Because the expansion happens when the job runs, single-quote the prompt in a
`crushrc`. In double quotes, Bash expands `$(...)` once, when Crush starts,
and every run sends the same text. In `crush.json`, write the prompt as it is:
Crush doesn't expand it when it loads the file.

A prompt goes to the session on screen when the job finishes, or to a new
session if you're on the landing screen. If the agent is busy, it waits in the
queue like a prompt you typed, and it costs the same tokens.

## Calling back into Crush

Inside a job, the `crush` command talks to the Crush that started it:

```text
crush prompt [TEXT...]
crush notify [--info|--success|--warn|--error] [TEXT...]
crush widget NAME [TEXT...]
crush widget NAME --clear
```

Each one takes its text from its arguments or, with none, from stdin, so you
can pipe into it. Trailing newlines are trimmed.

### `crush prompt`

Sends text to the agent, the same way a `--prompt` does:

```bash
{ echo "Review this diff for mistakes:"; git diff; } | crush prompt
```

Unlike a `--prompt`, text piped into `crush prompt` arrives exactly as it was
written, so it's the easy way to send something full of dollar signs, like a
diff.

Only schedules and palette commands can send prompts. A widget's command can
refresh every second and would flood the agent, so `crush prompt` there is
ignored, and Crush logs that it was.

### `crush notify`

Shows a message in the status bar. `--info` is the default; `--success`,
`--warn`, and `--error` style the message to match. Put `--` before text that
starts with a dash.

```bash
crush notify --success "Deployed to staging"
```

### `crush widget`

Sets the text of a widget you declared, in place of its frames:

```bash
crush widget build "build: failing"
crush widget build --clear
```

`--clear` hands the widget back to its frames. A widget with a command of its
own shows the command's output again after its next run. Empty text hides the
widget, and calls for a name no widget declares are ignored.

### When calls take effect

Crush collects the calls while the job runs and applies them in order when it
ends, followed by the job's `--prompt`, if it has one. Calls made before a job
failed or timed out still apply. Empty prompts and notifications are ignored.

A command you start in the background with `&` and never `wait` for is on its
own: any call it makes after the job has ended is lost.

Everywhere else, in the `bash` tool, hooks, and custom tools, `crush` is the
real `crush` program. Inside a job it is too, for anything other than these
three verbs, like `crush run` or `crush --version`.

## Client/server mode

In [client/server mode](/server/index), jobs run in the TUI, but their config
comes from the server, so both need a Crush version that has widgets,
schedules, and palette commands.
