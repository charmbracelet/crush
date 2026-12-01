# Tool Action Viewing — OpenCode Parity

Concrete changes derived from comparing Crush's `internal/ui/chat/` against
OpenCode's Rust TUI (`anomalyco/opencode`, `dev`,
`packages/cli-rs/crates/tui/src/routes/session/tools/`).

Each item lists the target, the approach, and acceptance criteria. Work top to
bottom; items are ordered by user-visible impact and dependency.

---

## P0 — Foundational

### [ ] 1. Add a reusable block/panel primitive
- **Target:** new `internal/ui/chat/panel.go`; styles in
  `internal/ui/styles/styles.go` (`Tool.Panel*`).
- **Approach:** port OpenCode's `BlockTool` (`tools/dispatch.rs:574-765`):
  - heavy left rule (`BorderStyle::Heavy`, left side only),
  - `background.raised` fill, 1-line top/bottom padding, 2-col left/right
    padding,
  - column layout: header, children (gap 1), error line,
  - header variants: none, title, `label + path` with path truncation,
  - spinner in header while running; permission state recolors header to
    warning; error line red,
  - clickable + hover recolor when the block has an action.
- **Acceptance:** a `panel` struct renders identically to OpenCode's block
  given the same header/body/error; unit test for width/padding/truncation;
  golden capture added to `docs/tui-comparison/`.

### [ ] 2. Split "streaming input" from "running"
- **Target:** `internal/ui/chat/tools.go` (`ToolStatus`, `computeStatus`,
  `IsStreamingInput`).
- **Approach:** introduce a `Streaming` state distinct from `Running` so a
  renderer can show `Writing command…` / `# Preparing edit…` while the model
  is still emitting arguments, then switch to the executing view.
- **Acceptance:** tools can branch on streaming vs running; existing tests
  pass; no behavior change to status icons until renderers use it.

---

## P1 — Per-tool views

### [ ] 3. Shell → panel view
- **Target:** `internal/ui/chat/shell.go`.
- **Approach:** replace header+body with the panel (item 1):
  - body line: `$ cmd` when done, `cd dir && cmd` when a workdir is set,
  - output muted, collapse to 10 lines (`MAX_LINES`), click to expand,
  - `Background` badge for detached jobs (replace the `Job (Start) PID` header
    with a badge; keep PID in expanded details),
  - `Writing command…` spinner while streaming, spinner + command while
    running,
  - stopped/interrupted shell: show output then the notice as the error line,
  - keep the elapsed `took` chip in the header.
- **Acceptance:** running, background, stopped, and error shells render like
  OpenCode; expand/collapse works by mouse and keyboard; tests updated.

### [ ] 4. Edit → panel view with diagnostics
- **Target:** `internal/ui/chat/file.go` (`EditToolRenderContext`).
- **Approach:** panel with header `← Edit <relative path>`; diff view
  unchanged; streaming header `# Preparing edit…`; append LSP diagnostics
  under the diff (item 10); keep the error line above the diff.
- **Acceptance:** path truncates correctly at narrow widths; diagnostics
  render when present; denied edits keep the existing WARN treatment.

### [ ] 5. Write → inline while preparing, panel when done
- **Target:** `internal/ui/chat/file.go` (`WriteToolRenderContext`).
- **Approach:** inline row `← Write <path>` (spinner `Preparing write…`) until
  completion, then panel `# Wrote <path>` with numbered, syntax-highlighted
  content and diagnostics.
- **Acceptance:** no layout jump larger than the row→panel switch; content
  stays collapsed like today until expanded.

### [ ] 6. Subagent → clickable navigation row
- **Target:** `internal/ui/chat/agent.go`.
- **Approach:** collapse the subagent into one inline row:
  - `│ Delegating…` while running, `✓ <Agent> Subagent — <desc> · <model>`
    when done, `↳ Continue subagent` for continuations,
  - icon states: running `│`, continue `↳`, complete `✓`, error `✗`,
  - click navigates to the child session (wire through the UI model),
  - **remove** the inline nested-tool tree (or gate it behind an "expand"
    toggle if we want to keep the trace; default off).
