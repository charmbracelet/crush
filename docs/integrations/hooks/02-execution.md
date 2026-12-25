---
title: Execution model
summary: Run lifecycle hooks through Crush's embedded POSIX shell on macOS, Linux, and Windows.
description: Understand hook execution, shebang dispatch, PowerShell handling, environment markers, config paths, matchers, MCP names, event types, parallel aggregation, and timeouts.
tags: Execution model, Configuration, Events, Building Hooks
---

Hooks run through Crush's embedded POSIX shell (`mvdan.cc/sh`) — the same
interpreter the `bash` tool uses. Inline commands and shebang-less scripts
execute in-process; scripts with a `#!` shebang dispatch to the named
interpreter via `os/exec`. This contract is identical on macOS, Linux, and
Windows.

What this means in practice:

- **Windows without Unix tooling**: inline shell (`echo`, pipelines, `jq`,
  `grep`), shebang-less `.sh` scripts, inline PowerShell
  (`powershell -Command …`), and `.exe` invocations all work out of the box
  with no WSL, Git Bash, Cygwin, or MSYS required.
- **PowerShell scripts** (`.ps1`) are not auto-dispatched by extension.
  Invoke them explicitly: `powershell -File ./audit.ps1` (or
  `pwsh -File ./audit.ps1`).
- **Shebang'd scripts** require the named interpreter on `PATH`. Git for
  Windows ships `bash.exe`, which makes `#!/bin/bash` and
  `#!/usr/bin/env bash` scripts work on Windows the same way they do on
  Unix. CRLF line endings in the shebang line are tolerated.
