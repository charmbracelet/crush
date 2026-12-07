# Crush UI Redesign: Home, Session, and Multi-Model Delegation

Status: Authoritative design document. Sections 1–3 are the design; sections
4–8 record what shipped and what remains; section 9 indexes the other docs.
This file is the single source of truth for UI design decisions, phase names,
and status meaning. Other Markdown files are execution records, checklists,
or dated observations and must defer to it.
Audience: product design review, implementation planning, and status review.
Scope: the opening/home screen, the session transcript and composer, and the
UX for multi-model subagent delegation.

Reference fork: `dunecache/crush` (this checkout), 78 commits ahead of
`charmbracelet/crush` upstream at the time of writing.

Reference implementation: local `sst/opencode` clone at `~/opencode`.

---

## 0. Executive summary

Crush already has most of the machinery this design needs: streaming
reasoning, tool-call grouping primitives, background subagents, per-subagent
model and provider overrides, subagent reports, child sessions, and session
level token and cost accounting. What it does not have is a coherent visual
and interaction model that makes delegation legible without turning the
transcript into a dashboard.

This proposal keeps Crush's quiet, enso-flavored home screen, then treats the
session as a **tree of work** rather than a log of messages:

- Thinking streams as one live line, then folds into a single `+ Thoughts` row.
- Consecutive tool calls fold into one activity row that shows the current
  action while running and a count when finished.
- Delegation appears inline as a live tree of subagents: agent, model,
  provider, latest action, elapsed time, and final status.
- The parent stays visible. Subagents can be peeked at or drilled into, and
  every drilled-in view has an explicit way back.
- Color carries identity and state; it is never decorative.

The design deliberately stops short of a multi-pane dashboard. At 80 columns
the transcript remains a single readable column; wide terminals get more
breathing room and room for metadata, not more chrome.

---

## 1. Phase 1: Understanding this fork

### 1.1 Architecture map

| Layer | Location | Notes |
| --- | --- | --- |
| CLI entry | `main.go`, `internal/cmd/root.go` | Cobra wiring into the TUI or one-shot runs. |
| App wiring | `internal/app/app.go` | DB, config, agents, LSP, MCP, events. |
| Root TUI model | `internal/ui/model/ui.go` | Screen state, layout, focus, frame cache, `View`. |
| Session screen | `internal/ui/model/chat.go` | Composes transcript, pills, composer, sidebar. |
| Composer | `internal/ui/model/composer.go` | Input surface, metadata row, footer hints. |
| Home screen | `internal/ui/model/first_screen.go` | Wordmark, context line, prompt, chip, hints. |
| Transcript items | `internal/ui/chat/` | Per-part rendering: assistant, tools, agent, compaction. |
| Assistant rendering | `internal/ui/chat/assistant.go` | Streaming text, reasoning collapse, caches, spinner. |
| Tool rendering | `internal/ui/chat/tools.go`, `tool.go` | Tool headers, bodies, compact mode, grouping hooks. |
| Subagent item | `internal/ui/chat/agent.go` | Dispatch header, nested tools, `DispatchStatus`. |
| Subagent sidebar | `internal/ui/model/subagents.go` | Derives statuses from transcript, renders rows. |
| Styles | `internal/ui/styles/` | `quickstyle.go` tokens, `themes.go`, `styles.go`. |
| Dialogs | `internal/ui/dialog/` | Commands, models, sessions, permissions, quit. |
| Keymap | `internal/ui/model/keys.go` | All bindings and help text. |
| Agent loop | `internal/agent/` | Coordinator, dispatch, background, reports. |
| Subagent tool | `internal/agent/agent_tool.go` | `subagent` tool, read/write variants. |
| Dispatch tool | `internal/agent/agent_dispatch.go` | `agent_dispatch`, `agent_send`, `agent_stop`. |
| Dispatch status | `internal/agent/agent_dispatch_status.go` | Replay, records, `agent_status`. |
| Message model | `internal/message/content.go` | Parts, `ToolResult`, `Finish`, `SubAgentReport`. |
| Sessions | `internal/session/session.go` | Tokens, cost, child session IDs. |
| Event bus | `internal/pubsub/` | Broker feeding UI updates. |

### 1.2 How events reach the UI

The agent runs on `fantasy` and records messages. The UI subscribes through
the workspace/agent event stream, then maps message parts to transcript items
in `internal/ui/chat/messages.go`. Streaming text and reasoning update the
same `AssistantMessageItem`; tool calls become `ToolMessageItem` or a
specialized item (`AgentToolMessageItem` for delegation).

Two performance properties matter for this redesign:

1. `AssistantMessageItem` keeps stable-prefix caches and a per-section hash
   (`assistant.go:347-448`) so streaming reasoning does not re-render the
   whole transcript.
2. The home screen and frame cache depend on geometry computed in
   `first_screen.go` and `ui.go` (`currentFrameKey`, `storeFrame`). New
   animated rows must not defeat these caches.

### 1.3 Delegation today

Crush already has a real delegation subsystem:

- **Tools**: `subagent` (`internal/agent/agent_tool.go`), plus
  `agent_dispatch`, `agent_send`, and `agent_stop`
  (`internal/agent/agent_dispatch.go:20-24`).
- **Access modes**: read-only and read-write variants
  (`agent_tool.go:37-117`); plan mode forces read-only
  (`agent_tool.go:60-75`).
- **Model and provider overrides**: `AgentDispatchParams.Model`,
  `.Provider`, `.Reasoning` (`agent_dispatch.go:32-42`), resolved and echoed
  in `AgentDispatchResponseMetadata` (`agent_dispatch.go:58-68`).
- **Background dispatch**: detached runs with reports
  (`runSubAgentMaybeBackground`, `reportDispatchResult`).
- **Reports**: `message.SubAgentReport{Label, Output, Failed, Model}`
  (`internal/message/content.go:220-228`).
- **History replay**: `dispatchHistory` reconstructs the latest dispatch per
  label from the parent transcript
  (`agent_dispatch_status.go:76-180`).
- **Status tool**: `agent_status` lets the parent inspect subagents
  (`agent_dispatch_status.go:14-18`).
- **Cost rollup**: `rollUpDispatchCost` adds child spend to the parent
  (`agent_dispatch.go:457-479`), and `updateParentSessionCost` does the same
  for synchronous children (`coordinator.go:2126-2145`).
- **Child sessions**: IDs derive from `messageID$$toolCallID`
  (`internal/session/session.go:397-410`), and sessions carry
  `PromptTokens`, `CompletionTokens`, `Cost` (`session.go:26-39`).
- **Naming**: subagents get a shuffled first name plus label, e.g.
  `betty-store` (`internal/agent/subagent_name.go`).

Provider and model resolution is catwalk-backed:
`internal/config/provider.go` loads provider catalogs
(`Providers`, `LoadProviders`), while the workspace resolves the selected
large model and its display metadata (`workspace.AgentModel`,
`selectedLargeModel`, `providerDisplayName`). A dispatch with `model` and
`provider` builds a dedicated task agent through
`buildTaskAgent(..., modelsFn)` and `agent_dispatch_model.go`; the resolved
provider is echoed back in `AgentDispatchResponseMetadata` so a restart
resumes on the same provider.

The UI currently surfaces this through:

- `AgentToolMessageItem` (`internal/ui/chat/agent.go`), which renders a
  dispatch header, nested tool tree, and a `DispatchStatus`.
