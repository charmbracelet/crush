# Audit: tools and agent loop

Scope: `internal/agent` (tools, loop, delegation, hooks, prompts loader),
`internal/skills`, MCP resource tools, and tool-call rendering in
`internal/ui/chat`.

Baseline: `env -u LD_PRELOAD go build ./...` clean;
`go test ./internal/agent/tools/` passes.

| ID | Severity | Location | Issue | Evidence | Fix | Status |
| --- | --- | --- | --- | --- | --- | --- |
| C1 | high | `internal/agent/testdata/TestCoderAgent/prism-flash/` | VCR cassettes for removed tools remain (`download_tool.yaml`, `fetch_tool.yaml`, `ls_tool.yaml`, `multiedit_tool.yaml`, `sourcegraph_tool.yaml`). No test references them. | `grep` finds no test using these names; `allToolNames` has none of these tools. | Delete the stale cassettes. | fixed |
| C2 | medium | `read.md.tpl`, `write.md`, `shell.md.tpl` | Descriptions reference removed tools (`ls`, `multiedit`, `View`, `LS`, `Agent`). | Same tool inventory. | Reword to `glob`, `edit`, `read`, `subagent`. | fixed |
| C3 | medium | `internal/config/config.go:resolvePlanTools` | Comment claims plan tools include read-only LSP lookups and "both delegation styles", but the list has neither. | Function body lists only glob/grep/question/read. | Correct the comment. | fixed |
| C4 | medium | `internal/ui/chat/tools.go:prettifyToolName` | The `read` tool rendered as `View`. | `case tools.ReadToolName: return "View"`. | Return `Read`. | fixed |
| C5 | medium | `internal/proto/tools.go` | Stale `ls` protocol constants/types and "view tool" comments survive the rename. | `LSToolName`, `TreeNode` are unused in-tree; comments say "view tool". | Remove unused `ls` types and update comments. | fixed |
| C6 | low | `internal/agent/common_test.go:65` | `testEnv` hardcodes `/tmp/crush-test`, which is not writable on Android/Termux, masking the `internal/agent` suite. | `mkdir /tmp/crush-test: permission denied`. | Cannot change without invalidating recorded cassette paths; document as an environment limitation. | open |
| C7 | low | `internal/agent/plan_prompt_test.go` | Expected plan tool list was stale (agent_dispatch, lsp_*, ls, sourcegraph, view). | `resolvePlanTools` now returns `subagent`, `glob`, `grep`, `question`, `read` (see B6). | Update expectations. Verified by inspection; the suite is blocked by C6 here. | fixed |
| C8 | low | `internal/agent/tools/glob.go` | Results were sorted shortest-path-first while the description promises modification-time order. | `glob.md.tpl`: "sorted by modification time". | Sort newest-first and add a test. | fixed |
| C9 | low | `internal/agent/tools/write.go` | A file never read produced the confusing "modified since last read" error with a year-1 timestamp. | `modTime.After(zero)` is always true. | Emit the explicit read-first error and test it. | fixed |
| C10 | low | `internal/ui/chat/tools.go` and related comments | Dead copy-formatting stubs for removed tools (`multiedit`, `fetch`, `agentic_fetch`, `web fetch`) and comments calling the shell tool "bash" survived the rename. | Functions had no callers; comments named nonexistent tools. | Remove the dead stubs and refresh comments to `shell`/`read`/`subagent`. | fixed |