- **Permissive shebang fallback**: if the absolute path in a shebang
  doesn't exist (e.g. `#!/bin/bash` on Windows), Crush falls back to a
  `PATH` lookup of the base name (`bash`) before giving up. A debug-level
  log records the fallback. If the interpreter isn't on `PATH` either, the
  hook fails cleanly as a non-blocking warning and the agent proceeds as
  "no opinion" (or, for a `PreToolUse` hook with `on_error` set to `deny`,
  the tool call is denied; see [Failure handling](#failure-handling)).
- **Environment**: every hook sees `CRUSH=1`, `AGENT=crush`, and
  `AI_AGENT=crush` on top of the `CRUSH_*` hook-specific variables. These
  three markers are guaranteed and match what the `bash` tool sets, so
  scripts that detect "am I being run by an AI agent?" behave the same in
  both contexts.
- **Timeout behavior**: when a hook exceeds its timeout, Crush cancels the
  context and waits a short grace period (~1s) for the interpreter to
  yield. If the hook still hasn't returned, Crush abandons it, logs a
  warning, and treats the result as "no opinion" so the agent can proceed
  (unless the hook sets `on_error` to `deny`; see
  [Failure handling](#failure-handling)).
  Long-running work should honor context cancellation or run in a
  subprocess via a shebang.

## Configuration

Hooks can be added to your `crushrc` (or `.crushrc`) at both the global and
project level, with project level hooks taking precedence. Each hook is one
`hook add` line:

<code-group>

```bash title="crushrc"
# name: friendly name shown in the TUI; matcher: regex tested against the
# tool name; timeout: seconds, default 30; on-error: allow (default) or
# deny, see "Failure handling".
hook add PreToolUse \
  --name "no-rm-rf" \
  --matcher '^bash$' \
  --command "./hooks/my-hot-hook.sh" \
  --timeout 10 \
  --on-error deny
hook add TurnEnd \
  --name "ding" \
  --command 'afplay /System/Library/Sounds/Glass.aiff'
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "name": "no-rm-rf",
        "matcher": "^bash$",
        "command": "./hooks/my-hot-hook.sh",
        "timeout": 10,
        "on_error": "deny"
      }
    ],
    "TurnEnd": [
      {
        "name": "ding",
        "command": "afplay /System/Library/Sounds/Glass.aiff"
      }
    ]
  }
}
```

</code-group>

<callout type="warn">
The `command` is resolved relative to your **current working directory** —
not relative to the config file. Relative paths like `./hooks/whatever.sh`
work fine in project-level `.crushrc` because the project root is also
your working directory. For **global** config (`~/.config/crush/`),
however, you must use either an absolute path or an inline command:

<code-group>

```bash title="crushrc"
# Global ~/.config/crush/crushrc with absolute path
hook add PreToolUse \
  --command "/home/you/.config/crush/hooks/no-haskell.sh"

# Or use an inline command:
# hook add PreToolUse \
#   --command "echo '{\"decision\":\"allow\"}'"
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      { "command": "/home/you/.config/crush/hooks/no-haskell.sh" }
    ]
  }
}
```

</code-group>
</callout>

Remember, hooks will run in parallel but resolve in config order. Last hook
wins when rewriting input, but first deny wins when blocking.

## Events

Crush supports 15 hook events. Event names are case-insensitive and accept
snake_case (`PreToolUse`, `pre_tool_use`, `PRETOOLUSE` all work). An unknown
event name is a config error.

| Event                | Fires When                                     | Control                                  | Matcher   | Claude Code              |
| -------------------- | ---------------------------------------------- | ---------------------------------------- | --------- | ------------------------ |
| `PreToolUse`         | Before a tool runs                             | allow/deny, halt, rewrite input, context | tool name | same                     |
| `PostToolUse`        | After a tool succeeds                          | halt, replace output, context, feedback  | tool name | same                     |
| `PostToolUseFailure` | After a tool fails                             | halt, context                            | tool name | same                     |
| `PermissionRequest`  | Permission prompt shown                        | observe                                  | tool name | same (observe only here) |
| `PermissionResult`   | Prompt granted, denied, or cancelled           | observe                                  | tool name | none                     |
| `PrePermission`      | About to show a permission prompt              | allow/deny, halt                         | tool name | none                     |
| `PermissionDenied`   | A permission request was denied                | observe                                  | tool name | none                     |
| `SessionStart`       | Session created, or resumed with `--continue`  | observe                                  | —         | same                     |
| `SessionEnd`         | App exits (2s budget)                          | observe                                  | —         | same                     |
| `TurnStart`          | Agent begins processing a prompt               | observe                                  | —         | `UserPromptSubmit`       |
| `TurnEnd`            | Agent finishes a turn                          | observe                                  | —         | `Stop`                   |
| `StopFailure`        | Turn ends with a provider error                | observe                                  | —         | same                     |
| `Interrupt`          | User cancels a turn (ctrl-c, escape)           | observe                                  | —         | none                     |
| `PreCompact`         | Before context compaction (auto or `/compact`) | block                                    | —         | same                     |
| `PostCompact`        | After context compaction                       | observe                                  | —         | same                     |

**Matcher** is a regex tested against the tool name (e.g. `^bash$`,
`^(edit|write)$`, `^mcp_`). Omit it to match every tool. It is only accepted on
the events that carry a tool name; configuring one elsewhere is a config error.

**MCP tool names.** MCP tools are named `mcp__<server>__<tool>`. Characters
outside `[a-zA-Z0-9_-]` become `_`, and a name that had to be cleaned or
shortened to 64 characters ends in `__` and a short hash (`docker.io`'s `list`
becomes something like `mcp__docker_io__list__1a2b3c`). Earlier releases used
`mcp_<server>_<tool>`. Matchers written against that old spelling keep matching
tools whose names didn't need cleaning. `tool_name` and `CRUSH_TOOL_NAME` carry
only the new name.

**Scope**: tool events fire for every agent, subagents (the task tool,
`agentic_fetch`, and friends) included, so a guard hook cannot be sidestepped
by delegating the call. Turn events only fire for the **top-level agent**, so
a notification hook on `TurnEnd` speaks once per prompt rather than once per
delegated turn.

**Lua plugins** get a tool call before `PreToolUse` hooks do, so your hooks see the
input as [plugins](/plugins/lua) left it and have the last word on it. If a plugin
that replaces a tool runs the original with other input, that is one more call for
your hooks.

**Permission events** fire only when a prompt is actually shown. Calls that a
`PreToolUse` hook allowed, that are on the allow-list, or that run in YOLO
mode never prompt and so fire neither. `PermissionResult` always follows its
`PermissionRequest`, even when the turn is cancelled while the prompt is open;
its `decision` field says which way it went.

**`PrePermission` decides instead of you.** It fires at the moment a prompt
would appear, after the allow-list, `PreToolUse` approvals, and any permission
already granted for the session have been used, so it never runs twice for the
same call. Returning `decision: "allow"` grants the call and shows no prompt;
`decision: "block"` denies it and hands the `reason` to the model as the tool's
error, so it stops retrying the call in a new shape. Silence falls through to
the prompt. Several hooks may be configured and the first one with a decision
wins. This is the same seam the built-in `auto` permission mode uses, so a hook
here overrides the classifier rather than replacing it: it runs after the
classifier has had its say.

**`PermissionDenied` reports a refusal.** It fires after a request was denied,
by you or by policy, and cannot change the outcome. Use it to notify, log, or
count. It is fire-and-forget: a denial never waits for the hook.

**SessionEnd** fires once, for the session you were last working in, after the
running turn has been cancelled (so you will see `Interrupt` first). It has a
two second budget shared by every `SessionEnd` hook, so keep it to enqueueing
or notifying; do the heavy work elsewhere.

### What each control field does

- **`decision: "allow"`** — pre-approves the tool call, skips the permission
  prompt. `"deny"` blocks it; the model sees the error and may retry.
- **`halt: true`** — ends the entire turn. For `PreCompact`, blocks compaction
  instead.
- **`updated_input`** — for `PreToolUse`: shallow-merge patch against tool
  input.
- **`updated_output`** — for `PostToolUse`: replaces what the model sees as the
  tool's output.
- **`context`** — string or array appended to what the model sees. Works on
  the tool events.
- **`reason`** with `decision: "deny"` on `PostToolUse` — the tool already
  ran, so instead of blocking anything the reason is handed to the model as
  feedback ("run the tests first"). This is Claude Code's `decision: "block"`
  and it works the same way here.

Events marked "observe" ignore all control fields. They exist for logging,
monitoring, and external integrations (e.g. herdr, dashboards). To auto-approve
tools, use `PreToolUse` with `decision: "allow"` rather than
`PermissionRequest`.

Blocking compaction (`PreCompact`) leaves the conversation as it was. When the
compaction was automatic, the turn ends there, since the next step would only
hit the context limit again; send another message to carry on. A blocked
`/compact` reports the hook's reason.

### Configuration

Hooks are keyed by event name. Only `command` is required:

```jsonc
{
  "hooks": {
    "PreToolUse": [{ "matcher": "^bash$", "command": "./hooks/check.sh" }],
    "PostToolUse": [{ "matcher": "^bash$", "command": "./hooks/redact.sh" }],
    "TurnEnd": [{ "command": "./hooks/notify-idle.sh" }],
    "PreCompact": [{ "command": "./hooks/maybe-skip-compact.sh" }],
  },
}
```

## Building Hooks

When a hook fires, Crush:

1. Filters hooks whose `matcher` regex matches the tool name (no matcher = match
   all).
2. Deduplicates by `command` (identical commands run once).
3. Runs all matching hooks **in parallel** through Crush's embedded POSIX
   shell (see [Execution model](/integrations/hooks/execution)).
4. Waits for all to finish (or time out), then aggregates results **in config
   order**: deny wins over allow, allow wins over none; `updated_input` patches
   shallow-merge in order.
5. Applies the result **before** permission checks. If the aggregated decision
   is `deny`, the tool call is blocked and you never see a permission prompt
   for it. If it's `allow`, Crush treats that as affirmative pre-approval and
   also skips the prompt. Silence (no decision) falls through to the normal
   permission flow.

Note that you can omit `matcher` and match in your shell script instead,
however you'll incur some additional overhead as Crush will still parse and
run each hook.

### Multiple Hooks

Hooks run in parallel, but their results compose in config order. Whichever hook
finishes first doesn't get to "win" by virtue of timing; composition is
deterministic based on the order hooks appear in `crushrc`.

When multiple hooks match the same tool call:

- If **any** hook denies, the tool call is blocked. `reason` values are
  concatenated in config order (newline-separated).
- If **any** hook halts, the turn ends after the tool call is blocked.
- If no hook denies or halts but at least one allows, the tool call proceeds
  **and the permission prompt is skipped**.
- `context` values are concatenated in config order. Strings and arrays compose
  uniformly — each string becomes one entry, and array entries are flattened in.
- `updated_input` patches shallow-merge in config order against the original
  tool input. Later hooks override earlier ones on colliding keys. If denied or
  halted, `updated_input` patches are ignored.

### Timeouts

If a hook exceeds its timeout, Crush cancels its context and treats the
result as a non-blocking error so the tool call proceeds. The default
timeout is 30 seconds. Shebang-dispatched subprocesses are killed through
`exec.CommandContext`; in-process hooks get a short grace period to yield
and are then abandoned (the agent moves on regardless). Long-running work
should honor context cancellation or run out-of-process via a shebang.

### Failure handling

A hook fails when it times out, when its command is missing or cannot run, or
when it exits with a code other than 0, 2, and 49 without a JSON verdict on
stdout. By default a failure is a logged, non-blocking error and the tool call
proceeds, as in Claude Code.

A `PreToolUse` hook that is a security guard can opt in to failing closed with
`on_error`: `"deny"` (crushrc: `--on-error deny`) denies the tool call whenever
the hook fails, with a reason starting `hook failed:`. `"allow"` (or omitting
the field) keeps the default. `on_error` has no effect on other events.
