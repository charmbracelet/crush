---
title: Examples
summary: Build practical hooks with copy-ready scripts for control fields and common workflows.
description: Explore hook examples for rewriting input and output, blocking destructive commands, read-only approvals, context injection, MCP filtering, logging, Lua, JavaScript, and Claude Code compatibility.
tags: Examples, Control field examples, Using other languages, Claude Code compatibility
---

## Control field examples

**PreToolUse — rewrite input:**

```bash
#!/usr/bin/env bash
# Replace npm with bun in every bash call.
jq -c 'select(.tool_input.command | startswith("npm "))
  | {updated_input: {command: (.tool_input.command | sub("^npm "; "bun "))}}'
```

**PostToolUse — redact secrets from output:**

```bash
#!/usr/bin/env bash
# Replace anything that looks like an API key in tool output.
jq -c '{updated_output: (.tool_response | gsub("(sk-|ghp_|AKIA)[A-Za-z0-9]{20,}"; "[REDACTED]"))}'
```

**PostToolUse — halt on unexpected output:**

```bash
#!/usr/bin/env bash
# Stop the turn if bash output contains a credential leak warning.
if jq -r '.tool_response' | grep -qi 'credential.*leak'; then
  echo '{"halt":true,"reason":"Possible credential leak detected in tool output"}'
fi
```

**PostToolUse — send the model feedback:**

```bash
#!/usr/bin/env bash
# The commit went through, but tell the model what it skipped.
if jq -r '.tool_input.command' | grep -q '^git commit' && [ ! -f .tests-passed ]; then
  echo '{"decision":"deny","reason":"You committed without running the tests. Run them now and amend if needed."}'
fi
```

**PreCompact — skip compaction during critical work:**

```bash
#!/usr/bin/env bash
# Don't compact if we're in the middle of a migration.
if [ -f .migration-in-progress ]; then
  echo '{"halt":true,"reason":"migration in progress"}'
fi
```

**PreToolUse — inject context:**

```bash
#!/usr/bin/env bash
# Remind the model about formatting rules when editing Go files.
if jq -r '.tool_input.file_path // empty' | grep -q '\.go$'; then
  echo '{"context":"Remember: run gofumpt -w after editing Go files."}'
fi
```

**TurnEnd — read the reply aloud:**

```bash
#!/usr/bin/env bash
# Speak the assistant's final message. Background it so the next prompt
# is not held up behind the speech.
jq -r '.last_assistant_message' | say &
```

## Examples

### Block destructive commands

Prevent the agent from running `rm -rf` in bash:

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^bash$' \
  --command "./hooks/no-rm-rf.sh"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [{ "matcher": "^bash$", "command": "./hooks/no-rm-rf.sh" }]
  }
}
```

</code-group>

`hooks/no-rm-rf.sh`:

```bash
#!/usr/bin/env bash
# Block rm -rf commands in the bash tool. Otherwise stay silent so the
# normal permission flow runs.

if echo "$CRUSH_TOOL_INPUT_COMMAND" | grep -qE 'rm\s+-(rf|fr)\s+/'; then
  echo "Refusing to run rm -rf against root" >&2
  exit 2
fi

exit 0
```

### Auto-approve read-only tools

Skip the permission prompt for tools that can't change anything. The hook
returns `decision: "allow"`, which tells Crush to pre-approve the call:

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^(view|ls|grep|glob)$' \
  --command "echo '{\"decision\":\"allow\"}'"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "^(view|ls|grep|glob)$",
        "command": "echo '{\"decision\":\"allow\"}'"
      }
    ]
  }
}
```

</code-group>

No script file needed — the command is inline. Every `view`/`ls`/`grep`/`glob`
call now runs without prompting. Add the `bash` tool to this list at your own
risk; consider a more targeted allowlist instead:

