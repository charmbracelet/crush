---
title: Schedules
summary: A schedule runs a command, sends the agent a prompt, or both, on an interval or a cron schedule while Crush is open.
description: Write a Crush schedule plugin in Bash to run commands and send prompts to the agent on an interval or a cron expression, with timeouts, notifications, and overrides.
tags: plugins, schedules, cron, automation, prompts
---

A schedule is a job Crush runs on its own while it's open. It can run a shell
command, send the agent a prompt, or both: fetch the latest changes every half
hour, ask for a summary of yesterday's commits every morning, or remind you to
stretch.

This page covers the common cases. Every flag is listed in the [Widget,
Schedule & Palette Reference](/plugins/widget-schedule-palette-reference).

<callout type="warn">
A scheduled prompt is a real agent turn, the same as one you type, and it
costs the same tokens. A prompt every few minutes adds up fast, so pick the
interval with care.
</callout>

## A first schedule

```bash
# ~/.config/crush/plugins/standup.sh
schedule add standup --cron "0 9 * * mon-fri" \
  --prompt 'Summarize what changed since yesterday:

$(git log --oneline --since=yesterday)'
```

At nine on weekdays, if Crush is open, the agent gets that prompt with
yesterday's commits filled in.

The prompt is in single quotes on purpose. Crush expands it when the job runs,
like the body of a here-document, so `$(git log …)` runs at nine rather than
when Crush starts. Backticks stay as they are, so you can quote code in a
prompt. [Prompts](/plugins/jobs#prompts) has the details.

## Every or cron

A schedule needs exactly one of these:

- `--every DURATION` runs it at a fixed interval, like `--every 30m` or
  `--every 2h`. The shortest is one minute.
- `--cron EXPR` runs it whenever a cron expression matches, in your local
  time.

A cron expression has five fields:

| Field        | Values                                          |
| ------------ | ----------------------------------------------- |
| minute       | `0`-`59`                                        |
| hour         | `0`-`23`                                        |
| day of month | `1`-`31`                                        |
| month        | `1`-`12` or `jan`-`dec`                         |
| day of week  | `0`-`7` or `sun`-`sat` (`0` and `7` are Sunday) |

Each field is `*` for every value, a number, or a range like `9-17`, and any
of those can take a step, like `*/15` or `9-17/2`. Separate several with
commas, like `0,30`. When both day fields are restricted, a day matches if
either one does, as in crontab. `@hourly`, `@daily` (or `@midnight`),
`@weekly`, `@monthly`, and `@yearly` (or `@annually`) stand in for the common
cases.

| Expression        | Runs                                  |
| ----------------- | ------------------------------------- |
| `*/15 * * * *`    | every 15 minutes                      |
| `0 9 * * mon-fri` | at 9:00 on weekdays                   |
| `30 17 * * fri`   | at 17:30 on Fridays                   |
| `0 */2 * * *`     | every two hours, on the hour          |
| `0 0 1 * *`       | at midnight on the first of the month |
| `@daily`          | at midnight                           |

## When it runs

- Schedules only run while Crush is open, on the landing screen or in a chat.
  Runs missed while it was closed aren't made up later.
- The first run comes after the first interval, or the next time the cron
  expression matches. Nothing runs the moment Crush starts.
- If a run is still going when the next one is due, the next one is skipped.
- If your computer sleeps through a run, the job runs once within about a
  minute of waking up. Runs it missed while asleep aren't repeated.
- A run gets 60 seconds. Change that with `--timeout`.
- When a run fails or times out, the status bar says so and names the
  schedule.

## Commands, prompts, or both

A command on its own is for chores that don't need the agent:

```bash
# ~/.config/crush/plugins/fetch.sh
schedule add fetch --every 30m --command 'git fetch --quiet'
```

With both, the prompt is only sent when the command succeeds, so the command
can make sure the prompt is worth sending. Here a failed fetch, say while
you're offline, shows up in the status bar instead of asking the agent about
stale commits:

```bash
# ~/.config/crush/plugins/standup.sh
schedule add standup --cron "0 9 * * mon-fri" \
  --command 'git fetch --quiet' \
  --prompt 'Summarize the commits on origin/main since yesterday:

$(git log --oneline --since=yesterday origin/main)'
```

The command runs in the project folder, like every [plugin
job](/plugins/jobs). It can also call back into Crush itself, to show a
notification or to decide on its own whether the agent should hear about
something:

```bash
# ~/.config/crush/plugins/habits.sh
schedule add stretch --every 1h --command 'crush notify "Time to stretch"'

schedule add todos --cron "0 16 * * fri" --command '
  if git grep -q "TODO(me)"; then
    crush prompt "Find my TODO(me) comments and suggest which to tackle first."
  fi'
```

A failing command is reported, so when "nothing to do" is the usual answer,
let the command decide with `crush prompt`, as `todos` does, rather than
failing on purpose to hold a `--prompt` back.

## Where prompts go

A scheduled prompt goes to the session on screen, or starts a new session if
you're on the landing screen. If the agent is busy, it waits in the queue like
a prompt you typed. A prompt that expands to nothing isn't sent at all.

## Overriding a plugin's schedule

You can retime or switch off a plugin's schedule from your own config without
repeating what it runs. Only the settings you name change:

<code-group>

```bash title="crushrc"
schedule add standup --cron "30 8 * * mon-fri"
```

```json title="crush.json"
{ "schedules": { "standup": { "cron": "30 8 * * mon-fri" } } }
```

</code-group>

A schedule can't have both an interval and a cron expression, so to switch
from one to the other, set the one you don't want to an empty string:

<code-group>

```bash title="crushrc"
schedule add standup --every 2h --cron ""
```

```json title="crush.json"
{ "schedules": { "standup": { "every": "2h", "cron": "" } } }
```

</code-group>

To switch one off:

<code-group>

```bash title="crushrc"
schedule add standup --disabled true
```

```json title="crush.json"
{ "schedules": { "standup": { "disabled": true } } }
```

</code-group>

Settings for a schedule nothing declares, say after you remove its plugin, are
ignored with a warning.

## Rules and gotchas

- Schedule names start with a letter or digit, then use letters, digits, `_`,
  `.`, and `-`, up to 64 characters.
- A schedule needs a `--command`, a `--prompt`, or both. Settings without
  either only adjust a schedule declared elsewhere, and when nothing declares
  it, they're ignored with a warning.
- A cron expression that never matches, like `0 0 30 2 *` (February 30th),
  stops Crush from starting, as does any other mistake in a schedule.
- Schedules belong to the TUI. `crush run` and the other commands don't run
  them.
- `schedule remove` only removes a schedule declared earlier in the same file.
  To turn off one from another file, use `--disabled true`.
- To keep a plugin from stopping a Crush that predates schedules, begin it with
  `schedule remove NAME 2>/dev/null || exit 0`, as described for
  [widgets](/plugins/widgets#rules-and-gotchas).
