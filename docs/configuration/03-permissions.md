---
title: Allowing Tools
summary: Decide which tools run silently, which need approval, and which stay completely hidden.
description: Configure Crush permissions with allow, deny, safe, block, and unblock commands, understand read-only Bash safeguards, disable built-in and MCP tools, assess --yolo carefully, and let the small model approve safe requests in auto mode.
tags: Allowing Tools, permissions allow, permissions deny, permissions safe, --yolo, auto mode, --auto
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
`sudo`, and package managers. A dangerous command always asks in normal mode,
with a warning, and is refused outright in `yolo` mode. `permissions block`
adds commands to that list, and `permissions unblock` removes them, built-in
ones included.

Git reads config from the repository it runs in, and some settings can make
it run a program. A git command in such a repository asks in normal mode,
`git status` as much as `git commit`, and the prompt names the setting.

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
`--yolo` flag. Be very, very careful with this feature.

### Auto mode

Asking before every command is safe but slow, and `--yolo` skips the asking
altogether. Auto mode sits between the two. Before Crush shows a permission
prompt, it asks the small model whether the request is safe to run. When the
model approves, the request runs without a prompt. When the model rejects it
or cannot tell, you are asked as usual, and a rejection shows the model's
reason as the warning in the prompt.

<code-group>

```bash title="crushrc"
option default-mode auto
```

```json title="crush.json"
{
  "options": { "default_mode": "auto" }
}
```

</code-group>

Auto mode reviews every kind of permission request: shell commands, edits and
writes outside the project, fetches, and MCP tools. It never reviews a
request Crush already flags as dangerous, such as a command on the block list
or a repository whose git config could run a program. Those always prompt.
So does a request too large to show the model in full.
The same goes when the small model is missing, fails, or takes longer than 15
seconds to answer, so a broken model costs you prompts, not safety.

While a request is being reviewed, the tool call says so. Every review is
also written to the log, so `crush logs` shows what the model decided.

Auto mode uses the small model you picked for titles and summaries, so pick
one you trust with the judgment. To use it for one session, pick **Auto**
from the mode menu (`alt+m`) or start Crush with `--auto`.