- `subAgentStatuses()` (`internal/ui/model/subagents.go:42-60`), which scans
  the transcript for dispatch items and renders a sidebar section with a
  spinner, label, and elapsed time.
- `SubAgentReport` items, which render as their own transcript rows
  (`internal/ui/chat/messages.go:841-842`).

So the raw information exists. The gaps are presentation, normalization, and
navigation.

### 1.4 What this fork has already changed

`git rev-list --count upstream/main..HEAD` reports 78 commits and
`git diff --stat upstream/main...HEAD` reports 433 files changed
(+21,015 / -14,292). The changes most relevant to this design:

- `0141c957` remove the persistent header bar.
- `7a19a875` overhaul the chat composer and input surface.
- `a2ed2d0d` collapse assistant reasoning to a one-line header.
- `7a3804f2` show one-line children in expanded exploration groups.
- `fa99b120` move long-running foreground shells to the background.
- `9b5eecdb` show agent, speed, and interruption in the assistant footer.
- `2da0a05e` render compaction summaries as transcript rows.
- `08995951` retry LLM requests with OpenCode v2 parity.

The working tree also has in-progress usage work
(`internal/ui/chat/usage.go`, `internal/ui/model/turn_usage.go`) that this
design should treat as the foundation for per-turn token display.

### 1.5 Constraints and pain points

1. **The home screen is already close to the target.** It has a wordmark,
   context line, prompt, chip, and width-aware hints. The redesign should
   refine, not replace, `first_screen.go` and the `FirstScreen` tokens.
2. **Rendering is cache-sensitive.** Spinners bump list caches; new tree rows
   must reuse the shared animation clock instead of adding tickers.
3. **Subagent status is derived by scanning the chat.** `subAgentStatuses()`
   is O(n) per render and couples the sidebar to transcript item shape. A
   normalized event model is better long term.
4. **Progress is inferred from nested tools.** There is no normalized
   "current action and target" event, so the UI must inspect tool calls.
5. **Tokens and cost are not surfaced per subagent.** They live on the child
   session, but the report and tree do not show them.
6. **Permissions are not attributed to a subagent.** The permission dialog
   knows the session, but the tree does not show which child is waiting.
7. **Agent identity color does not exist.** `Tool.AgentName` is one
   `infoMostSubtle` tone (`quickstyle.go:908`).
8. **One-spinner rule is not enforced.** Home, assistant, and subagent rows
   each have clocks. They should share the `internal/ui/anim` clock.
9. **Upstream rebasability.** New behavior should live in new packages with
   minimal edits to upstream files.

### 1.6 Non-goals

- No new dashboard, no persistent multi-pane layout, no graph visualization.
- No change to the agent's delegation semantics in this design.
- No new provider or model support.
- No mouse-first interaction; mouse is a convenience, not a requirement.

---

## 2. Phase 2: What opencode does

Correction to the original brief: in this clone, opencode's TUI is
**TypeScript/Solid on `@opentui`**, not Go/Bubble Tea. The package is
`packages/tui`, and its entry points are `.tsx`/`.ts` files
(`packages/tui/package.json`). The older Go TUI is no longer the reference.

### 2.1 Home and chrome

- Responsive ASCII logo with width and height fallbacks:
  `packages/tui/src/component/logo.tsx:52-77`.
- Home footer hides MCP, plugin, and version affordances by width:
  `packages/tui/src/feature-plugins/home/footer.tsx:7-13`.
- The home surface is assembled from slots rather than a fixed dashboard,
  which keeps it quiet and plugin-extensible
  (`feature-plugins/home/footer.tsx:107-116`).

### 2.2 Transcript grouping and reasoning

- The transcript is projected into a group tree:
  `packages/tui/src/routes/session/grouping/tree.ts:1-53`.
- Group kinds are `activity`, `reasoning`, `exploration`, `instructions`
  (`grouping/session.ts:21-32`).
- Exploration groups cover `read`, `glob`, `grep`, `webfetch`, `websearch`
  (`grouping/session.ts:78-91`).
- Low verbosity wraps runs of tools and thoughts in one activity summary
  (`grouping/session.ts:85-91`).
- Activity summaries count finished work and report the active item
  separately: `activity-summary.ts:54-101`.
- Reasoning collapses to a one-line header with `+`/`-`, duration, and an
  optional title extracted from a bold first line:
  `routes/session/message-parts.tsx:46-107`,
  `context/thinking.ts:6-14`.
- The live reasoning header is `Thinking` with a spinner
  (`message-parts.tsx:171-190`).
- Group rows use `InlineToolRow` with a disclosure icon and a pending label
  (`routes/session/group-view.tsx:133-180`).

### 2.3 Subagents and child sessions

- Subagents are a composer tab, not inline in the transcript:
  `routes/session/composer/subagents-tab.tsx`.
- The tab lists the session family with agent, title, status, running jobs,
  and a tree prefix (`subagents-tab.tsx:17-70`).
- It supports filtering to active subagents, navigating to a child, and
  interrupting one (`subagents-tab.tsx:143-200`).
- Keybindings: `session.child.first` (down), `session.child.next` (right),
  `session.child.previous` (left) (`config/keybind.ts:139-141`), plus
  `session.parent` (`routes/session/index.tsx:1554-1570`).
- A subagent completion notice links to the child session
  (`routes/session/index.tsx:2274-2338`).
- Permissions are a dedicated route component with edit/diff previews
  (`routes/session/permission.tsx`).

### 2.4 Motion and visual tokens

- Spinner and animation primitives: `ui/spinner.ts`, `ui/animation.ts`,
  `ui/one-cell-motion.ts`.
- Semantic text tokens: `theme.text.base`, `text.muted`,
  `text.feedback.{error,warning,info,success}`, plus background, border, and
  diff tokens (`theme/system.ts`, `theme/index.ts`).

### 2.5 Adopt

1. **Group-tree projection.** Adopt the idea of a typed group tree with
   adjacent-run merging. It is a better fit for Crush than ad hoc list
   scanning. Files: `grouping/tree.ts`, `grouping/session.ts`.
2. **Activity summary vocabulary.** Adopt counts like
   `3 commands, 1 edit, 2 thoughts, 4 reads` and the separation of finished
   counts from the active item. File: `activity-summary.ts`.
3. **Reasoning disclosure.** Adopt the single-line header, `+`/`-`,
   duration, and optional title from a bold first line. Files:
   `message-parts.tsx`, `context/thinking.ts`.
4. **Child session navigation.** Adopt `session.parent` and child
   next/previous keys, but make them work from the inline tree as well.
   Files: `config/keybind.ts`, `routes/session/index.tsx`.
5. **Completion notice with child link.** Adopt the compact
   `↳ Agent finished` row that can navigate to the child. File:
   `routes/session/index.tsx:2274-2338`.
6. **Width-aware affordances.** Adopt the practice of hiding metadata by
   width rather than wrapping. Files: `component/logo.tsx`,
   `feature-plugins/home/footer.tsx`.
7. **Semantic feedback tokens.** Adopt the explicit error/warning/info/
   success roles for state. File: `theme/system.ts`.

### 2.6 Improve

1. **Inline the subagent tree.** opencode keeps subagents in a composer tab,
   so the user must leave the transcript to see them. Crush should show the
   tree inline and use the tab/sidebar only as an optional overview.