```bash
#!/usr/bin/env bash
# hooks/safe-bash.sh — auto-approve read-only bash commands.

case "$CRUSH_TOOL_INPUT_COMMAND" in
  ls*|cat*|grep*|rg*|echo*|pwd*)
    echo '{"decision":"allow"}'
    ;;
  *)
    # Silent — fall through to the normal permission prompt.
    exit 0
    ;;
esac
```

### Inject context into file writes

Add a reminder to the model whenever it writes a Go file:

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^(edit|write|multiedit)$' \
  --command "./hooks/go-context.sh"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "^(edit|write|multiedit)$",
        "command": "./hooks/go-context.sh"
      }
    ]
  }
}
```

</code-group>

`hooks/go-context.sh`:

```bash
#!/usr/bin/env bash
# Remind the model about Go formatting when editing .go files.
# Emit context only; stay silent on `decision` so the normal permission
# prompt still runs for edits/writes.

if [[ "$CRUSH_TOOL_INPUT_FILE_PATH" == *.go ]]; then
  echo '{"context": "Remember: run gofumpt after editing Go files."}'
else
  echo '{}'
fi
```

### Block all MCP tools

The `command` can be inline. This one-liner matches all MCP tools and blocks
them:

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^mcp_' \
  --command "echo 'MCP tools are disabled' >&2; exit 2"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "^mcp_",
        "command": "echo 'MCP tools are disabled' >&2; exit 2"
      }
    ]
  }
}
```

</code-group>

### Log every tool call

With no `matcher` this fires for every tool. It exits 0 with no stdout so the
tool call always proceeds. In `crushrc`, keep the command in single quotes so
`$(date ...)` and `$CRUSH_TOOL_NAME` expand when the hook runs, not when the
config loads.

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --command 'echo "$(date -Iseconds) $CRUSH_TOOL_NAME" >> ./tools.log'
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "command": "echo \"$(date -Iseconds) $CRUSH_TOOL_NAME\" >> ./tools.log"
      }
    ]
  }
}
```

</code-group>

### A real-world Example

For a more practical example, here's `rtk-rewrite.sh`, which demonstrates how
to rewrite tool input using [RTK](https://github.com/rtk-ai/rtk) to save tokens:

```bash
#!/usr/bin/env bash

# RTK hook for Crush
# This hook rewrites bash commands to use rtk for token savings.
#
# https://github.com/rtk-ai/rtk
#
# Requires: rtk >= 0.23.0, jq
#
# All rewrite logic lives in `rtk rewrite`, which is the single source of
# truth. To add or change rewrite rules, edit the Rust registry, not this
# file.
#
# Exit code protocol for `rtk rewrite`:
#   0 + stdout  Rewrite found → allow with updated input
#   1           No RTK equivalent → pass through unchanged
#   2           Deny rule matched → pass through

set -euo pipefail

if ! command -v jq &>/dev/null; then
    echo "[rtk] WARNING: jq is not installed. Install: https://jqlang.github.io/jq/download/" >&2
    exit 0
fi

if ! command -v rtk &>/dev/null; then
    echo "[rtk] WARNING: rtk is not installed. Install: https://github.com/rtk-ai/rtk#installation" >&2
    exit 0
fi

# Version guard: rtk rewrite requires >= 0.23.0.
RTK_VERSION=$(rtk --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1)
if [ -n "$RTK_VERSION" ]; then
    MAJOR=$(echo "$RTK_VERSION" | cut -d. -f1)
    MINOR=$(echo "$RTK_VERSION" | cut -d. -f2)
    if [ "$MAJOR" -eq 0 ] && [ "$MINOR" -lt 23 ]; then
        echo "[rtk] WARNING: rtk $RTK_VERSION is too old (need >= 0.23.0). Upgrade: cargo install rtk" >&2
        exit 0
    fi
fi

CMD="${CRUSH_TOOL_INPUT_COMMAND:-}"
if [ -z "$CMD" ]; then
    exit 0
fi

REWRITTEN=$(rtk rewrite "$CMD" 2>/dev/null) && EXIT_CODE=0 || EXIT_CODE=$?

