# Tool Action Viewing — OpenCode Parity

> **Authority:** `docs/design/DESIGN.md`. This file is a flat checklist, not a
> design document; the P0/P1/P2 labels below are local checklist groups, not
> DESIGN.md phase names. Where a checklist item describes UI behavior,
> DESIGN.md sections 6–7 are authoritative.

Concrete changes derived from comparing Crush's `internal/ui/chat/` against
OpenCode's Rust TUI (`anomalyco/opencode`, `dev`,
`packages/cli-rs/crates/tui/src/routes/session/tools/`).

Each item lists the target, the approach, and acceptance criteria. Work top to
bottom; items are ordered by user-visible impact and dependency.

---

## P0 — Foundational

### [x] 1. Add a reusable block/panel primitive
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
- **Status:** Done. `internal/ui/chat/panel.go` renders the heavy-rule raised
  block with none/title/path headers, a spinner, permission warning chrome,
  an error row, and clickable hover; `chat.Block` supplies the shared
  surface. Goldens: `docs/tui-comparison/goldens/panel-title-80.txt` and
  `panel-path-48.txt`.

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

### [x] 6. Subagent → clickable navigation row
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
- **Status:** Done. Collapsed rows are one line; `enter` or click opens the
  child session and `space` expands the prompt, nested tool trace, and folded
  report. Reports attach to their dispatch item through `SetReport`; only
  orphan reports keep a `SubAgentReportItem`. Agent identity colors are done
  (DESIGN.md §3.2.4); sidebar row hit-testing and permission attribution
  remain deferred (see `docs/design/DESIGN.md`).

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

Typed `/` commands and the foundational session-screen work are specified in
`docs/design/DESIGN.md` §§5–7. Item 13 below is the same raised
block as DESIGN.md §7.1; item 1 is the panel primitive it reuses.

---

## P0 — Foundational

### [x] 13. Raised message-block primitive
- **Target:** new `internal/ui/chat/block.go` (or extend `panel.go` from
  item 1); styles in `internal/ui/styles/styles.go` (`Messages.Block`).
- **Approach:** port OpenCode's `messages/user.rs` block:
  - full-width `background.raised` fill,
  - heavy left rule only (`BorderStyle::Heavy`, left side), tinted by the
    agent's categorical color; dim to `border.base` while queued/pending,
  - 2-col horizontal padding, 1-line top/bottom padding,
  - optional chip rows (skills, files) and image row above the body,
  - hover **brightens the rule** (DESIGN.md §7.1); click is an optional
    action hook,
  - reuse the panel (item 1) for the shell/edit/write blocks so the raised
    look is consistent everywhere.
- **Acceptance:** a `block` struct renders like OpenCode's user block at any
  width; agent tint and pending-dim behave; unit + golden capture added.
- **Status:** Done. `chat.Block` is shared by user messages and tool panels;
  the user rule uses the parent identity hue, hover brightens it, and pending
  dims it. Agent identity colors live in `internal/ui/styles/identity.go`.
  Hover routing goes through `list.Hoverable` and `Chat.HandleMouseMotion`.
  Chips and image rows remain P1 items (DESIGN.md §7.1).

### [x] 14. Composer + footer parity vs OpenCode v2
- **Target:** `internal/ui/model/composer.go`, `ui.go` (`renderEditorView`,
  `composerFooterRow`), `pills.go`, `mentions.go`, `paste.go`; styles in
  `internal/ui/styles/styles.go` (`Editor.*`).
- **Approach:** compare the whole input surface against OpenCode v2's
  `prompt/editor.rs`, `prompt/metadata.rs`, and the prompt footer, then close
  the gaps in one pass:
  - the frame, paste labels, attachment thumbnails, mention tracking,
    metadata row, queued dock, and cwd:branch footer are implemented; verify
    them together at wide and narrow widths,
  - add footer hover brightening; **true editor-context is deferred** —
    only a mention/attachment label appears, and only when a source exists
    (DESIGN.md §7.2),
  - resolve the placeholder to the decided target in DESIGN.md §7.2
    (`Ask anything "<example>"` / `Run a command "<example>"` in the session
    composer, `Ask anything…` on home); the session composer consumes
    `askExample` / `shellExample` through `clipPlaceholder`, and home uses
    the quiet `Ask anything…` prompt,
  - mention attachments are not restored on undo/redo because the textarea
    has no undo,
  - **generation indicator:** while any subagent is running, the footer must
    keep showing the session is working (for example `N subagents working`
    with the spinner) even after the main agent finishes, instead of falling
    back to `cwd:branch`.
- **Acceptance:** the composer, metadata row, footer, and queued dock match
  OpenCode v2 at wide/narrow widths; the footer reflects main-agent and
  subagent activity; no dead placeholder or mention fields remain.
- **Status:** Done for the DESIGN.md §7.2 scope. The footer treats
  main-agent and subagent activity as one busy state and names running
  subagents; the idle footer appends the first attachment name or
  `N attachments`; the session composer resolves the example placeholders;
  custom commands and MCP prompts warn instead of queueing while the agent
  is busy. Footer hover brightening is intentionally not implemented:
  DESIGN.md gives the footer no action, so a brightness-only affordance
  would imply a click that does not exist. The home placeholder uses
  `Ask anything…`.