2. **Put the live action inside the summary.** opencode counts finished work
   and reports the active item separately. Crush should render
   `4 reads, 2 greps · reading internal/auth/token.go` in one line, so the
   user does not have to look in two places.
3. **Peek instead of navigate.** opencode's child navigation replaces the
   session view. Crush should offer a peek pane that keeps the parent visible,
   with drill-in as an explicit second step.
4. **Identity colors.** opencode does not give each subagent a stable color.
   Crush should, and should reuse it in the tree, composer, and permission
   prompt.
5. **Inline permission for subagents.** opencode's permission view is a
   route-level prompt. For a delegated child, Crush should surface the
   request inline under that child so the tree remains visible.
6. **Stateful auto-collapse.** opencode's grouping follows a verbosity mode.
   Crush should auto-collapse on completion, keep errors open, and respect a
   user's manual pin.
7. **Normalized progress.** opencode derives labels from part state. Crush
   should define a normalized `SubagentProgress` so the UI does not scrape
   nested tools.

### 2.7 Invent

1. Live inline subagent tree with per-child model, provider, action, and
   elapsed time.
2. Peek pane without leaving the parent transcript.
3. Per-subagent tokens and cost, rolled up into the parent total.
4. Consistent agent identity colors across tree, composer pill, and
   permission prompts.
5. Smart auto-collapse where errors and permission waits stay open.
6. Readable one-line failures with detail one keypress away.
7. Focus-based expand/collapse with a visible focus marker.
8. Reduced-motion setting and a strict one-spinner-per-active-line rule.
9. Delegation budget summary (`3 agents · 18s · $0.03`) at the parent row.
10. A "delegation map" command that prints the whole tree as text for logs
    and bug reports.

---

## 3. Phase 3: Design specification

### 3.1 Principles (refined)

1. **Silence is the default.** An idle screen shows only what the user needs
   to act. Metadata appears when it changes or when asked for.
2. **One focal point per screen.** Home: the prompt. Session: the latest
   active row. Everything else recedes.
3. **Summarize, then disclose.** Every group has a one-line truth. Detail is
   one keypress away, in place, without losing context.
4. **One spinner per active thing.** A single animated glyph marks the one
   thing that is actually moving. Completed work is still.
5. **Color is identity and state, never decoration.** Agent identity colors
   are stable; state colors are reserved for success, warning, error, and
   waiting.
6. **The transcript is a tree, not a log.** Delegation is a branch, not a
   navigation away from the parent.
7. **Keyboard first.** Every pointer action has a key. Focus is always
   visible and never traps the user.
8. **80 columns is the target.** Wide terminals get whitespace and optional
   metadata, not extra chrome.
9. **Errors are never collapsed.** Failures, permission waits, and
   interruptions stay open until acknowledged.
10. **Motion is meaningful and optional.** Reduced motion freezes spinners
    into static state glyphs and removes the home dock animation.

### 3.2 Visual language

#### 3.2.1 Spacing rhythm

| Unit | Use |
| --- | --- |
| 1 row | Gap between child rows in a tree. |
| 1 row | Gap between a group header and its first child when expanded. |
| 1 row | Gap between the user prompt and the first assistant block. |
| 2 rows | Gap between major turns or between the transcript and composer. |
| 2 cols | Left gutter for transcript content. |
| 2 cols | Tree indent per depth. |
| 1 col | Space between glyph and label; never two. |
| max 76 | Home column width. |
| max 100 | Transcript reading width on wide terminals. |

No decorative borders. The only horizontal rule is the hairline above the
composer, and only when the transcript is scrollable. The only frame is the
input surface, because it carries focus.

#### 3.2.2 Typography

| Style | Use | Never |
| --- | --- | --- |
| Bold | Wordmark, agent names, section labels that must anchor the eye. | Body prose, tool output. |
| Dim / muted | Model, provider, elapsed time, hints, secondary metadata. | Errors. |
| Italic | The system voice: home placeholder, empty states. | Long reasoning bodies (they become hard to read). |
| Regular | User prompts, assistant prose, tool output. | Decorative labels. |
| Strikethrough | Canceled or superseded rows only. | Anything live. |

#### 3.2.3 Semantic color tokens

These map onto the existing `quickstyle` palette. Names are proposed as
stable UI tokens, not theme-specific colors.

| Token | Meaning | Existing analog |
| --- | --- | --- |
| `text.base` | Primary prose | `fgBase` |
| `text.muted` | Metadata, model, elapsed | `fgSubtle` / `fgMostSubtle` |
| `text.subtle` | Hints, separators | `fgMoreSubtle` |
| `accent` | Focus, parent agent identity | `primary` / `accent` |
| `success` | Finished, ready | `success` |
| `warning` | Reasoning, waiting, soft stop | `warning` |
| `error` | Failure | `error` |
| `info` | Tool/subagent neutral identity | `info` |
| `surface` | Input and peek background | `bgLeastVisible` |
| `separator` | Hairline, tree connectors | `separator` |

Rules:

- The status glyph uses the state color.
- The agent name uses the identity color.
- Never use an identity color for an error; the error glyph and message win.
- Dim metadata by one step, not by lowering contrast below readability.

#### 3.2.4 Agent identity colors

A stable six-hue palette, assigned deterministically:

| Agent role | Hue | Notes |
| --- | --- | --- |
| Parent / coder | `accent` | The session owner. |
| explore | azure | Read-only reconnaissance. |
| review | violet | Analysis and critique. |
| tests | jade | Verification. |
| docs | amber | Documentation and writing. |
| shell / script | slate | Command execution. |
| fallback | hash(label) | Any unlisted agent gets a stable hue. |

Assignment:

```
hue = roleHue(agent) if known, else palette[hash(label) % len(palette)]
```

The same subagent keeps its hue for the life of the session, including after
a restart, because the label is stable. If a label is renamed, the hue
follows the resolved label returned by the dispatch result.

The parent row and the composer pill use `accent`. A child's hue appears on
its name only; its status glyph still uses state color. This avoids the
common failure where a green "tests" agent looks successful while running.

#### 3.2.5 Spinner and glyph set

Canonical working spinner: the enso arc already used by the home screen and
subagent rows.

| Frame | Meaning |
| --- | --- |
| `◜` `◝` `◞` `◟` | Working. One frame per active line. |
| `○` | Idle / no model. |
| `◐` | Connecting / starting. |
| `●` | Ready. |
| `✓` | Finished successfully. |
| `✕` | Failed. |
| `!` | Warning, blocked, or needs attention. |
| `◷` | Waiting on permission or input. |
| `■` | Stopped by the user. |
| `+` / `-` | Collapsed / expanded disclosure. |
| `▸` / `▾` | Optional directional disclosure for nested groups. |
| `├` `└` `│` | Tree connectors. |
| `▌` | Streaming text cursor. |
| `→` | Completed tool/activity row. |
| `↳` | Completion notice pointing at a child. |
| `·` | Metadata separator. |

Reduced motion replaces the four frames with `◐` and keeps the state glyph.
The spinner animates only when the row is active; finished rows are static.

### 3.3 Home screen

#### 3.3.1 Composition

Top to bottom:

