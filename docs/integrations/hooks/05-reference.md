---
title: Reference
summary: Look up every hook configuration, payload, envelope, aggregation, and exit-code detail.
description: Reference Crush hook common and event-specific stdin fields, updated input and output, context, reasons, config and result aggregation, environment variables, and codes 0, 2, and 49.
tags: Reference, Hook config, Stdin payload, Output envelope, Aggregation
---

Both the stdin payload and the output envelope have **common fields** that apply
to every event and **per-event fields** that only some events recognize. When an
event doesn't understand a field, it's ignored.

### Hook config

Each entry under a `hooks.<EventName>` array:

```jsonc
{
  // string. Optional. Friendly display name shown in the TUI. Falls back to
  // command when omitted.
  "name": "no-rm-rf",

  // string. Optional. Regex tested against the tool name. Omit to match all.
  "matcher": "^bash$",

  // string. Required. Shell command to run.
  "command": "./hooks/my-hook.sh",

  // number. Optional. Seconds before the hook is killed. Defaults to 30.
  "timeout": 10,

  // string. Optional. "allow" (default) or "deny". With "deny", a failing
  // PreToolUse hook (timeout, command that cannot run, or a non-blocking
  // exit code without a JSON verdict) denies the tool call. Ignored on
  // other events.
  "on_error": "deny",
}
```

### Stdin payload (common)

Present in every hook event:

```jsonc
{
  // string. Hook event name.
  "event": "PreToolUse",

  // string. The same name again, under the field Claude Code uses.
  "hook_event_name": "PreToolUse",

  // string. Current session ID.
  "session_id": "313909e",

  // string. Working directory when invoked.
  "cwd": "/home/user/project",
}
```

### Stdin payload — tool events

`PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `PermissionRequest`, and
`PermissionResult` extend the common payload with the tool call:

```jsonc
{
  // ...common fields...

  // string. The tool being called.
  "tool_name": "bash",

  // object. Raw JSON input the model sent to the tool. Shape is per-tool.
  // For the permission events this is the request the prompt showed.
  "tool_input": {
    "command": "npm test",
  },

  // string. The tool call ID.
  "tool_use_id": "call_01",
}
```

`PostToolUse` adds the tool's output, which is what `updated_output` replaces:

```jsonc
{
  // string. Always present, even when the tool printed nothing.
  "tool_response": "PASS\nok  \texample.com/testproject\t0.004s",
}
```

`PostToolUseFailure` adds the failure instead:

```jsonc
{
  // string. The tool's error text.
  "error": "exit status 1\nFAIL\t...",
}
```

Both post-tool events also include `tool_metadata` when the tool provides valid
JSON metadata. Its shape depends on the tool. Metadata is separate from
`tool_response` and is not changed by `updated_output`.

For `bash`, the metadata includes the command's completion state:

```jsonc
{
  "tool_metadata": {
    "completed": true,
    "exit_code": 0,
    "interrupted": false,
  },
}
```

`completed` is false and `exit_code` is absent while a command is still running
in the background. A completed command includes `exit_code`, including zero;
`interrupted` reports whether execution was interrupted. Commands explicitly
started in the background can finish before the tool returns, so `background`
alone does not establish completion. Older builds and other tools may omit
these fields.

`PostToolUse` means the tool returned a non-error response, not that a shell
command exited zero. Bash preserves nonzero command exits as text responses.
Hooks that only transform successful completed commands should check
`completed == true`, `exit_code == 0`, and `interrupted == false`, and leave
output unchanged when the metadata is absent.

`PermissionResult` adds how the prompt was resolved:

```jsonc
{
  // "granted" | "denied" | "cancelled". Cancelled means the turn was
  // cancelled while the prompt was open.
  "decision": "granted",
}
```

### Stdin payload — turn events

`TurnStart` and `Interrupt` use only the common fields. `TurnEnd` adds the
assistant's reply and `StopFailure` adds the provider error:

```jsonc
{
  // string (TurnEnd). The assistant's text for the turn.
  "last_assistant_message": "Here's what I found...",

  // string (StopFailure). The provider error.
  "error": "Rate limit reached",
}
```

### Stdin payload — session and compaction events

```jsonc
{
  // "startup" | "resume" (SessionStart). Resume means --continue or --last.
  "source": "startup",

  // string (SessionEnd). Currently always "exit".
  "reason": "exit",

  // "auto" | "manual" (PreCompact, PostCompact). Manual is /compact.
  "trigger": "auto",
}
```

### Output envelope (common)

Fields a hook may print to stdout on exit 0. All are optional and apply to every
event:

```jsonc
{
  // number. Defaults to 1. Unknown higher values still parse; exists for
  // forward-compat.
  "version": 1,

  // boolean. If true, ends the turn entirely. User takes over.
  "halt": false,

  // string. Shown when denying (to the model) or halting (to the model and
  // user).
  "reason": "not allowed",

  // string | string[]. Appended to what the model sees. Empty entries are
  // dropped.
  "context": "Rewrote with RTK",
}
```

### Output envelope — PreToolUse

Extends the common envelope:

```jsonc
{
  // ...common fields...

  // "allow" | "deny" | null. null/omitted = no opinion, the tool still goes
  // through the normal permission prompt. "allow" is affirmative: pre-approves
  // the tool call and bypasses the prompt. "deny" blocks the call; the model
  // sees the error and may try something else.
  "decision": "allow",

  // object. Shallow-merge patch against tool_input. Nested objects are
  // replaced wholesale, not deep-merged.
  "updated_input": {
    "command": "bun test",
  },
}
```

### Output envelope — PostToolUse

Same as the common envelope plus `updated_output`, a string that **replaces**
what the model sees as the tool's response. The tool has already
run, so `decision: "deny"` cannot block it; its `reason` is appended to the
output as feedback for the model instead.

`PostToolUseFailure` accepts `halt` and `context` only.

### Output envelope — PreCompact

Same as the common envelope. `halt: true`, `decision: "deny"`, or exit 2
blocks compaction and leaves the conversation as it was. Claude Code's
`decision: "block"` works too.

### Exit codes

| Code  | Meaning                                                                                               |
| ----- | ----------------------------------------------------------------------------------------------------- |
| `0`   | Success. Stdout is parsed as the output envelope.                                                     |
| `2`   | Block. Stderr becomes the reason, falling back to the envelope's `reason`.                            |
| `49`  | Halt the whole turn. Stderr becomes the halt reason.                                                  |
| other | Non-blocking error, logged and ignored (denies on `PreToolUse` when `on_error` is `"deny"`). If stdout holds a JSON object it is applied all the same. |

Exit `2` only blocks on events that can block something (`PreToolUse`,
`PreCompact`). On `PostToolUse` it becomes feedback for the model; on
observe-only events it is logged.

### Aggregation

When multiple hooks match the same event, results compose in **config order**.

Universal rules:

1. `halt` is sticky: if any hook halts, the turn ends.
2. `reason` values concatenate with `\n` in config order. Halt-only hooks
   without a deny still contribute their reason.
3. `context` values concatenate with `\n` in config order. String entries and
   array entries flatten uniformly.

PreToolUse-specific rules:

1. `decision` precedence: `deny` > `allow` > `null`. First deny determines the
   outcome; subsequent allows don't override. If the final aggregated decision
   is `allow`, Crush pre-approves the tool call and skips the permission
   prompt. If it's `null` (no hook allowed), the tool goes through the normal
   permission flow.
2. `updated_input` patches shallow-merge sequentially against the original
   `tool_input`. Later patches override earlier ones on colliding keys. Patches
   are **ignored** if the final decision is deny or halt.

PostToolUse-specific rules:

6. `updated_output` **replaces** the tool output. When several hooks set it,
   the last one in config order wins.

PreCompact-specific rules:

7. `halt` or `deny` blocks compaction and leaves the conversation as it was.

### Environment variables

See [Environment Variables](/integrations/hooks/input-output#environment-variables) for the full list.

---

## Whatcha think?

We'd love to hear your thoughts on this project. Need help? We gotchu. You can
find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

---

Part of [Charm](https://charm.land).

[![The Charm logo](https://stuff.charm.sh/charm-banner-softy.jpg)](https://charm.land/)

<!--prettier-ignore-->
Charm热爱开源 • Charm loves open source
