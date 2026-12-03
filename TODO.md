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

---

# Session Screen — OpenCode Parity

Concrete changes derived from comparing Crush's session screen
(`internal/ui/chat/`, `internal/ui/model/`, `internal/ui/attachments/`)
against OpenCode's Rust TUI (`anomalyco/opencode`, `dev`,
`packages/cli-rs/crates/tui/src/routes/session/messages/` and
`packages/cli-rs/crates/tui/src/prompt/`).

Covers message display, the input/composer, and pasted context. Item 13 reuses
the panel primitive from item 1 where the shapes overlap.

---

## P0 — Foundational

### [ ] 13. Raised message-block primitive
- **Target:** new `internal/ui/chat/block.go` (or extend `panel.go` from
  item 1); styles in `internal/ui/styles/styles.go` (`Messages.Block*`).
- **Approach:** port OpenCode's `messages/user.rs` block:
  - full-width `background.raised` fill,
  - heavy left rule only (`BorderStyle::Heavy`, left side), tinted by the
    agent's categorical color; dim to `border.base` while queued/pending,
  - 2-col horizontal padding, 1-line top/bottom padding,
  - optional chip rows (skills, files) and image row above the body,
  - hover darkens the fill; click is an optional action hook,
  - reuse the panel (item 1) for the shell/edit/write blocks so the raised
    look is consistent everywhere.
- **Acceptance:** a `block` struct renders like OpenCode's user block at any
  width; agent tint and pending-dim behave; unit + golden capture added.

### [ ] 14. Composer + footer parity vs OpenCode v2
- **Target:** `internal/ui/model/composer.go`, `ui.go` (`renderEditorView`,
  `composerFooterRow`), `pills.go`, `mentions.go`, `paste.go`; styles in
  `internal/ui/styles/styles.go` (`Editor.*`).
- **Approach:** compare the whole input surface against OpenCode v2's
  `prompt/editor.rs`, `prompt/metadata.rs`, and the prompt footer, then close
  the gaps in one pass:
  - the frame, paste labels, attachment thumbnails, mention tracking,
    metadata row, queued dock, and cwd:branch footer are implemented; verify
    them together at wide and narrow widths,
  - add footer hover brightening and the editor-context file label,
  - resolve the placeholder: either match OpenCode's `Ask anything
    "<example>"` / `Run a command "<example>"` or drop the unused
    `askExample` / `shellExample` / `clipPlaceholder` fields,
  - restore mention attachments on undo/redo, or document that the textarea
    has no undo,
  - **generation indicator:** while any subagent is running, the footer must
    keep showing the session is working (for example `N subagents working`
    with the spinner) even after the main agent finishes, instead of falling
    back to `cwd:branch`.
- **Acceptance:** the composer, metadata row, footer, and queued dock match
  OpenCode v2 at wide/narrow widths; the footer reflects main-agent and
  subagent activity; no dead placeholder or mention fields remain.

---

## P1 — Message views

### [ ] 15. Assistant footer line
- **Target:** `internal/ui/chat/messages.go` (`AssistantInfoItem`).
- **Approach:** port `messages/footer.rs` `Footer`:
  - one line `Agent · model · duration · tok/s · interrupted`,
  - agent name tinted by agent color (muted on error),
  - width gating: model at ≥28 cols, duration hidden 28–36, tok/s only when
    enabled, `interrupted` when the step error is "Step interrupted",
  - keep the existing Prism `model → routed` formatting.
- **Acceptance:** footer matches OpenCode at narrow/wide widths; prints
  `interrupted` only for interrupted steps; no double "Canceled" banner.

### [ ] 16. Per-step token usage table
- **Target:** `internal/ui/chat/messages.go`; port helpers into
  `internal/ui/chat/usage.go`.
- **Approach:** port `messages/footer.rs` `UsageInner`:
  - summary row `Tokens: N steps · latest: X new · Y cached · Z total`, with
    a warning suffix for likely cache busts,
  - click toggles a table: `Step  New  Cached  Total` per assistant step,
    finish reason, and optional per-tool summaries when verbose,
  - port `total`, `tokens_per_second`, `cache_reuse_drop`, `turn_duration`
    from the same file.
- **Acceptance:** token math matches OpenCode; table expands/collapses by
  click and keyboard; cache-bust warning uses the same threshold.

### [x] 17. Reasoning box parity
- **Target:** `internal/ui/chat/assistant.go` (`renderThinking`,
  `ToggleExpanded`).
- **Approach:** align with `messages/reasoning.rs`:
  - heavy left border only when open; none when collapsed,
  - running header `Thinking` / `Thinking: <summary>`; done header
    `Thought: <summary> · <duration>`,
  - `+`/`-` toggle when thinking is hidden by config,
  - warning tint on hover/open; body padded 3 when hidden, 1 otherwise,
  - derive `<summary>` from a leading `**…**` line (`summary()`).
- **Acceptance:** collapsed/hidden/open states match OpenCode; summary and
  duration appear; hover recolors without rebuilding.

### [ ] 18. User message chips + inline image previews
- **Target:** `internal/ui/chat/user.go`; `internal/ui/attachments`;
  `internal/ui/chat/images.go`.
- **Approach:** port `messages/user.rs` + `messages/images.rs`:
  - render user body inside the block (item 13),
  - skill chips row (`[skill] name`) and file/dir chips row,
  - inline image previews above the body, up to 3 with `+N more`, decoded
    from inline data or a media hash; dedupe inline images,
  - linkify URLs in the body.
- **Acceptance:** user turns show the raised block, chip rows, and image
  previews; keyboard copy (`c`/`y`) still copies the raw text.

### [ ] 19. Compaction transcript rows
- **Target:** `internal/ui/chat/assistant.go` (summary message path) or new
  `internal/ui/chat/compaction.go`.
- **Approach:** port `messages/compaction.rs`: a rule line with a status
  label (Running/Completed/Failed/Cancelled) and usage, plus an expandable
  markdown summary body.
- **Acceptance:** compaction renders as a distinct rule row, expands to the
  summary, and reflects status.

### [ ] 20. Background-work hint
- **Target:** `internal/ui/model/ui.go` (turn/status area); shell tool result.
- **Approach:** port `messages/background.rs`: after 3 s of a running shell,
  show `Press <key> to run this in the background`, using the bound
  `session.background` key; clear once it stops or backgrounds.
- **Acceptance:** hint appears only after the delay for a foreground shell,
  names the real keybinding, and disappears on completion.

---

## Reference — Session screen

- OpenCode messages: `routes/session/messages/user.rs`, `assistant.rs`,
  `reasoning.rs`, `footer.rs`, `images.rs`, `compaction.rs`, `background.rs`;
  `routes/session/queued.rs`.
- OpenCode composer: `prompt/editor.rs`, `paste.rs`, `attach.rs`,
  `metadata.rs`, `submit.rs`, `autocomplete/parts.rs`; `routes/session/form.rs`.
- Crush today: `internal/ui/chat/user.go`, `assistant.go`, `messages.go`;
  `internal/ui/model/ui.go`, `pills.go`, `status.go`;
  `internal/ui/attachments/attachments.go`; styles in
  `internal/ui/styles/styles.go`.
