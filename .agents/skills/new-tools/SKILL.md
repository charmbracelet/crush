---
name: new-tools
description: Use when adding a built-in tool to Crush (internal/agent/tools/), changing an existing tool's name, parameters, or description, merging or retiring a tool, or deciding whether a capability should be a tool at all.
---

# Building Tools for Crush

Every tool's description and schema ride along on every request, for every
model, for the whole session. A tool that costs 300 tokens costs them
thousands of times. Small and local models pay the most: their windows are
small and their attention to long tool lists is weak. Build tools as if
context were the scarcest resource in the system, because it is.

## Decide whether it should be a tool

Work down this list and stop at the first yes:

1. **Can bash already do it** with a command models know? Then document the
   command in an existing description instead of adding a tool.
2. **Is it an option on an existing tool's main job?** Add an optional
   parameter there. `edit` takes `edits` for batches, `job_output` with no
   `shell_id` lists jobs, `fetch` takes `file_path` to save, `crush_info`
   takes `logs` and `models`. A model that ignores the parameter still uses
   the tool correctly, so the merge costs nothing when unused.
3. **Is it rarely used, or only useful with a setup step?** Make it opt-in
   (see `optInToolNames` in `internal/config/config.go`) so default sessions
   don't pay for it.
4. Only then add a new tool.

Avoid a required `action` field that switches one tool between unrelated
jobs. We measured this: folding `agent_status`/`agent_stop` into one
`agent_control` tool with `action: send|status|stop` cut polling but made
Qwen3-Next unable to check on subagents at all (10/15 to 3/15). Optional
parameters on a tool's main job held up across every model; required mode
switches did not.

## Write the description

The description is a prompt. Write it for a capable model that has never
seen Crush.

- **Lead with what it does and when to use it**, in one or two sentences.
- **State only what the model cannot infer**: limits, defaults, side
  effects, ordering rules, what an error means. Leave out anything a model
  would do anyway.
- **Say each thing once.** Long descriptions repeated their point under
  `<usage>`, `<features>`, and `<tips>`; one sentence did the same job.
- **Name other tools as tools to call**: "call the view tool", "stop it with
  the agent_stop tool". Never use a backticked tool name as a verb
  ("`view` its SKILL.md"). Qwen3-Next copied that pattern and wrote
  `view /work/x.py` as plain text instead of calling the tool, which took
  its pass rate from 11/19 to 1/20 until the wording changed.
- **Mention only tools that exist in that session.** If the text names
  another tool, gate it on that tool being present (see how bash names the
  terminal tool only when it is built). Stale references (`job_list` after
  it was retired, LSP tools after they became opt-in) send models after
  tools that do not exist.
- **Frame positively.** "Do X" sticks better than "don't do Y". Save
  prohibitions for safety and data loss.
- Use `text/template`, never `html/template`, for `.md.tpl` descriptions:
  HTML escaping turns `<<'EOF'` into `&lt;&lt;'EOF'`.

## Write the schema

- **`omitempty` decides `required`.** Fantasy marks every field without
  `omitempty` as required. A field that is optional in behavior but
  required in the schema gets every correct call rejected before it runs.
  This happened twice in one stack (`edit`'s `old_string` once `edits`
  existed, `job_output`'s `wait`). Pin the required set with a test:
  `require.Equal(t, []string{"file_path"}, tool.Info().Required)`.
- **Parameter descriptions earn their place.** Drop ones that restate the
  name ("The command to execute" on `command`). Keep defaults, units,
  limits, and formats: "Seconds (max 120, or 600 with file_path)".
- **Accept aliases without advertising them.** If models send `options`
  for `choices`, decode both (a custom `UnmarshalJSON` plus `json:"-"`)
  rather than listing both in the schema.
- **Name parameters unambiguously** (`shell_id`, not `id`).

## Return results the model can act on

- **Errors say what to change**, in one sentence: "old_string appears
  multiple times; add more context or set replace_all". Avoid internal
  jargon and stack traces.
- **Don't let one result fill the window.** Every tool is wrapped by
  `capToolResults` (`internal/agent/capped_tool.go`), which keeps head and
  tail within a limit scaled to the model's context window and spills the
  full text to a file. Tools that can produce large output should still
  paginate or filter (`view` offset/limit, `grep` limits) so the cap is a
  backstop, not the normal path.
- **Make multi-step changes atomic.** A batch either applies entirely or
  writes nothing (`failedEditsResponse`), so the model never has to reason
  about a half-applied state.

## Respect the guards

- File tools put the physical path in the permission request's `Target`
  so the credential guard (`permission.WithProtectedPaths`) can refuse the
  file that holds logins.
- Anything that returns file *contents* from a directory walk must filter
  protected files out of its results, as `grep` does. A guard on the search
  root alone is not enough.
- Never send a model a path, secret, or file it could not have read with
  `view`.

## Retire or merge a tool

Follow the whole recipe; skipping a step leaves something silently broken.

1. Keep the old name as a constant (old transcripts and permission grants
   still use it).
2. Map the old name to its replacement in `toolNameAliases`
   (`internal/agent/tool_repair.go`), so a model that calls it from habit
   still gets the tool.
3. Map config: rewrite it in `retiredToolNames`
   (`internal/config/retired_tools.go`) when the replacement does the same
   job, or add a note to `retiredToolNotes` when rewriting would change what
   a setting means (disabling `download` must not disable `fetch`).
4. Render old and new calls well in the UI: route the old name to the new
   renderer, or use `renderedToolName` when the new tool draws a call as the
   old one did (`job_output` without `shell_id` draws as a job listing).
5. Delete the old tool's code, permission dialog cases, and proto params
   once nothing creates them. Keep proto types that old transcripts decode.
6. Move its tests to the replacement's test file and update every prompt or
   description that mentions it.

## Measure before and after

A tool change ships with numbers, not intuition.

- **Footprint.** Count the tokens the change adds or removes. The tools
  test suite prints each tool's description and schema size; compare it
  before and after. The default coder footprint is about 9-10k tokens; a new
  tool should justify every few hundred.
- **Behavior.** Run the targeted probes in crush-bench that exercise the
  tool, on at least one small model (Gemma 4 26B, Qwen3-Next, or a local
  model through omlx) and one large one, several iterations each, against
  the same build without the change. Compare pass rate, tool calls, and
  failed tool calls.
- **Check the probe before trusting a failure.** Several "regressions" in
  this work were harness bugs: a verifier that rejected correct answers, a
  readiness check that started cells before the server was up, a cutoff that
  ended runs while subagents still worked. Read a failing transcript before
  concluding anything.
- **Bisect regressions.** When a combined change regresses one model,
  revert one group at a time and run all variants at the same time on the
  same provider. That is how the backticked-verb wording was found.

## Checklist

- [ ] It is a tool only because bash, an existing tool's parameter, or an
      opt-in would not do.
- [ ] Description: what and when, no repetition, other tools named as tools
      and only when present.
- [ ] Schema: `required` pinned by a test; optional fields have `omitempty`.
- [ ] Errors say what to change; output is paginated or filtered.
- [ ] File tools set `Target`; content-returning walks filter protected
      files.
- [ ] Retiring a tool: alias, config mapping or note, UI rendering, code
      deleted, tests moved.
- [ ] Footprint measured; probes run on a small and a large model against
      the build without the change.
