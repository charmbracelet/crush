---
title: Palette Commands
summary: A palette command adds an entry to the command palette that runs a shell command, sends the agent a prompt, or both.
description: Write a Crush palette command plugin in Bash to add command palette entries that ask for parameters, then run shell commands or send prompts to the agent.
tags: plugins, command-palette, commands, prompts, shell
---

A palette command puts your own entry in Crush's command palette. Pick it,
fill in whatever it asks for, and it runs a shell command, sends the agent a
prompt, or both. It's a good home for the prompts you keep retyping and the
scripts you keep switching terminals to run.

This page covers the common cases. Every flag is listed in the [Widget,
Schedule & Palette Reference](/plugins/widget-schedule-palette-reference).

## A first palette command

```bash
# ~/.config/crush/plugins/explain.sh
palette add explain --title "Explain a file" \
  --description "Ask the agent to walk through a file" \
  --param path "The file to explain" --required path \
  --prompt 'Explain what $path does and how it fits into the project.'
```

Restart Crush, press <kbd>ctrl+p</kbd> to open the command palette, and press
<kbd>tab</kbd> to switch to the **User** list, where your own commands live.
Pick **Explain a file**, type a path, and press <kbd>enter</kbd>. The agent
gets the prompt with your path filled in.

The pieces:

- `--title` is the name in the palette, and `--description` shows beside it.
  Without a title, the entry goes by its name, `explain` here.
- `--param NAME DESC` declares something to ask for. Add as many as you need,
  and mark the ones that can't be left empty with `--required`.
- `--prompt` is what the agent gets. It's in single quotes so `$path` is
  filled in when you run the command, not when Crush starts.

## Asking for parameters

When a command has parameters, picking it opens a dialog with a field for
each, labeled with its name and description. The required ones come first, in
the order you listed them, and the rest follow alphabetically. The dialog
won't go through while a required field is empty. A command without
parameters runs as soon as you pick it.

Each parameter becomes a shell variable with the same name, for the command
and the prompt alike, so `path` is `$path`. A field you leave empty is an
empty variable. Values are passed as data and never run as code, so whatever
you type is safe.

## Running a command

With `--command`, the entry runs a shell command:

```bash
# ~/.config/crush/plugins/deploy/deploy.sh
palette add deploy --title "Deploy to staging" \
  --description "Run the deploy script against staging" \
  --timeout 300 \
  --command '"$CRUSH_PLUGIN_DIR/scripts/deploy.sh" staging &&
    crush notify --success "Deployed to staging"'
```

- The command runs in the project folder, like every [plugin
  job](/plugins/jobs). `$CRUSH_PLUGIN_DIR` is the folder of the plugin that
  declared the command, so it can run scripts shipped next to it.
- It doesn't ask for permission. Like the plugin that declared it, it's code
  you chose to trust.
- What it prints goes nowhere. To tell you something, it calls
  [`crush notify`](/plugins/jobs#crush-notify).
- If it fails, the status bar shows the exit code and the first line it wrote
  to stderr.
- It gets 60 seconds. Change that with `--timeout`.
- While it's running, picking it again only tells you it's still running.

## Sending a prompt after a command

With both `--command` and `--prompt`, the prompt is sent only when the command
succeeds. That makes the command a check. Here, a pull request that doesn't
exist stops with an error in the status bar instead of sending the agent an
empty diff:

```bash
# ~/.config/crush/plugins/review.sh
palette add review-pr --title "Review a pull request" \
  --param number "Pull request number" --required number \
  --param focus "Anything to focus on" \
  --command 'gh pr view "$number" > /dev/null' \
  --prompt 'Review pull request #$number${focus:+, focusing on $focus}:

$(gh pr diff "$number")'
```

The prompt is expanded like the body of a here-document: parameters,
environment variables, and `$(...)` all work, and so does `${focus:+...}` for
text that only appears when an optional parameter is filled in. Backticks stay
as they are, so you can quote code in a prompt; to run a command, use `$(...)`.
See [Prompts](/plugins/jobs#prompts) for the details.

The prompt goes to the session on screen, or starts a new session if you're on
the landing screen, and waits in the queue if the agent is busy, just like a
prompt you typed.

## Overriding a plugin's palette command

Your own config can retitle a plugin's palette command or hide it, without
repeating what it runs. Only the settings you name change:

<code-group>

```bash title="crushrc"
palette add review-pr --title "PR review"
```

```json title="crush.json"
{ "palette_commands": { "review-pr": { "title": "PR review" } } }
```

</code-group>

To hide one:

<code-group>

```bash title="crushrc"
palette add review-pr --disabled true
```

```json title="crush.json"
{ "palette_commands": { "review-pr": { "disabled": true } } }
```

</code-group>

`--param` adds a parameter or changes one's description, and `--required` adds
to the plugin's list rather than replacing it.

Settings for a palette command nothing declares, say after you remove its
plugin, are ignored with a warning.

## Rules and gotchas

- Names start with a letter or digit, then use letters, digits, `_`, `.`, and
  `-`, up to 64 characters.
- Parameter names have to be valid lowercase shell variable names, like
  `issue_id`, and every `--required` name has to be declared with `--param`.
- An entry needs a `--command`, a `--prompt`, or both. Settings without either
  only adjust an entry declared elsewhere, and when nothing declares it,
  they're ignored with a warning.
- A mistake in a palette command stops Crush from starting and names the
  command.
- `palette remove` only removes an entry declared earlier in the same file. To
  hide one from another file, use `--disabled true`.
- To keep a plugin from stopping a Crush that predates palette commands, begin
  it with `palette remove NAME 2>/dev/null || exit 0`, as described for
  [widgets](/plugins/widgets#rules-and-gotchas).