1. Quiet vertical space.
2. Wordmark `c r u s h`, centered.
3. Context line: working directory, branch, optional dirty marker.
4. Prompt surface, the focal point.
5. One status line: current agent and model.
6. At most two hints.
7. Bottom-anchored footer: working directory on the left, version on the
   right.

Nothing else. No logo art on short terminals, no recent sessions list, no
MCP counts, no tips. Those belong in `ctrl+p` or `ctrl+s`.

#### 3.3.2 80 columns

```
# 80 cols (terminal frame drawn for reference; the frame is not UI)
 0        1         2         3         4         5         6         7
 01234567890123456789012345678901234567890123456789012345678901234567890123456789
 ┌────────────────────────────────────────────────────────────────────────────┐
 │                                                                            │
 │                                                                            │
 │                                  c r u s h                                 │
 │                                                                            │
 │                                                                            │
 │              ┃ Ask anything…                                       ┃       │
 │                                                                            │
 │                Build · claude-sonnet-4.5                                   │
 │                tab agents · ctrl+p commands                                │
 │                                                                            │
 │                                                                            │
 │  ~/code/myproject                                           v0.24.1        │
 └────────────────────────────────────────────────────────────────────────────┘
```

#### 3.3.3 140 columns

```
# 140 cols
 0        1         2         3         4         5         6         7         8         9        10        11        12        13
 012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789
 ┌──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┐
 │                                                                                                                                          │
 │                                                                                                                                          │
 │                                                                c r u s h                                                                 │
 │                                                                                                                                          │
 │                        ┃ Ask anything…                                                                             ┃                     │
 │                                                                                                                                          │
 │                          Build · claude-sonnet-4.5                                                                                       │
 │                          tab agents · ctrl+p commands                                                                                    │
 │                                                                                                                                          │
 │  ~/code/myproject                                                                                                             v0.24.1    │
 └──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

The home column stays at 76 columns at 140. The extra width becomes margin.
This is the main difference from a typical dashboard: wide screens buy calm,
not density.

#### 3.3.4 States

| State | Prompt | Status line | Hints |
| --- | --- | --- | --- |
| No model | `Ask anything…` | `○ no model yet` | `ctrl+l set up` |
| Connecting | `Ask anything…` | `◐ connecting` | none |
| Ready | `Ask anything…` | `● Build · claude-sonnet-4.5` | `tab agents`, `ctrl+p commands` |
| Working | prompt stays | `◜ working · 12s` | `esc interrupt` |
| Narrow | prompt stays | model only | `? help` |

### 3.4 Session screen

#### 3.4.1 Composition

- Transcript occupies the top, with a 2-column gutter.
- The composer is anchored at the bottom.
- The composer has a single hairline above it when the transcript scrolls.
- The input surface is the only framed element: `┃ … ┃`.
- The metadata row under the input shows agent and model.
- The hint row shows at most two contextual actions.
- The sidebar remains optional (`ctrl+b`) and is never required to see
  subagents.

#### 3.4.2 Idle

```
# 80 cols
  Refactor the auth middleware to use the new token store

  + Thoughts · 4.2s
  + 4 reads, 2 greps

  The token store is used in three places. I mapped each call site and
  found no races.

  ✓ Done in 42s · 12.4k tokens · $0.08
  ────────────────────────────────────────────────────────────────
  ┃ █                                                              ┃
    Build · claude-sonnet-4.5          / commands · ? help
```

#### 3.4.3 Streaming text

```
  Refactor the auth middleware to use the new token store

  + Thoughts · 4.2s
  + 4 reads, 2 greps

  The token store is used in three places. I'll start by mapping each
  call site, then check the refresh path for races▌
```

Only the streaming cursor moves. The spinner belongs to the active
assistant turn, not to the text block.

#### 3.4.4 Thinking

While reasoning streams:

```
  Refactor the auth middleware to use the new token store

  ◜ Thinking
    The middleware imports the token store in three places; before
    changing the interface I need to know whether refresh is serialized.
```

When reasoning finishes:

```
  + Thoughts · 4.2s
```

Expanded:

```
  - Thoughts · 4.2s
    The middleware imports the token store in three places; before
    changing the interface I need to know whether refresh is serialized.
    Refresh is guarded by a mutex in store.go, so the call sites are safe.
```

Rules:

- While streaming, show exactly one `◜ Thinking` line and the reasoning body
  in a dim, indented block.
- On completion, collapse to `+ Thoughts · <duration>`.
- If the reasoning ended in an error or the turn failed, keep the last few
  lines visible under the header.
- The title is optional. If the model emits a bold first line, use it as
  `+ Thoughts · Inspecting refresh path · 4.2s`; otherwise just `Thoughts`.
- User toggle pins the block open for the rest of the session.

#### 3.4.5 Tool calls running

```
  Refactor the auth middleware to use the new token store

  + Thoughts · 4.2s
  ◜ 3 reads, 1 grep · reading internal/auth/token.go

  I'll map the call sites before touching the interface.
```

The row is one line: spinner, partial counts, current action. The current
action is always the most specific available target.

#### 3.4.6 Tool calls collapsed

```
  + 4 reads, 2 greps
```

Finished groups are static. No spinner. The `+` is the only affordance.

#### 3.4.7 Tool calls expanded

```
  - 4 reads, 2 greps
    ├ read   internal/auth/token.go          18ms
    ├ read   internal/auth/middleware.go     12ms
    ├ read   internal/auth/refresh.go        11ms
    ├ read   internal/auth/store_test.go      8ms
    ├ grep   "NewTokenStore" internal/        9ms
    └ grep   "Refresh(" internal/auth/        7ms
```

Rules:

- Expanded rows show each call with the tool, target, and duration.
- Failed calls use `✕` and the error color, and force the group open.
- Tool output is collapsed under each call; `enter` on a call expands it.
- Counts use singular/plural correctly (`1 read`, `2 reads`).
- Group labels are canonical: `reads`, `greps`, `fetches`, `edits`,
  `commands`, `thoughts`.

#### 3.4.8 One subagent running

```
  Refactor the auth middleware to use the new token store

  + Thoughts · 4.2s
  + 4 reads, 2 greps

  The token store is used in three places. I'll map usages and check
  for races in parallel.

  ◜ Delegating to 1 agent                                   6s
    └ ◜ explore   haiku-4.5   reading internal/session/store.go
  ────────────────────────────────────────────────────────────────
  ┃ █                                                              ┃
    Build · claude-sonnet-4.5   ctrl+x ↓ enter subagent · esc interrupt
```

#### 3.4.9 Three parallel subagents on different providers

```
  Refactor the auth middleware to use the new token store

  + Thoughts · 4.2s
  + 4 reads, 2 greps

  The token store is used in three places. I'll map usages and check
  for races in parallel.

  ◜ Delegating to 3 agents                                 18s
    ├ ◜ explore   haiku-4.5   reading internal/session/store.go
    ├ ✓ review    gpt-5       done · found 1 race             12s
    └ ◜ tests     sonnet-4.5  running go test ./internal/auth/...
  ────────────────────────────────────────────────────────────────
  ┃ █                                                              ┃
    Build · claude-sonnet-4.5   ctrl+x ↓ enter subagent · esc interrupt
```

Color key for the mockups above: `explore` azure, `review` violet, `tests`
jade. The model name is dim and always visible while the child is running.
The provider is shown only when it differs from the parent or when the user
focuses the row; otherwise it is implied by the model.

When the provider differs, the quiet form is:

```
    ├ ◜ explore   haiku-4.5 · anthropic   reading store.go