---

## P1 — Message views

### [x] 15. Assistant footer line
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

### [x] 19. Compaction transcript rows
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

---

# LLM Retry Logic — OpenCode v2 Parity

Concrete changes derived from comparing Crush's provider retry behavior
(fantasy v0.48.3, `charm.land/fantasy/retry.go`, driven from
`internal/agent/agent.go`) against OpenCode v2 (`anomalyco/opencode`, branch
`2.0`, `packages/opencode/src/session/retry.ts`, `processor.ts`,
`provider/error.ts`, `session/status.ts`).

Crush's deltas today: 4 attempts max (fantasy `DefaultRetryOptions`), 5s initial
delay doubling with no cap, `Retry-After` values ≥60s discarded
(`getRetryDelayInMs`), retryability limited to provider `IsRetryable`,
`net.Error`, and HTTP/2 transport errors, and retries only logged
(`agent.go:1167`) with no user-visible state.

**Locked decisions:** unlimited attempts by default (OpenCode's `Effect.retry`
never stops while the error is retryable); skip the OpenAI 404 workaround
(`provider/error.ts:189`); route both the stream and generate paths through one
decorator.

**Feasibility note:** fantasy exposes only `MaxRetries` and `OnRetry` on
`AgentStreamCall` — initial delay, backoff factor, delay cap, and the header
rule are unreachable, and its backoff doubles without bound. Parity therefore
requires Crush to own the loop; an upstream fantasy change
(`RetryOptions` fields on `AgentStreamCall`) is the rejected alternative.
fantasy's retried unit also covers `processStepStream`, so it re-executes tool
calls on retry — a model-level decorator keeps that property.

---

## P0 — Foundational

### [ ] 21. Own the retry loop with a model decorator
- **Target:** new `internal/agent/retry.go` (`retryModel`), applied outermost in
  the wrap chain at `internal/agent/coordinator.go:1306-1316` (above
  `newRequestGuardModel` and `newRefusalRetryModel`, so timeouts and refusals
  both consume the new budget).
- **Approach:** port OpenCode's `SessionRetry.delay`:
  - `retry-after-ms` → `retry-after` (seconds or HTTP-date; ignore invalid and
    past values) → `min(2s * 2^(attempt-1), 30s)`,
  - clamp header-driven waits at the int32 max (`2147483647`), matching
    `RETRY_MAX_DELAY`,
  - drop the 60s header rejection entirely,
  - every wait selects on `ctx.Done()`; `context.Canceled` /
    `context.DeadlineExceeded` are never retried.
- **Acceptance:** a provider failing with `retry-after: 90` waits 90s where
  today it waits the uncapped backoff; a headerless failure waits
  2s/4s/8s/16s/30s/30s; cancelling mid-wait aborts at once. Unit tests as
  tables.

### [ ] 22. Disable fantasy's inner retry, keep its auth-refresh pass
- **Target:** the three `fantasy.AgentStreamCall` sites —
  `internal/agent/agent.go:1018` (turns), `agent.go:1620` (summarize),
  `agent.go:2041` (title generation). Point `MaxRetries` at 0 from one shared
  helper so all three share it; leave `OnRetry` and `OnAuthRefresh` wired
  (`agent.go:1167`, `agent.go:1178`).
- **Approach:** with `MaxRetries` at 0,
  `RetryWithExponentialBackoffRespectingRetryHeaders` makes one attempt,
  returns the raw error unwrapped, and still calls `OnAuthRefresh` on a 401
  (`retry.go` invokes the hook around the inner pass), so the 401 refresh path
  at `coordinator.go:1915` survives untouched. The decorator must treat 401 and
  `ProviderError.AuthError` as non-retryable so it never double-handles them.
- **Acceptance:** an expired OAuth token still refreshes and retries exactly
  once with a fresh budget; a 401 never enters the decorator's backoff; the
  title generator no longer gets 4 fantasy attempts.

### [ ] 23. Config surface for the policy
- **Target:** `Options` in `internal/config/config.go` (near
  `RequestTimeout:528`), registry keys in `internal/shellconfig/options.go`,
  `docs/config/README.md`, `docs/crushrc/README.md`.