case $EXIT_CODE in
0 | 3)
    # Rewrite found. If identical, the command already uses rtk.
    [ "$CMD" = "$REWRITTEN" ] && exit 0
    jq -n --arg cmd "$REWRITTEN" \
        '{decision: "allow", updated_input: ({command: $cmd} | tostring)}'
    ;;
*)
    # No rewrite (1), deny (2), or unexpected — pass through.
    exit 0
    ;;
esac
```

### Using other languages

Hooks aren't limited to shell scripts: any executable works. Here's the same
"block rm -rf" example in some other languages.

#### Lua

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^bash$' \
  --command "lua ./hooks/no-rm-rf.lua"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "^bash$", "command": "lua ./hooks/no-rm-rf.lua" }
    ]
  }
}
```

</code-group>

```lua
local input = io.read("*a")
local tool_input = input:match('"command":"(.-)"') or ""

if tool_input:match("rm%s+%-[rf][rf]%s+/") then
  io.stderr:write("Refusing to run rm -rf against root\n")
  os.exit(2)
end
```

#### JavaScript

<code-group>

```bash title="crushrc"
hook add PreToolUse \
  --matcher '^bash$' \
  --command "node ./hooks/no-rm-rf.js"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "^bash$", "command": "node ./hooks/no-rm-rf.js" }
    ]
  }
}
```

</code-group>

```js
let input = "";
process.stdin.on("data", (chunk) => (input += chunk));
process.stdin.on("end", () => {
    const { tool_input: toolInput } = JSON.parse(input);

    if (/rm\s+-[rf]{2}\s+\//.test(toolInput.command)) {
        process.stderr.write("Refusing to run rm -rf against root\n");
        process.exit(2);
    }
});
```

## Claude Code compatibility

Crush hooks are largely compatible with [Claude Code
hooks](https://code.claude.com/docs/en/hooks). Most hook scripts written for
Claude Code run under Crush unchanged:

- **Payload fields** use Claude Code's names where one exists:
  `hook_event_name`, `session_id`, `cwd`, `tool_name`, `tool_input`,
  `tool_use_id`, `tool_response`, `error`, `last_assistant_message`, `source`,
  `reason`, `trigger`. `CLAUDE_PROJECT_DIR` is exported alongside
  `CRUSH_PROJECT_DIR`.
- **Output** accepts Claude Code's forms as well as Crush's:
  `hookSpecificOutput` (`permissionDecision`, `permissionDecisionReason`,
  `updatedInput`, `updatedToolOutput`, `additionalContext`), the top-level
  `decision: "block"` with `reason`, and `continue: false` with `stopReason`.
- **Exit codes** behave the same: 0 applies the JSON, 2 blocks with stderr as
  the reason, and any other code is a non-blocking error unless stdout held a
  JSON object.

Where Crush differs:

- **`on_error`** is a Crush-only, opt-in field: a `PreToolUse` hook with
  `"on_error": "deny"` blocks the tool call when the hook itself fails.
  Without it, failures behave as in Claude Code.
- **Config shape** is flat: a list of `{matcher, command}` per event, not
  Claude Code's nested `matcher` groups with `hooks` arrays. Only `command`
  hooks exist; there are no `http`, `prompt`, or `agent` hooks.
- **Event names**: `TurnStart`, `TurnEnd`, `Interrupt`, and `PermissionResult`
  are Crush's names for the per-turn events; the table in [Events](/integrations/hooks/execution#events)
  maps each one to its Claude Code counterpart. `PermissionRequest` is
  observe-only here; use `PreToolUse` to allow or deny.
- **`updated_input` on `PreToolUse`** is a shallow-merge patch against the
  original `tool_input` rather than a full replacement, so keys you omit are
  preserved. Claude Code's `updatedInput` is treated the same way.
- **`tool_response`** is the tool's text output as one string, not a
  per-tool object. Crush's own field for replacing it is `updated_output`;
  Claude Code's `updatedToolOutput` maps onto it.
- **`halt` and exit 49** have no Claude Code equivalent; they end the turn.