```

#### 3.4.10 Subagent failed

```
  ✕ Delegating to 3 agents · 1 failed                      21s
    ├ ✓ explore   haiku-4.5   done · 3 files                  8s
    ├ ✕ review    gpt-5       failed · context length        12s
    │   context window exceeded at step 4 · ctrl+x ↓ peek
    └ ✓ tests     sonnet-4.5  done · all pass                19s
```

Rules:

- The parent header switches from `◜` to `✕` only if every child failed;
  otherwise it keeps `◜` while any child runs and shows `· 1 failed`.
- The failed child stays open. Its one-line reason is always visible.
- `enter` on the failed child opens the full error and its last output.
- The reason is a human sentence, not a raw Go error. Raw detail is one
  keypress away.
- The failed child keeps its identity hue on the name; the `✕` uses the error
  color.

#### 3.4.11 Subagent waiting on permission

```
  ! Delegating to 2 agents · 1 waiting                      9s
    ├ ◷ explore   haiku-4.5   waiting · run `go test ./...`?
    └ ◜ tests     sonnet-4.5  running go test ./internal/auth/...

  ! Permission · explore (haiku-4.5)
    Run `go test ./...` in ~/code/myproject?
    y allow once · a always · n deny · esc defer
  ────────────────────────────────────────────────────────────────
  ┃ █                                                              ┃
    Build · claude-sonnet-4.5          permission · y/a/n · esc
```

Rules:

- The waiting child uses `◷`, not a spinner. Nothing is moving while it
  waits.
- The permission prompt is inline under the tree, not a modal, so the parent
  stays visible.
- The prompt names the agent and its model, in the agent's identity color.
- `esc` defers the request and returns focus to the composer without denying
  it.
- A permission wait is never auto-collapsed.

#### 3.4.12 Drilled into a subagent

```
  ← parent · Refactor the auth middleware        explore · haiku-4.5
  ────────────────────────────────────────────────────────────────
  betty · explore

  Reading internal/session/store.go
  ...
  ✓ Finished in 8s · 3 files read · 1.2k tokens · $0.004
  ────────────────────────────────────────────────────────────────
  ┃ Ask betty a follow-up…                                         ┃
    esc back · tab parent · ctrl+x ↑ previous
```

Rules:

- The first line is a breadcrumb with an explicit `← parent`.
- The subagent name and role are visible, with its identity color.
- The child transcript uses the same grammar as the parent, recursively.
- The composer targets the child. `esc` returns to the parent.
- `tab parent` jumps to the parent without losing the child's scroll
  position.
- `ctrl+x ↑` and `ctrl+x ↓` move between siblings while drilled in.

#### 3.4.13 Peek pane

```
  Refactor the auth middleware to use the new token store

  ◜ Delegating to 3 agents                                 18s
    ├ ◜ explore   haiku-4.5   reading internal/session/store.go
    ├ ✓ review    gpt-5       done · found 1 race             12s
    └ ◜ tests     sonnet-4.5  running go test ./internal/auth/...

  ┌ peek · explore (haiku-4.5) ────────────────────────────────────┐
  │ reading internal/session/store.go                              │
  │   func (s *Store) Refresh(...) {                               │
  │     s.mu.Lock()                                                │
  │     ...                                                        │
  │   }                                                            │
  │ esc close · enter open full session                            │
  └────────────────────────────────────────────────────────────────┘
```

The peek pane is the one place a light frame is allowed, because it is a
transient surface over the transcript. It opens over the bottom of the
transcript, above the composer. `esc` closes it; `enter` drills in.

#### 3.4.14 Wide terminal (140 columns)

The transcript caps its reading column at 100 and centers it. The extra width
becomes margin. Metadata moves to the right edge of that column rather than
stretching the prose.

Idle:

```
# 140 cols (transcript column = 100, centered; only the content column is shown)
                                    Refactor the auth middleware to use the new token store

                                    + Thoughts · 4.2s
                                    + 4 reads, 2 greps

                                    The token store is used in three places. I mapped each
                                    call site and found no races.

                                    ✓ Done in 42s · 12.4k tokens · $0.08
                                    ───────────────────────────────────────────────────────
                                    ┃ █                                                   ┃
                                      Build · claude-sonnet-4.5            / commands · ? help
```

Delegation:

```
# 140 cols
                                    Refactor the auth middleware to use the new token store

                                    + Thoughts · 4.2s
                                    + 4 reads, 2 greps

                                    The token store is used in three places. I'll map usages
                                    and check for races in parallel.

                                    ◜ Delegating to 3 agents                          18s
                                      ├ ◜ explore   haiku-4.5    reading internal/session/store.go
                                      ├ ✓ review    gpt-5        done · found 1 race      12s
                                      └ ◜ tests     sonnet-4.5   running go test ./internal/auth/...
                                    ───────────────────────────────────────────────────────
                                    ┃ █                                                   ┃
                                      Build · claude-sonnet-4.5   ctrl+x ↓ enter subagent · esc interrupt
```

Drilled in:

```
# 140 cols
                                    ← parent · Refactor the auth middleware
                                      explore · haiku-4.5
                                    ───────────────────────────────────────────────────────
                                    betty · explore

                                    Reading internal/session/store.go
                                    ...
                                    ✓ Finished in 8s · 3 files read · 1.2k tokens · $0.004
                                    ───────────────────────────────────────────────────────
                                    ┃ Ask betty a follow-up…                              ┃
                                      esc back · tab parent · ctrl+x ↑ previous
```

The other session states use the same 100-column reading width. At 140 they
gain whitespace, not extra columns of chrome.

#### 3.4.15 Narrow-terminal degradation

At 60 columns:

```
# 60 cols
  Refactor auth middleware

  + Thoughts
  ◜ 4 reads, 2 greps · reading token.go

  ◜ Delegating to 3 agents                           18s
    ├ ◜ explore   reading store.go
    ├ ✓ review    done · 1 race                      12s
    └ ◜ tests     go test ./internal/auth/...
  ────────────────────────────────────────────────
  ┃ █                                              ┃
    Build · claude-sonnet-4.5       ? help
```

At 40 columns:

```
# 40 cols
  Refactor auth middleware
  + Thoughts
  ◜ 4 reads · reading token.go
  ◜ 3 agents · 18s
   ├ ◜ explore  reading store.go
   ├ ✓ review   done · 1 race
   └ ◜ tests    go test …
  ┃ █                              ┃
   esc back · ? help