- **Approach:** three keys with OpenCode's defaults, getters following
  `GetRequestTimeout` (`config.go:606`):
  - `retry_max_attempts` — 0 means unlimited (default 0),
  - `retry_initial_delay` — seconds, default 2,
  - `retry_max_delay` — seconds, default 8 (bounds header waits too; Crush
    retries sooner than a provider's Retry-After when it is longer).
- **Acceptance:** `crush schema` still reflects cleanly (`internal/cmd/
  schema_test.go`); `option retry-max-attempts 5` parses via the `option`
  builtin; unset config reproduces OpenCode's 2s/2x/30s/unlimited policy.

### [ ] 24. Error surfacing after unlimited attempts
- **Target:** `internal/agent/retry.go`, `internal/agent/agent.go` terminal
  branches (`agent.go:1352-1400`).
- **Approach:** with `MaxRetries: 0` errors arrive unwrapped, so add a
  Crush-side aggregate error carrying every attempt for logs, while the
  user-visible banner keeps OpenCode's "last error wins" wording. Keep
  existing classifications intact (timeout at `agent.go:1363`, refused at
  `agent.go:1362`, unauthorized at `agent.go:1367`).
- **Acceptance:** `crush run` still exits non-zero with the final provider
  error; no `*fantasy.RetryError` dependency remains in UI code.
  Affected tests: `internal/app/run_output_test.go`,
  `internal/agent/run_complete_test.go`.

---

## P1 — Behavior and surfaces

### [ ] 25. Retryable classification heuristics
- **Target:** `internal/agent/retry.go`.
- **Approach:** keep `IsRetryable()` / `TransientError` / `net.Error` /
  `IsTransportError` as the primary signal (so `ECONNRESET`, Zlib, and
  timeouts stay retryable), then add OpenCode's classifier layer over the
  provider's message, applied only when the primary signal is silent:
  - plain text containing "rate limit", "too many requests", or "rate
    increased too quickly",
  - JSON bodies with `error.type == "too_many_requests"`,
  - JSON `code` containing "exhausted" or "unavailable" → "Provider is
    overloaded"; `error.code` containing "rate_limit" → "Rate Limited",
  - **hard exclusion:** context-overflow errors (messages matching
    `context_length_exceeded`, `prompt too long`, `maximum context length`, or
    a 400/413 with an empty body) are never retried, so attempts are not burned
    on errors that compaction has to handle.
- **Acceptance:** classifier table tests cover every rule above plus negative
  cases (unknown JSON, non-JSON, numeric codes); overflow errors return
  immediately.

### [ ] 26. Retry status in the TUI
- **Target:** `internal/agent/notify`, `pubsub` publisher on the coordinator
  (`coordinator.go:159-165`), `internal/ui/chat/pending.go:54` (turn spinner
  suffix), `internal/ui/chat/assistant.go` (spinner takeover).
- **Approach:** port OpenCode's session status
  (`session/status.ts`, `processor.ts:565`): publish
  `{attempt, message, next}` when a retry is scheduled and clear it on the
  next attempt or on success; the turn spinner swaps its elapsed-time suffix
  for `Retrying (2) · next in 4s`, reverting to elapsed when the attempt
  starts.
- **Acceptance:** the user can see the attempt count and countdown during a
  rate-limit stall; no flicker when the suffix swaps; client/server mode
  carries the status to attached clients.

### [ ] 27. Retry notice in `crush run`
- **Target:** `internal/app` answer/stream printer.
- **Approach:** emit one line per scheduled retry (attempt number, reason,
  wait) to stderr, mirroring the current `slog.Warn` at `agent.go:1168` but
  user-visible in non-interactive mode.
- **Acceptance:** stdout still contains only the model's answer; the retry
  lines never interleave inside a partial reply.

---

## P2 — Validation

### [ ] 28. Regression sweep and interaction review
- **Target:** `internal/agent/request_guard_test.go:335` (asserts
  `fantasy.DefaultRetryOptions().MaxRetries+1` attempts),
  `internal/agent/refusal_retry_test.go:80`, plus `internal/config` option
  tests modeled on `options_request_timeout_test.go`.
- **Approach:** update attempt-count expectations to the new policy and add
  ports of OpenCode's `retry.test.ts` cases: header precedence, invalid and
  past-date fallback, 30s cap when headerless, header waits above 30s honored,
  unlimited attempts by default, cap honored when configured, refusal budget
  still 1 per turn, and zero retries after `ctx` cancel.
- **Acceptance:** `go test ./...` green; new tests cover the table above.
  Also review the request-timeout interaction: with unlimited attempts a dead
  provider now retries indefinitely (~120s per attempt plus 30s wait), so
  document `option retry-max-attempts` as the escape hatch in
  `docs/config/README.md`.

---

## Reference — Retry logic

- OpenCode: `packages/opencode/src/session/retry.ts` (`delay`, `retryable`,
  `policy`), `processor.ts:544-573` (`Effect.retry` over the step stream),
  `session/status.ts` (retry status), `provider/error.ts`
  (`parseAPICallError`, `parseStreamError`), `session/message-v2.ts:951`
  (`fromError`), `test/session/retry.test.ts`.
- Crush today: `internal/agent/agent.go:1018` / `2041` (call shapes),
  `agent.go:1167` (`OnRetry`), `agent.go:1179` (`ModelProvider`),
  `coordinator.go:1306-1316` (model wrap chain), `coordinator.go:1843-1927`
  (auth refresh), `request_guard.go` (timeouts), `refusal_retry.go`
  (content-filter retries).
- fantasy: `retry.go` (`RetryWithExponentialBackoffRespectingRetryHeaders`,
  `DefaultRetryOptions`, `isRetryableError`, `getRetryDelayInMs`),
  `agent.go:999-1030` (step retry scope).
