---
title: Permissions
summary: By default, Crush will ask you for permission before running tool calls.
description: Allow or deny tools in Crush, mark shell commands as safe or dangerous, choose a default mode, and review the permissions command reference.
tags: configuration, permissions, tools, security
---

## Allowing Tools

If you'd like, you can allow tools to be executed without prompting you for
permissions. Use this with care.

<code-group>

```bash title="crushrc"
permissions allow view ls grep edit mcp_context7_get-library-doc
```

```json title="crush.json"
{
  "permissions": {
    "allowed_tools": ["view", "ls", "grep", "edit", "mcp_context7_get-library-doc"]
  }
}
```

</code-group>

The `bash` tool additionally runs a small set of read-only commands (`ls`,
`pwd`, `git status`, `git log`, and similar) without prompting. Crush parses the
command to decide, so it applies only when the whole command is provably inert: a
redirection, a variable assignment, a command substitution, a pipeline, or an
argument that mutates state (`git branch -D`, `git remote set-url`) all fall
back to the normal permission prompt.

## Disabling Built-In Tools

You can also deny tools, hiding them from the agent entirely:

<code-group>

```bash title="crushrc"
permissions deny bash sourcegraph
```

```json title="crush.json"
{
  "options": { "disabled_tools": ["bash", "sourcegraph"] }
}
```

</code-group>

A denied tool isn't merely prompted for: the agent never sees it. If a tool is
both allowed and denied, deny wins. Note that in `crush.json` the list lives
under `options`, not `permissions`.

To disable tools from MCP servers, see the [MCP config](/integrations/mcps).

## Shell Commands

Three more subcommands act on the commands the `bash` tool runs rather than on
whole tools.

`permissions safe` adds command lines that run without a prompt. Each entry is
matched exactly: `"go build"` covers `go build` and nothing more, so
`go build -o /usr/local/bin/thing` still asks. Quote a command line that has
arguments so it stays one entry.

Crush also keeps a built-in list of dangerous commands, such as `curl`, `ssh`,
`sudo`, and package managers. A dangerous command always asks in normal mode,
with a warning, and is refused outright in `yolo` mode. `permissions block`
adds commands to that list, and `permissions unblock` removes them, built-in
ones included.

<code-group>

```bash title="crushrc"
permissions safe "go build" "cargo check"
permissions block kubectl terraform
permissions unblock curl
```

```json title="crush.json"
{
  "permissions": {
    "safe_commands": ["go build", "cargo check"],
    "blocked_commands": ["kubectl", "terraform"],
    "allowed_commands": ["curl"]
  }
}
```

</code-group>

## You only live once

You can also skip all permission prompts completely by running Crush with the
`--yolo` flag. Be very, very careful with this feature. The dangerous-command
block list inspects the top-level command text, so commands wrapped in `sh -c`
or `bash -c` can hide their inner command from it. It is a guardrail against
accidents, not a sandbox.

`-y` (`--yolo`) stops the prompts but still blocks dangerous commands. `-yy`
allows those too. To start in one of these modes every time, set
[`option default-mode`](/configuration/options#option-default-mode) to `yolo`
or `sysadmin`, and pass `--normal` on the launches where you want prompts back.

## Command Reference

`permissions` configures tool permissions. `allow` skips approval prompts;
`deny` hides tools from the agent entirely. `safe`, `block`, and `unblock`
tune how shell commands are treated.

```text
Usage:
  permissions [command]

Available Commands:
  allow     Allow tools without prompting
  deny      Hide tools from the agent
  safe      Run exact command lines without prompting
  block     Treat commands as dangerous
  unblock   Stop treating commands as dangerous
```

Adding the same value twice has no effect.

### `permissions allow`

Allow one or more tools to run without prompting.

```text
Usage:
  permissions allow <tool> [<tool> ...]
```

### `permissions deny`

Hide one or more tools from the agent so they cannot be called.

```text
Usage:
  permissions deny <tool> [<tool> ...]
```

<code-group>

```bash title="crushrc"
permissions allow view ls grep edit
permissions deny bash
```

```json title="crush.json"
{
  "permissions": { "allowed_tools": ["view", "ls", "grep", "edit"] },
  "options": { "disabled_tools": ["bash"] }
}
```

</code-group>

### `permissions safe`

Run one or more exact command lines without prompting. Extra flags or
arguments make the command ask again.

```text
Usage:
  permissions safe <command line> [<command line> ...]
```

### `permissions block`

Add one or more commands to the dangerous-command list.

```text
Usage:
  permissions block <command> [<command> ...]
```

### `permissions unblock`

Remove one or more commands from the dangerous-command list, including
built-in entries.

```text
Usage:
  permissions unblock <command> [<command> ...]
```