```

Degradation order:

1. Drop the provider from child rows.
2. Drop the model from child rows; show it on focus or peek.
3. Drop the elapsed time from children; keep it on the parent.
4. Drop tree connectors for a compact `·` prefix.
5. Shorten targets from the left (`…/store.go`).
6. Drop hints to one.
7. Home drops the context line and all but one hint below 44 columns.

Never degrade:

- The agent name.
- The status glyph.
- The one-line failure reason.
- The permission prompt.
- The back path.

### 3.5 Interaction specification

#### 3.5.1 Focus zones

| Zone | Enter | Visual |
| --- | --- | --- |
| Composer | default on home and after send | input surface border uses `accent`. |
| Transcript | `tab` from composer | focused row gets a 1-column `▍` gutter marker. |
| Tree | `tab` again, or `ctrl+x` | focused child gets `▍` and its metadata expands. |
| Peek | `ctrl+x p` | peek frame gets `accent`. |

Focus never moves without a visible marker. `shift+tab` reverses the cycle.
`esc` from transcript/tree returns to the composer. `esc` from composer while
streaming interrupts; `esc` from composer while drilled in returns to the
parent.

#### 3.5.2 Keybindings

Existing bindings are preserved. New bindings use the `ctrl+x` prefix to
avoid colliding with text editing.

| Key | Context | Action |
| --- | --- | --- |
| `enter` | composer | Send. |
| `shift+enter` / `ctrl+j` | composer | Newline. |
| `tab` | any | Next focus zone. |
| `shift+tab` | any | Previous focus zone, or cycle agent/mode. |
| `esc` | composer, streaming | Interrupt the active turn. |
| `esc` | drilled in | Return to parent. |
| `esc` | peek open | Close peek. |
| `esc` | permission | Defer the request. |
| `up` / `down` | transcript | Scroll. |
| `up` / `down` | tree | Move selection between subagents. |
| `enter` | tree | Drill into selected subagent. |
| `space` | transcript/tree | Toggle expand/collapse of focused block. |
| `ctrl+x p` | tree | Open peek for selected subagent. |
| `ctrl+x enter` | tree | Drill into selected subagent. |
| `ctrl+x ↑` / `ctrl+x ↓` | tree, drilled in | Previous / next sibling. |
| `ctrl+x b` | drilled in | Back to parent. |
| `ctrl+x s` | tree | Stop selected subagent. |
| `ctrl+x m` | tree | Send a message to selected subagent. |
| `ctrl+x a` | tree | Toggle active/all subagents. |
| `y` | permission | Allow once. |
| `a` | permission | Always allow for this agent and tool. |
| `n` | permission | Deny. |
| `?` | any | Help overlay. |
| `ctrl+p` | any | Commands. |
| `ctrl+l` | any | Models. |
| `ctrl+s` | any | Sessions. |
| `ctrl+n` | any | New session. |
| `ctrl+b` | session | Toggle sidebar. |
| `ctrl+d` | session | Toggle details. |

Precedence when multiple contexts match:

1. Permission prompt.
2. Peek pane.
3. Drilled-in session.
4. Tree focus.
5. Composer.
6. Global.

#### 3.5.3 Expand and collapse rules

| Block | Default | While active | On finish | Error |
| --- | --- | --- | --- | --- |
| Thoughts | Collapsed after first finish | Expanded | Collapse to `+ Thoughts` | Stay expanded with last lines. |
| Tool group | Collapsed after first finish | Expanded | Collapse to `+ N reads` | Stay expanded. |
| Subagent child | Row always visible | Row visible with spinner | Row visible with `✓` and elapsed | Row visible with `✕` and reason. |
| Subagent tree | Visible while any child runs | Visible | Collapse to `✓ 3 agents finished` after retention | Stay visible until dismissed. |
| Permission | Always visible | Always visible | Removed | N/A. |
| Peek | Closed | Open until closed | Stays open if user pinned | Stays open. |

Manual toggles pin the block for the rest of the session. A pinned block is
never auto-collapsed. `space` toggles; the marker changes from `+` to `-`.

Auto-collapse triggers:

- Reasoning: when the assistant message finishes.
- Tool group: when a text block or a different group starts, or the turn
  ends.
- Subagent rows: after the existing five-minute retention
  (`subAgentIdleRetention`), or when a new user prompt starts, whichever
  comes first. The parent row remains as a summary.
- Peek: never automatically; it is a user surface.

What never auto-collapses: errors, permission waits, interrupted turns,
pinned blocks, and the currently focused block.

#### 3.5.4 Motion

- One spinner per active line. The parent delegation header does not spin if
  every child is finished.
- A child that is waiting uses `◷`, not a spinner.
- Finished rows are static.
- `reduceMotion` freezes the spinner to `◐` and removes the home dock
  animation. The home arc, connecting chip, busy line, and subagent rows all
  substitute the static half ring.
- No transitions longer than 120ms. The home dock keeps its existing
  three-frame settle.

### 3.6 Event and data model

#### 3.6.1 What the UI needs

Proposed normalized events, independent of transcript shape:

```go
type SubagentStarted struct {
    ID        string    // child session ID
    ParentID  string    // parent session ID
    Agent     string    // "explore", "review", "tests", ...
    Label     string    // stable display label, e.g. "betty-store"
    Model     string    // display model, e.g. "haiku-4.5"
    Provider  string    // provider ID
    Access    string    // "read" or "write"
    StartedAt time.Time
}

type SubagentProgress struct {
    ID     string
    Action string // "reading", "grepping", "running", "thinking"
    Target string // "internal/session/store.go", "go test ./..."
    At     time.Time
}

type SubagentUsage struct {
    ID           string
    InputTokens  int64
    CachedTokens int64
    OutputTokens int64
    CostUSD      float64
    Estimated    bool
}

type SubagentFinished struct {
    ID         string
    Status     SubagentStatus // finished | failed | stopped | interrupted
    Summary    string         // one-line human summary
    Error      string         // full detail, shown on demand
    Usage      SubagentUsage
    FinishedAt time.Time
}

type PermissionRequested struct {
    ID         string
    SubagentID string // empty for the parent
    Tool       string
    Command    string
    Risk       string
}

