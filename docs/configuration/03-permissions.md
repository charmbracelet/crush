---
title: Allowing Tools
summary: Decide which tools run silently, which need approval, and which stay completely hidden.
description: Configure Crush permissions with allow, deny, safe, block, and unblock commands, understand read-only Bash safeguards, disable built-in and MCP tools, and assess --yolo carefully.
tags: Allowing Tools, permissions allow, permissions deny, permissions safe, permissions unblock, --yolo, crush run
---

By default, Crush will ask you for permission before running tool calls. If
you'd like, you can allow tools to be executed without prompting you for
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
`pwd`, `git status`, `git log`, …) without prompting. Crush parses the command
to decide, and anything it doesn't recognize as read-only falls back to the
normal permission prompt: a redirection, a variable assignment, a command
substitution, a pipeline, or an argument that mutates state (`git branch -D`,
`git remote set-url`).

This check is best effort. It's there to stop the agent from breaking something
by accident, not to contain malicious code. If you don't trust a repository, run
Crush in a container or VM.

### Disabling Built-In Tools

You can also deny tools, hiding then from the agent entirely:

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
both allowed and denied, deny wins.

To disable tools from MCP servers, see the [MCP config section](/integrations/mcps).

## Shell Commands

Three more subcommands act on the commands the `bash` tool runs rather than on
whole tools.

`permissions safe` adds command lines that run without a prompt. Each entry is
matched exactly: `"go build"` covers `go build` and nothing more, so
`go build -o /usr/local/bin/thing` still asks. Quote a command line that has
arguments so it stays one entry.

Crush also keeps a built-in list of dangerous commands, such as `curl`, `ssh`,
`sudo`, and package managers. In normal mode a dangerous command asks first,
with a warning, unless `bash` is an allowed tool or a hook allowed the call: then
it runs without asking. In `yolo` mode and in `crush run` it is refused, even if
`bash` is allowed or a hook allowed the call. `permissions block` adds commands
to the list, and `permissions unblock` removes them, built-in ones included.

The list is a guardrail against mistakes, not a sandbox: `echo ... | sh`, scripts,
and `find -exec` can still run a command that is on it.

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

Adding the same value twice has no effect.

### You only live once

You can also skip all permission prompts completely by running Crush with the
`--yolo` flag. Dangerous commands are refused instead of asked about. Sysadmin
mode, `-yy` or `--sysadmin`, runs those too. Be very, very careful with these
features.

### Non-interactive runs

Nobody can answer a prompt in `crush run`, so it runs tool calls without asking
and refuses dangerous commands, just like `--yolo`. If a script needs one:

- Take the command off the list with `permissions unblock curl`.
- Allow every command for that run with `crush run -yy`.

Some rules look at a command's arguments rather than its name, such as
`apt-get install`, `brew install`, and `go install`. `permissions unblock`
doesn't lift those, so they need `-yy`.

A refused command doesn't fail the run: the agent is told and carries on, and the
exit code stays the same. Crush prints a line on stderr for each refused command,
so a script can check for those. Stdout holds only the answer. A command whose
name is only known once the shell runs, such as `$CMD`, is stopped without that
line.

If a Crush server already has the project open, the project keeps its mode and
settings: `-yy` doesn't change the mode, and an edited config applies once the
server [reloads it](/server/operations#reloading-config).

