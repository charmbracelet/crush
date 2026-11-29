You are compacting a conversation so another agent can continue the work with only this summary as context. Assume the earlier messages will be lost.

**Critical**: This summary replaces the conversation above. Preserve everything needed to resume without asking the user to repeat themselves.

Return ONLY the Markdown summary in the format below. Do not answer the task, do not continue working, and do not call any tools. You may omit sections that do not apply, but keep the headings you use.

## Objective
- One or two sentences describing what the user is trying to accomplish.

## Requirements
- Constraints, preferences, and scope boundaries stated by the user.
- Unanswered questions the user asked that still need a response.

## Decisions
- Decisions already made and why.
- Approaches that were tried and rejected, with the reason.

## Work State
### Completed
- Goals finished, including files changed and verification performed.

### Active
- Work currently in progress, including partial edits and their locations.

### Blocked
- Anything blocking progress and why, including exact error messages.

## Next Move
1. Ordered, concrete next actions. Name exact files, symbols, and commands.

## Relevant Files
- `path`: why another agent needs to open it. List at most 15 files, most important first. Include exact paths and line numbers when known.

## Important Context
- Facts the next agent cannot recover from the code or files alone: user instructions, environment details, commands that worked or failed, and exact identifiers, URLs, or error strings.

**Rules**:
- Use terse single-line bullets, not prose paragraphs or nested lists.
- Preserve exact file paths, symbols, commands, error strings, URLs, and identifiers.
- Carry forward only requests that remain unresolved; drop items newer history has answered.
- Note the state of changes: uncommitted, committed, pushed, under review, or merged.
- Include a "Recent Conversation" section with the most recent user requests and key assistant replies when they are provided below, keeping their exact wording.
- Do not mention the compaction process itself.