type PermissionResolved struct {
    ID       string
    Decision string // allow | always | deny | defer
}
```

#### 3.6.2 What exists today

| Proposed | Existing source | Gap |
| --- | --- | --- |
| `SubagentStarted.ID` | `session.CreateAgentToolSessionID(messageID, toolCallID)` (`session.go:397-410`) | Derivable, but not carried on the report or event. |
| `SubagentStarted.Agent` | Dispatch input `access`, tool name, and label (`agent_tool.go`, `agent_dispatch.go`) | Role is not normalized to a display agent name. |
| `SubagentStarted.Label` | `dispatchRecord.Label`, `SubAgentReport.Label` | Present. |
| `SubagentStarted.Model` | `AgentDispatchResponseMetadata.Model`, `.RunModel` (`agent_dispatch.go:58-68`) | Present. |
| `SubagentStarted.Provider` | `AgentDispatchResponseMetadata.Provider` | Present. |
| `SubagentStarted.StartedAt` | `ToolCall.StartedAtMs` (`message/content.go:129-131`) | Present on the call, not on a status event. |
| `SubagentProgress` | Nested tool calls on `AgentToolMessageItem`; `agent_status` | No normalized action/target; UI scrapes transcript. |
| `SubagentUsage` | Child `Session.PromptTokens`, `.CompletionTokens`, `.Cost` (`session.go:26-39`); `Finish` tokens (`message/content.go:149-164`) | Present in session storage; not surfaced per child in the UI. |
| `SubagentFinished.Status` | `SubAgentReport.Failed`, `SubagentState` enum (`agent_dispatch.go:100-110`), stop reasons | Partially present; stopped and interrupted are not distinct in the report. |
| `SubagentFinished.Summary` | `SubAgentReport.Output` | Present, but often the full output rather than a one-line summary. |
| `SubagentFinished.Error` | `SubAgentReport.Output` when `Failed` | Present, but unstructured. |
| `PermissionRequested.SubagentID` | Permission events carry a session ID | Not attributed to a child in the tree. |

#### 3.6.3 Minimal additions

1. Extend `SubAgentReport` with:
   - `Status SubagentState`
   - `DurationMs int64`
   - `InputTokens`, `OutputTokens`, `CachedTokens int64`
   - `CostUSD float64`
   - `Error string`
   - `SessionID string`
2. Add `SessionID` to `AgentDispatchResponseMetadata` so the UI can navigate
   without recomputing it.
3. Add a normalized `SubagentProgress` event or a small method on the
   dispatch item that returns `{Action, Target}` from the latest nested tool.
4. Attribute permission requests to the originating session ID and expose it
   on the prompt.
5. Add a UI-side `agentcolor` helper that maps agent/label to a stable hue.
6. Add a `reduceMotion` check to the spinner and dock paths (the field
   already exists in `ui.go`; ensure all new animation respects it).

All of these are additive and can be implemented behind new types, which
keeps the fork rebasable.

### 3.7 Beyond opencode, ranked

| Rank | Idea | Impact | Effort | Why it wins |
| --- | --- | --- | --- | --- |
| 1 | Inline live subagent tree | High | Medium | The parent transcript answers "what is happening?" without navigation. |
| 2 | Smart auto-collapse (errors stay open) | High | Low | Keeps the transcript short without hiding failures. |
| 3 | Readable one-line failures | High | Low | The most important information is visible without a keypress. |
| 4 | Agent identity colors | Medium | Low | Instant recognition across tree, composer, and permissions. |
| 5 | Per-subagent tokens and cost | Medium | Medium | Makes cheap-model delegation legible and trustworthy. |
| 6 | Peek without leaving | Medium | Medium | Removes the context switch that opencode's child navigation causes. |
| 7 | Focus-based expand/collapse | Medium | Low | Keyboard-first disclosure without mouse dependence. |
| 8 | Reduced motion + one-spinner rule | Medium | Low | Calm, accessible, and cheaper to render. |
| 9 | Delegation budget summary | Low | Low | A single line answers "what did this delegation cost?" |
| 10 | Delegation map command | Low | Low | Useful for logs and bug reports; no UI cost. |

### 3.8 Risks and open questions

1. **Cache invalidation.** The tree must update on progress without
   re-rendering the whole transcript. Proposed: a dedicated tree item with
   its own version and the shared animation clock.
2. **Subagent identity across restart.** Labels are stable in the transcript,
   but a resumed dispatch can rename. Confirm the resolved label is the one
   used for color assignment.
3. **Provider display.** Showing provider for every child is noisy. The
   proposal shows it only when it differs from the parent or on focus. Confirm
   this is enough for the "cross-provider at a glance" requirement.
4. **Permission placement.** Inline prompts are better for context but could
   be missed if the user is scrolled up. Proposed: a persistent `!` badge in
   the composer until resolved.
5. **Cost accuracy.** Estimated usage is already marked in `Finish`. The
   tree should show `~` for estimated cost, not pretend precision.
6. **Wide terminals.** A 100-column reading width may feel narrow at 200
   columns. The proposal keeps the transcript centered with whitespace, which
   is intentional; validate with real users.
7. **opencode parity drift.** opencode is moving quickly. The design borrows
   patterns, not APIs, so it should not chase its implementation.

### 3.9 Review gate

This document was the Phase 3 design gate. Phase 4 has started; the
implemented subset is recorded in section 4. The remaining design decisions
still gate the rest of the tree:

- The inline tree grammar and child-row columns.
- The `ctrl+x` prefix and the focus model.
- The auto-collapse matrix, especially the error and permission exceptions.
- The narrow-terminal degradation order.

---

## 4. Implementation status

Implemented in the current tree:

- **Minimalist subagent row.** `AgentToolMessageItem` collapses to a single
  header line: `Delegating…` while pending, then the status icon, `Subagent`,
  the dispatch label, and the model. Nested tool calls are hidden until the
  row is expanded.
- **Unified dispatch and report surface.** A `SubAgentReport` is folded into
  its dispatch item with `AgentToolMessageItem.SetReport`; reports match by
  `report.SessionID` first, then by label. `SubAgentReportItem` is kept only
  for orphan reports that have no matching dispatch.
- **Expansion.** `space` expands a row to show the prompt, the nested tool
  trace, and the report output.
- **Navigation.** `enter` or a single click on a subagent row loads the child
  session through the `Chat.Open` binding.
- **Report data.** Reports carry status, child session ID, duration,
  input/output/cached token counts, cost, and an error string. Status maps
  `finished` → success, `failed` → error, and `stopped`/`interrupted` →
  canceled.
- **Agent identity colors.** A stable six-hue palette (section 3.2.4) tints
  a subagent's name and the parent's raised block. Known roles map to fixed
  theme colors; any other label hashes into the fallback palette, so the
  same label keeps its hue across restarts.

Deferred:

- **Sidebar row hit-testing.** Clicking a sidebar subagent row does not yet
  navigate to the child session.
- **Permission attribution.** A permission request does not yet name the
  waiting child in the transcript or sidebar.

Still design-only: grouped activity rows, the peek pane, the drilled-in
breadcrumb, the delegation budget summary, and the delegation map command.

---

## 5. Document authority and phase glossary

**This document is the single source of truth for UI design decisions, phase
names, and what "done" means.** Other Markdown files are execution records,
checklists, or dated observations. When they disagree with this document,
this document wins; their own status lines describe progress, not design.

### 5.1 Phase glossary

Three unrelated numbering schemes have been used in this repository. They are
not interchangeable:

| Name | Where | Meaning |
| --- | --- | --- |
| Design Phase 1–3 | This document, sections 1–3 | Understand the fork, compare with opencode, specify the design. |
| Design Phase 4 | `docs/plans/design-phase4.md` | Implementation of the delegation work specified here; its own Steps 0–2. |
| Delivery S0–S5 | Sections 6–7 below | Session-screen P0 delivery phases. |
| H1 | Section 8 below | Home-screen delivery, implementing section 3.3. |

Historical documents use "Phase 0–5" to mean delivery phases S0–S5. Read
them with that translation; do not read them as DESIGN phases.

**P0 / P1 / P2 are not phases.** They are local priority groups inside the
OpenCode parity checklists (`docs/plans/opencode-parity-todos.md`) and ranked
observations in `docs/tui-comparison/README.md`. The same label can mean
different work in those two files; use the linked section of this document
for design intent and the status board for progress.

### 5.2 Delivery S0–S5 at a glance

| Step | Scope | Status |
| --- | --- | --- |
| H1 | Home refinements (section 3.3): footer, status/hint rows, 44-column gate, centered `c r u s h`, resume removal | Implemented |
| S0 | Shared command catalog for the palette and slash | Implemented |
| S1 | `/` at offset 0 opens inline command completion; no-argument dispatch | Implemented |
| S2 | Custom commands, MCP prompts, skills; arguments | Implemented |
| S3 | Raised block primitive with agent tint, pending, hover | Implemented |
| S4 | Composer/footer subagent state, labels, placeholders, queue guard | Implemented |
| S5 | Command mapping, goldens, documentation | Implemented |

### 5.3 Status tracking

`docs/plans/README.md` is the status board: it says **where work stands**.
This document says **what the work is**. A plan file may be superseded by this
document and kept only as a provenance record; see section 9.

## 6. Typed slash commands (delivery S0–S2, implemented)

These are the authoritative behaviors. They supersede the earlier proposals
where those proposals said something different.

### 6.1 One catalog, two surfaces

`internal/ui/dialog/catalog.go` builds one enabled command list. The Ctrl+P
palette and the typed `/` completion both consume it. Enablement is decided
while building, so a command hidden in the palette is also hidden from
completion. Built-ins, custom markdown commands, MCP prompts, and skills all
come from that one catalog; the palette keeps its System/User/MCP tabs.

### 6.2 Trigger and dispatch

- `/` on an **empty session prompt** is typed and opens inline command
  completion. `/` mid-prompt, in bang mode, in the home dock, and after a
  leading space is literal. On the **home screen**, `/` keeps its existing
  behavior and opens the modal palette.
- Ctrl+P always opens the palette, including while the command popup is open.
- Enter or Tab on a no-argument command runs it and clears the prompt. A
  command followed by whitespace is treated as prose and sent as a prompt;
  unknown names also fall through as prompts.
- Slash commands never enter the queue. Their actions go through
  `UI.applyAction` via a top-level `slashActionMsg`, because the action switch
  otherwise only ran with a dialog open. `/exit` uses the palette Quit action.

### 6.3 Dynamic commands and collisions

- Custom commands drop their `user:`/`project:` prefix for the slash name;
  the full ID remains an alias (`/user:deploy`, `/project:ship`).
- MCP prompts use the prompt name with `server:prompt` as an alias. Skills use
  the skill name with the full command ID as an alias.
- Collision precedence is **built-in → project custom → user custom → MCP
  prompt → skill**. Submit resolves to the first match. Shadowed duplicates
  are dropped from the completion popup rather than shown with a source
  label; every entry still exists in the catalog and therefore in the
  palette. This is the authoritative decision.
- Trailing text is split on whitespace and mapped positionally onto declared
  arguments. Missing required values open the arguments dialog prefilled
  with what was parsed. Quote-aware splitting is deferred.

### 6.4 Status

Implemented and verified: palette output byte-identical to the pre-refactor
rendering, full UI test suite green, no golden changes. The PR is tracked on
the status board.

## 7. Session P0 decisions (S3–S4 implemented; S5 planned)

The following decisions resolve contradictions found in older checklists.
They are the design truth for the remaining work.

### 7.1 Raised block (S3, implemented)

Implemented as `chat.Block` in `internal/ui/chat/block.go`, shared by user
messages and tool panels. `UserMessageItem` and `panel` both render through
it. Hover is routed by `Chat.HandleMouseMotion` through `list.Hoverable`.

- Extract the raised user-message chrome into a reusable `chat.Block`:
  capped full width, heavy left rule only, padding `(1, 2)`, one raised
  surface.
- The rule uses the agent categorical color from section 3.2.4, dims to the
  separator while pending, and **brightens on hover**. Older checklist wording
  that says "darken the fill" is superseded.
- Chips and inline image previews are P1 items in the parity checklist (not
  a DESIGN phase), and are not part of S3.
- The queued dock keeps its single-row height; it is not rebuilt on the
  block, so that height is preserved.

### 7.2 Composer and footer (S4, implemented)

Implemented in `composerFooterRow`, `composerSourceLabel`, and
`composerPlaceholder`; the slash guard lives in `UI.applyAction`.

- Busy state is `main agent busy || subagents running`.
- Main busy: keep `esc interrupt`. Subagents only: spinner and
  `N subagents working` (singular `1 subagent working`), no interrupt hint
  unless the main agent is interruptible. Both: interrupt hint plus count.
- A mention/attachment label appears only when there is a source
  (`N attachments` or the first attachment name). **True editor-context is
  deferred**: Crush has no IDE integration. Older checklist wording asking
  for an editor-context file label is superseded.
- Placeholder target is `Ask anything…` on the home screen (section 3.3.4)
  and `Ask anything "<example>"` / `Run a command "<example>"` in the session
  composer. The home screen uses `Ask anything…`.
- Keep the 44-column gate and the existing metadata drop order. A slash
  command that needs an idle agent reports a warning instead of queueing.

### 7.3 Polish (S5, implemented)

Closed the P0 parity work:

- **Command mapping.** Every ported command has its intended slash
  name/alias, and OpenCode-only commands stay absent. `select_reasoning_effort`
  and `toggle_thinking` remain palette-only.
- **`/variants`.** Deferred. Crush exposes reasoning effort as the palette's
  provider-dependent "Reasoning effort" drill-in; a `/variants` alias would
  imply a model-variant picker that does not exist.
- **Quote-aware arguments.** Deferred. Trailing text is split on whitespace
  and mapped positionally (section 6.3).
- **Goldens and docs.** Wide and narrow goldens were refreshed with reviewed
  diffs; `docs/commands/README.md` and the status board match the catalog and
  this document.

## 8. Implementation status and known gaps

In addition to section 4's delegation work, the current tree implements:

- **Home screen (H1).** Centered spaced wordmark in a 76-column measure,
  bottom-anchored footer (working directory left, version right), state-driven
  hint rows, ready status `<Agent> · <model>`, and a context-line gate at 44
  **terminal** columns. The resume line and its probe fields are gone.
- **Typed slash commands (S0–S2).** Section 6 describes the behavior.
- **Raised block (S3).** `chat.Block` is shared by user messages and tool
  panels. The rule carries the parent agent hue, brightens on hover, and
  dims to the separator while pending. Subagent names carry the stable
  identity hue from section 3.2.4.
- **Composer and footer (S4).** The footer stays in its working state while
  any subagent runs, naming the count with the spinner; the main-agent
  interrupt hint appears only while the main agent is busy. The idle footer
  appends an attachment label only when a source exists. The session
  composer uses the `Ask anything "<example>"` / `Run a command "<example>"`
  placeholders. Prompt-producing slash commands warn instead of queueing
  while the agent is busy.
- **Polish (S5).** The home prompt reads `Ask anything…`; reduced motion
  substitutes the static half ring for the home arc and subagent rows. The
  command mapping is pinned by tests, `/variants` and quote-aware arguments
  are explicitly deferred, and the goldens and command docs match the
  catalog.

Known gaps against this design, all scheduled above:

- Chips and inline image previews, per-step token table, per-tool panels,
  grouped activity rows, peek pane, drilled-in breadcrumb, delegation budget
  summary and map command (parity checklist P1 items / later).

## 9. Document index

| File | Role | Authority |
| --- | --- | --- |
| `docs/design/DESIGN.md` | Design truth, phase glossary, status of design | **Authoritative** |
| `docs/plans/README.md` | Status board: what is implemented, what is planned | Status only |
| `docs/plans/design-phase4.md` | Delegation Phase 4 execution plan | Implements sections 3.2.4, 3.6, 3.7 |
| `docs/plans/opencode-parity-todos.md` | Flat parity checklists | Checklists only; design comes from here |
| `docs/tui-comparison/README.md` | Dated captures and observations | Reference, never status or design |
| `docs/audit/tui.md` | Visual audit findings and artifacts | Reference |
| `docs/commands/README.md` | Developer guide to command plumbing | Being aligned to section 6 |

A document that needs a design decision must link to a section of this file
instead of restating it. A document that needs status must link to
`docs/plans/README.md`.
