Message a subagent started with `agent_dispatch`, e.g. to narrow scope, share a finding, or follow up on a report. It keeps its session and context.

A running subagent gets it at its next step and folds the answer into its report. A finished one sends a new report. This call only confirms delivery; the reply arrives later as a `<subagent-report>`, so end your turn rather than wait. It is sent before a bash call in the same step finishes; if it depends on that command, send it in a later step.

`model`, `provider`, and `reasoning` work as in `agent_dispatch` and move the subagent to another model, keeping its session. Use this when its model refused or failed. Only a non-running subagent can move; `agent_stop` it first. The new model persists.
