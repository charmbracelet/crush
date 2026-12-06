Launch a `subagent` that works in its own context window and reports back a single result.

Use this to:
- Fan out independent work. Emit several `subagent` calls in one message and they run concurrently. Reviewing several aspects of a change, searching several subsystems, or checking several hypotheses are all a good fit.
- Keep your own context clean. A subagent can read a large amount of material and hand back only the conclusion, which extends how long this session runs before it needs compaction.

Parameters:
- `agent` — `read` (the default) lets it inspect the codebase and run commands but not change files; `write` also allows edits. Use `read` for review and investigation, `write` for self-contained changes with a scope that will not collide with other subagents. You may also pass the id of a custom subagent defined by the user.
- `description` — a short label for this subagent's scope. It names the background task when the call is handed off.
- `prompt` — a standalone brief: what to examine or do, and what shape the answer should take. Subagents cannot see your conversation, each other, or anything you did not put in the prompt.
- `background` — start the subagent detached instead of waiting for it. Its report arrives later and wakes you.
- `sessionID` — continue an existing subagent session, when resuming work.
- `model` — optional model override for this subagent, as `provider/model` or `provider/model#effort`.

Subagents cannot launch further subagents. You get one text response back per call; if the work needs a conversation, do it yourself.
