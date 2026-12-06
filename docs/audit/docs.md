# Audit: docs and prompts

Scope: `AGENTS.md`, `README.md`, `internal/ui/AGENTS.md`, the system prompt
templates in `internal/agent/templates/`, and user-facing docs under `docs/`.

Every claim was checked against the current tree on `main` (`a82e132f`).
The authoritative built-in tool list is
`internal/config/config.go:allToolNames`: `subagent`, `shell`, `edit`, `glob`,
`grep`, `question`, `read`, `write`, `list_mcp_resources`,
`read_mcp_resource`.

| ID | Severity | Location | Issue | Evidence | Fix | Status |
| --- | --- | --- | --- | --- | --- | --- |
| A1 | high | `internal/agent/templates/coder.md.tpl` | References removed or renamed tools: `multiedit`, `agent_dispatch`, `agent_status`, `find_references`, the `View` tool, the `ls` tool, and the removed `fetch` tool (`curl` workaround). | The names do not exist in `allToolNames`; delegation is the single `subagent` tool; `read` replaced `view`; `shell` replaced `bash`. | Rewrite the affected lines to the current tool names and describe blocked network commands accurately. | fixed |
| A2 | high | `internal/agent/templates/plan.md.tpl` | Plan-mode tool list advertises `multiedit` and `ls`. | `resolvePlanTools` only returns `glob`, `grep`, `question`, `read` (`internal/config/config.go`). | Remove the removed tools from the capability list and workflow. | fixed |
| A3 | medium | `AGENTS.md` | Architecture tool list says `bash, edit, view, grep, glob`; build/test examples point at `internal/llm/prompt` and `internal/tui/components/core`, which do not exist; golden-file instructions are stale. | `internal/agent/tools` has no `view`/`bash`; those paths are absent; no catwalk golden-update workflow is wired for that path. | Update names, point the single-test example at a real package, and replace the golden-file section with the real test commands. | fixed |
| A4 | medium | `internal/ui/AGENTS.md` | Renderer table lists `Agent, AgenticFetch` and omits the file/search/shell renderers; claims `list.List` has no render cache. | `internal/ui/chat` renderers live in `file.go`, `search.go`, `shell.go`, `agent.go`, etc.; `internal/ui/list/list.go` has a render cache keyed by `(pointer, width, version)`. | Refresh the renderer table and the caching note. | fixed |
| A5 | high | `README.md` | Permission examples use removed tools: `view`, `ls`, `bash`, `sourcegraph`; prose calls it the "bash tool". | None of those are built-in tool names; the tool is `shell` and search is `grep`/`glob`. | Use current names and update the prose. | fixed |
| A6 | medium | `docs/config/README.md`, `docs/hooks/README.md`, `docs/plans/hooks-backlog.md` | Removed/renamed tools appear in examples and matchers (`view`, `ls`, `multiedit`, `agentic_fetch`), and the shell tool is called "bash". | Same tool inventory evidence as A1. | Update examples and matcher regexes; keep only real names. | fixed |
| A7 | medium | `internal/skills/builtin/*/SKILL.md`, `.agents/skills/*/SKILL.md` | Builtin skills reference `View`, `bash`, `multiedit`, `agentic_fetch`, `view`/`ls` matchers. | Same inventory; these files are loaded into agent context and are user editable. | Update to `read`, `shell`, `edit`, `subagent`, and current matcher names. | fixed |
| A8 | low | `docs/opencode-aliases/README.md` | Table still says `subagent` is "delegation tools (Phase 3)". | The phase is complete; the single `subagent` tool is shipped. | Drop the phase annotation. | fixed |