- **Acceptance:** parent timeline no longer grows with child tools by default;
  clicking opens the child session; dispatch label/model still shown; tests in
  `subagent_render_test.go`, `version_bump_test.go` updated.

### [ ] 7. Centralize one-line tool summaries
- **Target:** new `internal/ui/chat/summary.go` (or `toolsummary.go`).
- **Approach:** port `tool_info.rs` (`tool_inline_info`, `call_summary`,
  `run_*`): one function per tool returning `{icon, title, description,
  block, body}`, shared by the TUI (and later `crush run`/mini). Renderers
  consume the summary instead of re-parsing params.
- **Acceptance:** Read/Glob/Grep/WebFetch/WebSearch/Skill/Generic render from
  the summary; no duplicated param parsing in each renderer.

### [ ] 8. Inline rows for read/search/web/skill
- **Target:** `internal/ui/chat/file.go`, `search.go`, `generic.go`; new
  inline helper.
- **Approach:**
  - `→ Read <path>:<start>-<end>` (+ `↳ Loaded <path>` lines), no content dump
    unless expanded,
  - `✱ Glob "<pattern>" in <path> (<n> matches)`,
  - `✱ Grep "<pattern>" in <path> (<n> matches)`,
  - `% WebFetch <url>`, `◈ Web Search "<query>"`, `→ Skill "<id>"`,
  - muted text; error expands on click; denied rows struck through.
- **Acceptance:** these tools take one line collapsed; metadata counts/line
  ranges are accurate; expansion still shows full output.

### [ ] 9. Generic → inline `tool [key=value …]`
- **Target:** `internal/ui/chat/generic.go`, `mcp.go`.
- **Approach:** one-line `call_summary`; click expands a `key: value` list plus
  output; MCP tools use the same row with the MCP name/arrow prefix.
- **Acceptance:** unknown/MCP tools are one line by default; expanded view
  shows pretty-printed values; copy (`c`/`y`) still works.

---

## P2 — Polish

### [ ] 10. LSP diagnostics in edit/write
- **Target:** edit/write renderers; LSP state plumbing already in
  `internal/lsp`.
- **Approach:** after the diff/content, render diagnostics for the file
  (severity icon + line + message), matching OpenCode's `diagnostics::view`.
- **Acceptance:** diagnostics appear for files with LSP errors; hidden when
  none; not shown for denied/failed calls without content.

### [ ] 11. Color semantics
- **Target:** `internal/ui/styles/styles.go`, all tool renderers.
- **Approach:** muted default; warning color when a permission prompt is
  pending; red for errors; brighten on hover when clickable; strike through
  denied calls (`QuestionRejectedError`, `rejected permission`, `specified a
  rule`, `user dismissed`).
- **Acceptance:** matches OpenCode's `InlineInner::fg`/`denied` behavior;
  visual captures updated.

### [ ] 12. Streaming labels
- **Target:** all renderers via item 2.
- **Approach:** `Writing command…`, `# Preparing edit…`, `Preparing write…`,
  `Delegating…`, `Reading file…`, `Finding files…`, `Searching content…`,
  `Fetching from the web…`, `Searching web…`, `Loading skill…`.
- **Acceptance:** label swaps to the finished view on completion; no flicker.

---

## Reference

- OpenCode primitives: `tools/dispatch.rs` (`InlineTool`, `BlockTool`,
  `Status`, `Header`, `status_badge`).
- OpenCode tools: `shell.rs`, `edit.rs`, `write.rs`, `read.rs`, `subagent.rs`,
  `generic.rs`, `inline.rs`, `execute.rs`, `todo.rs`.
- OpenCode summaries: `packages/cli-rs/crates/ui/src/tool_info.rs`.
- Crush today: `internal/ui/chat/tools.go`, `shell.go`, `file.go`, `agent.go`,
  `generic.go`, `mcp.go`; styles in `internal/ui/styles/styles.go`
  (`Tool` struct, line ~416).
