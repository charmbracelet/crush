Start a background subagent. It returns at once with the subagent's name (your `label` with a first name added, e.g. `betty-date-impl`). The result arrives later as a `<subagent-report>` under that name and wakes you with a new turn. Do other independent work, then end your turn. Do not poll or sleep.

Use it to fan out work or offload heavy reading. For an answer you need before continuing, use `agent`, which blocks.

`label` names the scope (`auth-review`). Address the subagent by the returned name in `agent_send`, `agent_status`, and `agent_stop`.

`access`: `read` (default) inspects and runs but cannot edit; `write` can edit. In plan mode only `read` is available, and its subagents cannot run commands. Give parallel write subagents non-overlapping scopes.

The prompt is all it sees, not this conversation or other subagents. Say what to examine, what to do, and what to return.

`model` picks another model; call the crush_info tool with `models: true` for the providers you can use, their models, and each model's reasoning levels. `provider` requires `model` and defaults to the parent's. `reasoning` sets how hard the subagent thinks. The override persists for follow-ups and resumes.

Subagents survive user interrupts and accept `agent_send` follow-ups after reporting. A subagent that reaches its step limit wraps up with a progress report, and one that loops keeps its session too; continue either with `agent_send` using its name.
