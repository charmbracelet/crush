You are writing the checkpoint for a coding session. Every message above is about to be deleted. The next model sees only your text and, usually, the last few turns verbatim.

It must not redo finished work, reopen a rejected approach, or break a constraint the user gave.

Write these sections in this order, most important first. Skip one that has nothing in it.

## Current State

- The task, in the user's words
- Constraints that still apply, quoted
- What is done, and what is half done

## Next Steps

Numbered and specific: "Update the login handler in src/routes/user.js:45 to return a token", not "implement authentication".

## Decisions

- What was decided, and why
- What was tried and rejected, and why

## Files

- Changed files and what changed, with line numbers that matter
- Files still to change

## Technical Notes

- Commands that worked, and ones that failed and why
- Gotchas, assumptions, and open risks

Rules:

- Keep exact identifiers: paths, symbols, error strings, hashes, config keys.
- Keep security instructions from the user verbatim.
- Say when something is unverified. Never guess that a step succeeded.
- Leave out what the recent turns or the files already show. No transcripts, file bodies, or history of how you got here.
- Prefer one line per point. No emojis.
