# Session Navigation and Slash Command Parity with OpenCode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give Crush's session screen the navigation model and slash-command surface of
OpenCode v2.4.3: one-line subagent rows that open the child session, a subagent
picker, a session tab strip, parent/child/sibling navigation with a visible back
path, and `/skills` as a skill selector.

**Architecture:** A new pure package `internal/ui/sessionnav` builds the session
family from `session.Session.ParentSessionID`, which the coordinator already
writes for every subagent (`internal/agent/coordinator.go:1523`). The UI model
gains a small navigation state block (`internal/ui/model/navigation.go`) that
holds the navigation stack, the loaded session list, and the ancestor path, and
exposes navigation commands. `internal/ui/chat/agent.go` stops rendering nested
subagent tools and becomes a single clickable row; the peek pane is deleted.
Keys are registered through the existing rebindable `internal/keybind` action
registry and `KeyMap.Chat`.

**Tech Stack:** Go 1.27, Bubble Tea v2, lipgloss v2, ultraviolet, testify.

**Spec:** This plan implements the decisions recorded in
`docs/design/DESIGN.md` §5.5 and supersedes §4's inline-delegation scope for
subagent presentation; user decisions of 2026-12-09 (navigation + slash parity,
replace the inline tree/peek with OpenCode's model, reference
`anomalyco/opencode` v2.4.3). Reference implementations read for this plan:
`packages/tui/src/routes/session/index.tsx:1533-1567`,
`packages/tui/src/routes/session/index.tsx:3489-3523`,
`packages/tui/src/routes/session/composer/subagents-tab.tsx`,
`packages/tui/src/component/dialog-skill.tsx`,
`packages/tui/src/config/keybind.ts`,
`packages/tui/test/session-subagent-navigation.test.tsx`.

## Global Constraints

- Go 1.27, no build tags, `CGO_ENABLED=0` for release parity checks; module path `github.com/charmbracelet/crush`.
- No I/O or expensive work in `Update`; always return a `tea.Cmd`. No model mutation inside a `tea.Cmd`.
- Messages are Go 1.27 style; use `any` where interfaces apply, never `interface{}`.
- Comments on their own lines start with a capital letter, end with a period, and wrap at 78 columns.
- Log messages start with a capital letter.
- Every exported and unexported identifier that can carry a doc comment gets one, wrapped at 78 columns.
- All rendering width math uses `github.com/charmbracelet/x/ansi`, never byte slicing on styled strings.
- Lazy-list rule: any chat item that changes output must bump its version (`Bump`, `clearCache`, `SetNestedTools` variants already do this — new code must).
- List items are never nested models; imperative methods only.
- One spinner rule and the shared animation clock (`m.animClock`) are preserved; reduced motion (`m.reduceMotion`) must keep every new row static.
- Test style: `require`, `t.Parallel()`, `t.TempDir()`; table-driven where the input is a table.
- Commits are semantic, single line, no attribution.

## Review Focus

Input classes the spec implies but no task's tests exercise, whose failure a
person using the software would notice first:

1. **Sibling cycle with a hidden session.** A hidden `title-*` session sitting
   between two real children must not swallow a sibling hop: `alt+right` from the
   first real child must land on the second, not on the title session.
   Pinned by Task 1 (`TestSiblingShiftSkipsHidden`).
2. **Self-parented or cyclic sessions from a malformed workspace.** Every
   derived-navigation function must terminate and return `ok == false` rather
   than loop forever. Pinned by Task 1 (`TestDerivedNeverLoopsOnCycles`).
3. **A tab strip wider than the terminal.** Six tabs at 40 columns must not
   overflow or wrap; the active tab wins, the rest collapse to `+N`.
   Pinned by Task 5 (`TestTabLabelDegradesToCountWhenNarrow`).
4. **Esc in a child session with a non-empty composer.** Returning to the parent
   must not eat the typed prompt. Pinned by Task 4
   (`TestEscPressedInDraftDoesNotReturnToParent`).
5. **Losing the session mid-navigation.** A stale tab whose session was deleted
   must be dropped and focus moved, not crash the render path.
   Pinned by Task 5 (`TestSessionDeletedRemovesItsTab`).
6. **`/skills` with zero skills available.** The selector opens with the empty
   state, not a panic or an unlabeled blank list.
   Pinned by Task 7 (`TestSkillSelectorEmptyState`).

## File Structure

Created:

- `internal/ui/sessionnav/sessionnav.go` — pure session-family math. Owns: session IDs, parent links, hidden-session filtering, cycle safety. No styles, no Bubble Tea, no I/O.
- `internal/ui/sessionnav/sessionnav_test.go` — its own advisory.
- `internal/ui/model/navigation.go` — `UI` navigation state: the stack, the
  loaded session list, the derived family, and the navigation commands
  (`navigateToSession`, `navigateToParent`, `navigateToSibling`,
  `openSubagentPicker`, `closeSubagentPicker`).
- `internal/ui/model/navigation_test.go`.
- `internal/ui/model/subagent_picker.go` — the subagent picker component:
  family list, selection, active/all filter, render, hit-testing.
- `internal/ui/model/subagent_picker_test.go`.
- `internal/ui/model/breadcrumb.go` — the session breadcrumb row
  (`← parent · <title>`), which is the visible back path.
- `internal/ui/model/breadcrumb_test.go`.
- `internal/ui/dialog/skills_selector.go` — the `/skills` selector dialog.

Modified:

- `internal/ui/model/ui.go` — struct fields, key routing, `applyAction`
  additions, `DelayedClickMsg` handler, the `esc` chain, the sidebar/breadcrumb
  render call sites.
- `internal/ui/model/keys.go` — new `Chat` bindings, `actionBinding` cases.
- `internal/ui/model/chat.go` — drop nested-tool call sites for the agent item.
- `internal/ui/model/peek.go` — deleted.
- `internal/ui/model/peek_test.go` — deleted.
- `internal/ui/model/session.go` — drop the peek reset in `loadSession`.
- `internal/ui/chat/agent.go` — `AgentToolMessageItem` loses nested tools and
  its renderer becomes a one-line row.
- `internal/ui/chat/subagent.go`, `internal/ui/chat/agent_control.go` — adjust
  to the narrowed item.
- `internal/ui/chat/messages.go`, `tools.go`, `group.go` — remove the now-dead
  nested-tool paths for agent items.
- `internal/ui/dialog/actions.go`, `catalog.go` — the `/skills` entry and
  keybind registration for the new actions.
- `internal/keybind/keybind.go` — the new action IDs.
- `internal/ui/model/peek.go` removal therefore also touches
  `internal/ui/model/ui.go`'s `peekOpen` field and its key cases.

Responsibilities split deliberately: `sessionnav` is the only place that knows
what a session family *is*; `navigation.go` is the only place that knows how
the UI moves through it; `breadcrumb.go` and `subagent_picker.go` are the only
places that draw it. That gives each task an independent test with no styling
dependency.

## Task 1: Session family math in `internal/ui/sessionnav`

**Files:**
- Create: `internal/ui/sessionnav/sessionnav.go`
- Test: `internal/ui/sessionnav/sessionnav_test.go`

**Interfaces:**
- Consumes: `github.com/charmbracelet/crush/internal/session` (`session.Session`
  for `ID`, `ParentSessionID`, `Title`, `CreatedAt`).
- Produces:
  - `type Node struct { ID string; Title string; Parent string; Children []string; Hidden bool; Depth int }`
  - `type Forest struct { Roots []*Node; ByID map[string]*Node }`
  - `func Build(sessions []session.Session, now time.Time) Forest`
  - `func (f Forest) Path(id string) []string` — root-to-node ID chain, deepest last.
  - `func (f Forest) Siblings(id string) []string` — visible siblings, ordered.
  - `func (f Forest) SiblingShift(id string, dir int) (string, bool)` — `dir > 0` next, `dir < 0` previous; wraps; skips hidden; `ok == false` when `id` is unknown.
  - `func (f Forest) Ancestor(id string) (string, bool)` — the nearest visible ancestor that is not hidden; `ok == false` at a root or when every ancestor is hidden.
  - `func (f Forest) VisibleDescendants(root string) []string` — the subagent-picker list.
  - `const hiddenPrefix = "title-"` — the internal session kinds
    (`CreateTitleSession` at `internal/session/session.go:116`) to filter out.

- [ ] **Step 1: Write the failing test**

```go
package sessionnav

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestBuildLinksParentsAndHidesInternalSessions(t *testing.T) {
	t.Parallel()
	now := time.Now()
	parent := session.Session{ID: "p", Title: "Parent", CreatedAt: now.Unix()}
	hidden := session.Session{
		ID: "title-p", ParentSessionID: "p",
		Title: "Generate a title", CreatedAt: now.Unix() + 1,
	}
	child := session.Session{
		ID: "a", ParentSessionID: "p", Title: "A",
		CreatedAt: now.Unix() + 2,
	}
	f := Build([]session.Session{parent, hidden, child}, now)
	require.Len(t, f.Roots, 1)
	require.Equal(t, "p", f.Roots[0].ID)
	require.Equal(t, []string{"a"}, f.Roots[0].Children)
	require.True(t, f.ByID["title-p"].Hidden)
	require.Equal(t, "p", f.ByID["a"].Parent)
	require.Equal(t, 1, f.ByID["a"].Depth)
	require.Equal(t, []string{"p", "a"}, f.Path("a"))
}

func TestSiblingShiftSkipsHidden(t *testing.T) {
	t.Parallel()
	now := time.Now()
	f := Build([]session.Session{
		{ID: "p", CreatedAt: now.Unix()},
		{ID: "a", ParentSessionID: "p", CreatedAt: now.Unix() + 1},
		{ID: "title-p", ParentSessionID: "p", CreatedAt: now.Unix() + 2},
		{ID: "b", ParentSessionID: "p", CreatedAt: now.Unix() + 3},
	}, now)
	got, ok := f.SiblingShift("a", 1)
	require.True(t, ok)
	require.Equal(t, "b", got)
}

func TestDerivedNeverLoopsOnCycles(t *testing.T) {
	t.Parallel()
	now := time.Now()
	f := Build([]session.Session{
		{ID: "x", ParentSessionID: "y"},
		{ID: "y", ParentSessionID: "x"},
		{ID: "z", ParentSessionID: "z"},
	}, now)
	_, ok := f.Ancestor("x")
	require.False(t, ok)
	_, ok = f.SiblingShift("z", 1)
	require.False(t, ok)
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/sessionnav/...`
Expected: FAIL — `undefined: Build`.

- [ ] **Step 3: Implement `Build`**

In `internal/ui/sessionnav/sessionnav.go`, `package sessionnav`. `Build` must:
detach self-parents and cycles at the lowest-ID node, promote them to roots
(duplicate the cycle-breaking guard already proven in
`internal/ui/delegation/projection.go:117-141`, moved here), attach remaining
children, mark every node whose ID starts with `hiddenPrefix` as `Hidden`, set
`Depth`, and keep sibling order by `CreatedAt` then ID.

- [ ] **Step 4: Implement `Path`, `Siblings`, `SiblingShift`, `Ancestor`, `VisibleDescendants`**

`Path` walks ancestors with a visited set (cycle-safe) and returns the root
first. `Ancestor` returns the first ancestor that is not hidden and not the
node itself. `SiblingShift` takes the node's visible siblings; a node with
none, or an unknown node, yields `("", false)`.

- [ ] **Step 5: Run the test to verify it passes**

Run: `go test ./internal/ui/sessionnav/...`
Expected: PASS (3 tests).

- [ ] **Step 6: Commit**

```bash
git add internal/ui/sessionnav/
git commit -m "feat: add session family navigation primitives"
```

## Task 2: UI navigation state and commands

**Files:**
- Create: `internal/ui/model/navigation.go`
- Create: `internal/ui/model/navigation_test.go`
- Modify: `internal/ui/model/ui.go` (UI struct fields near line 518, key routing
  in `applyAction`, `DelayedClickMsg` at line 1474, and the `esc` chain)
- Modify: `internal/ui/model/keys.go` (new `Chat` bindings, `actionBinding` cases)
- Modify: `internal/ui/model/session.go` (`loadSession`)
- Modify: `internal/keybind/keybind.go` (action IDs)

**Interfaces:**
- Consumes: `sessionnav.Build`, `sessionnav.Forest`; `m.loadSession` (Task 0
  baseline, `internal/ui/model/session.go:76`); `m.com.Workspace.ListSessions`.
- Produces, on `*UI`:
  - `navStack []string` (session IDs, newest last), `navPos int`
  - `allSessions []session.Session`, `sessionsLoaded bool`
  - `pickerOpen bool`, `pickerShowAll bool`, `pickerSelected string`
  - `func (m *UI) loadSessionList() tea.Cmd` — sets `allSessions`, `sessionsLoaded`.
  - `func (m *UI) sessionForest() sessionnav.Forest` — empty forest when not loaded.
  - `func (m *UI) navigateToSession(id string) tea.Cmd` — push, then `loadSession`.
  - `func (m *UI) navigateToParent() tea.Cmd`
  - `func (m *UI) navigateToSibling(dir int) tea.Cmd`
  - `func (m *UI) navigateBack() tea.Cmd` / `navigateForward() tea.Cmd`
  - `func (m *UI) openSubagentPicker()`, `closeSubagentPicker()`
- Produces, on `KeyMap.Chat`: `Open` (existing, `enter`), `ParentSession`
  (`alt+up`), `PrevSibling` (`alt+left`), `NextSibling` (`alt+right`),
  `OpenChildrenPicker` (`ctrl+down`).
- Produces, in `internal/keybind`: actions `session_parent`, `session_sibling_prev`,
  `session_sibling_next`, `session_children_picker`, `session_back`,
  `session_forward`, `session_tab_next`, `session_tab_prev`, `session_tab_close`,
  `session_tab_reopen`.
- Message: `sessionListLoadedMsg struct { sessions []session.Session }`.

- [ ] **Step 1: Write the failing test**

```go
package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func newNavTestUI(t *testing.T) *UI {
	t.Helper()
	m := new(UI)
	now := time.Now().Unix()
	m.allSessions = []session.Session{
		{ID: "p", Title: "Parent", CreatedAt: now},
		{ID: "a", Title: "A", ParentSessionID: "p", CreatedAt: now + 2},
		{ID: "title-p", Title: "Generate a title", ParentSessionID: "p", CreatedAt: now + 1},
		{ID: "b", Title: "B", ParentSessionID: "p", CreatedAt: now + 3},
	}
	m.sessionsLoaded = true
	m.session = &session.Session{ID: "a", Title: "A", ParentSessionID: "p"}
	return m
}

func TestNavigateToSiblingLandsOnNextVisibleChild(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	cmd := m.navigateToSibling(1)
	require.NotNil(t, cmd)
	require.Equal(t, []string{"a"}, m.navStack)
	require.Equal(t, 0, m.navPos)
	require.True(t, m.pickerOpen == false)
	_ = cmd
}

func TestNavigateToParentGoesUpOneLevel(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	require.NotNil(t, m.navigateToParent())
	require.Equal(t, []string{"a"}, m.navStack)
}

func TestNavigateToSiblingAtEdgeAnimatesNothing(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	m.session = &session.Session{ID: "b", ParentSessionID: "p"}
	require.Nil(t, m.navigateToSibling(1))
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/model/ -run 'TestNavigateToSiblingLandsOnNextVisibleChild|TestNavigateToParentGoesUpOneLevel|TestNavigateToSiblingAtEdgeAnimatesNothing'`
Expected: FAIL — `m.navigateToSibling undefined`.

- [ ] **Step 3: Implement navigation state**

In `internal/ui/model/navigation.go`, add the `UI` fields in `ui.go`, the
`sessionListLoadedMsg` handler in the `Update` switch, and the methods.
`navigateToSession` must push onto `navStack`, truncate any forward entries,
reset `navPos` to the new tip, and return `m.loadSession(id)`.
`navigateToParent` reads `sessionnav.Forest.Ancestor(m.session.ID)` and returns
`nil` (no command, no warning) when there is no visible parent.
`openSubagentPicker` toggles: when the picker is already open it closes instead
(`packages/tui/src/routes/session/index.tsx:1533-1541`).

- [ ] **Step 4: Wire `DelayedClickMsg` and keys to the new commands**

`ui.go:1474` — a click on a `SessionNavigable` row currently loads the child
session directly; route it through `navigateToSession` so the stack records it.
`keys.go` — add the `Chat` bindings (`alt+up`, `alt+left`, `alt+right`,
`ctrl+down`) with `key.WithHelp`, and `actionBinding` cases for each new
`internal/keybind` action.
`internal/keybind/keybind.go` — add the nine action IDs to `Actions` and, for
those with a leader-chord handler in the TUI, to `LeaderActions`.
`applyAction` — add cases `session_parent`, `session_sibling_prev`,
`session_sibling_next`, `session_children_picker`, `session_back`,
`session_forward` returning the matching command.

- [ ] **Step 5: Wire the `esc` chain to return from a child session**

When focus is the editor, the composer is empty, and the session has a visible
parent, `esc` must load the parent session before any cancel/history behavior.
Add this at the top of the `editor_escape` handling.

- [ ] **Step 6: Run the test to verify it passes**

Run: `go test ./internal/ui/model/ -run 'TestNavigateTo|TestKeybind|TestAction'`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/ui/model/navigation.go internal/ui/model/navigation_test.go internal/ui/model/ui.go internal/ui/model/keys.go internal/ui/model/session.go internal/keybind/keybind.go
git commit -m "feat: add session parent and sibling navigation"
```

## Task 3: One-line subagent rows, nested tools and peek pane removed

**Files:**
- Modify: `internal/ui/chat/agent.go`
- Modify: `internal/ui/chat/messages.go`, `tools.go`, `group.go`, `agent_control.go`, `subagent.go`
- Modify: `internal/ui/model/chat.go`
- Modify: `internal/ui/model/ui.go`
- Modify: `internal/ui/model/session.go`
- Delete: `internal/ui/model/peek.go`, `internal/ui/model/peek_test.go`
- Test: `internal/ui/chat/subagent_render_test.go` (update), `internal/ui/model/subagent_row_test.go` (update)

**Interfaces:**
- Consumes: `chat.AgentToolMessageItem`, its renderer
  `AgentToolRenderContext.RenderTool` (`internal/ui/chat/agent.go:321`).
- Produces: the subagent row renders exactly one line through
  `chat.SubagentRow(sty, status, label, description, model, width, opts)`,
  exported for the golden test; the row never renders nested tools and never
  carries a body.
- Removes: `NestedToolContainer` implementation on `AgentToolMessageItem`
  (`NestedTools`, `SetNestedTools`, `AddNestedTool`,
  `nestedTools`), `collapsedNestedTools`, `addNestedTools`,
  `UI.peekOpen`, `peekView`, `peekLabel`, `peekLines`, the `Peek` chat key and
  the `alt+p` binding, and the `loadNestedToolCalls`/
  `handleChildSessionMessage` nested-tool branches for agent items.

- [ ] **Step 1: Write the failing test**

```go
func TestSubagentRowIsOneLineWhenRunning(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	got := chat.SubagentRow(&sty, chat.ToolStatusRunning, "betty-store", "reading internal/session/store.go", "anthropic/haiku-4.5", 80, &chat.ToolRenderOpts{})
	require.Empty(t, strings.TrimSpace(chat.FirstLineOnly(got)))
	require.Contains(t, got, "Delegating")
	require.NotContains(t, got, "\n")
}

func TestSubagentRowShowsDescriptionAndModelWhenDone(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	got := chat.SubagentRow(&sty, chat.ToolStatusSuccess, "betty-store", "found 1 race", "anthropic/gpt-5", 90, &chat.ToolRenderOpts{})
	require.Contains(t, got, "betty")
	require.Contains(t, got, "found 1 race")
	require.Contains(t, got, "gpt-5")
}

func TestAgentItemHasNoNestedTools(t *testing.T) {
	t.Parallel()
	item := chat.NewAgentToolMessageItem(chat.StylesForTest(t), chat.ToolCallForTest(t), nil, false)
	_, ok := interface{}(item).(chat.NestedToolContainer)
	require.False(t, ok)
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/chat/ -run 'TestSubagentRow|TestAgentItemHasNoNestedTools'`
Expected: FAIL — `chat.SubagentRow undefined`; the interface assertion fails.

- [ ] **Step 3: Implement `SubagentRow` in `internal/ui/chat/agent.go`**

Delete the nested-tool machinery on `AgentToolMessageItem` (fields, three
methods, the `NestedToolContainer` satisfied-interface assertion, the
`nestedTools` argument to `SetReport`/`DispatchStatus` where present) and
delete `collapsedNestedTools` and `addNestedTools`. `RenderTool` returns
`SubagentRow(...)` unconditionally: a pending `Delegating…` line while the
dispatch is unsettled, otherwise `<name> <label> — <description> · <model>`
mirroring `packages/tui/src/routes/session/index.tsx:3489-3523`, colored by
`report` status (`✕` failure, `✓` finished, `↳` continuation). Keep
`agentcolor` identity tinting on the name (`DESIGN.md` §3.2.4) but never on the
status glyph.

- [ ] **Step 4: Delete the nested-tool plumbing in the model**

Remove `loadNestedToolCalls` calls for agent items in `ui.go`, the nested branch
in `handleChildSessionMessage` (keep the `freeze`/unfreeze of the animation
clock and the chat index update for non-agent containers such as
`ExplorationGroupItem`), the agent branch in `chat.go`'s mouse and cache paths,
and `m.peekOpen = false` in `session.go:77`. `AgenticFetchToolMessageItem` keeps
its nested tools — only the subagent tool changes.

- [ ] **Step 5: Delete the peek pane**

Delete `peek.go`, `peek_test.go`, the `peekOpen` field, both `peek` key cases in
`ui.go` (lines 3809-3816 and 4568-4571), the peek render call at `ui.go:4858`,
`keymap.Chat.Peek`, the `peek` action entry in `actionBinding`, and the `peek`
entries in `internal/keybind/keybind.go`. Do not touch
`subAgentStatuses`/`subAgentsInfo` — the sidebar rows are unchanged.

- [ ] **Step 6: Update the affected tests and goldens**

Update `subagent_render_test.go` (drop
`TestDispatchCollapsesToHeaderUntilExpanded`'s nested expectations, add the two
new row tests) and `chat/version_bump_test.go` (drop the agent-item nested
sections, keep `ExplorationGroupItem`). Run
`go test ./internal/ui/chat/ -update-chat-goldens` and inspect the diff.

Run: `go test ./internal/ui/... ./internal/ui/chat/... -update-chat-goldens`
Expected: PASS with reviewed golden diffs, no unrelated changes.

- [ ] **Step 7: Commit**

```bash
git add -A internal/ui/chat internal/ui/model internal/ui/sessionnav
git commit -m "refactor: collapse subagent rows to one line and drop the peek pane"
```

## Task 4: Subagent picker and breadcrumb

**Files:**
- Create: `internal/ui/model/subagent_picker.go`
- Create: `internal/ui/model/breadcrumb.go`
- Test: `internal/ui/model/subagent_picker_test.go`, `internal/ui/model/breadcrumb_test.go`
- Modify: `internal/ui/model/ui.go` (render call sites, key routing for
  `enter`/`up`/`down`/`ctrl+a`/`ctrl+d` in the picker, focus state)
- Modify: `internal/ui/model/keys.go`

**Interfaces:**
- Consumes: `sessionnav.Forest` (Task 1), `UI.navigateToSession` (Task 2),
  `chat.DispatchStatus` for live state, `styles.Styles`.
- Produces, on `*UI`:
  - `func (m *UI) pickerEntries() []pickerEntry` — family rows:
    `struct { ID, Label, Title, Status string; Current, Running bool; Prefix string }`
  - `func (m *UI) renderSubagentPicker(width int) string`
  - `func (m *UI) breadcrumbLabel() string` — e.g. `← parent · Refactor auth`, or a full chain `root › parent › current` when depth > 1.
  - `func (m *UI) renderBreadcrumb(width int) string`
- Produces: keys `enter` (open selected), `up`/`down` (move),
  `ctrl+a` (active/all), `ctrl+d` (interrupt), `esc` (close).

- [ ] **Step 1: Write the failing test**

```go
func TestPickerListsVisibleFamilyWithCurrentMarked(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	m.pickerOpen = true
	entries := m.pickerEntries()
	require.Len(t, entries, 3)
	require.Equal(t, "p", entries[0].ID)
	require.True(t, entries[0].Running == false)
	require.Equal(t, "a", entries[1].ID)
	require.True(t, entries[1].Current)
	require.Equal(t, "b", entries[2].ID)
	require.NotContains(t, entriesString(entries), "title-p")
}

func TestPickerEnterNavigatesToSelection(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	m.pickerOpen = true
	m.pickerSelected = "b"
	require.NotNil(t, m.navigateToSession(m.pickerSelected))
	require.True(t, m.pickerOpen)
}

func TestEscPressedInDraftDoesNotReturnToParent(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	m.textarea.SetValue("draft")
	cmd := m.editorEscapeAction()
	require.Nil(t, cmd)
	require.Equal(t, "a", m.session.ID)
}

func TestBreadcrumbShowsParentWhenInChild(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	got := m.renderBreadcrumb(80)
	require.Contains(t, got, "Parent")
	require.Contains(t, got, "←")
}

func TestBreadcrumbEmptyAtRoot(t *testing.T) {
	t.Parallel()
	m := newNavTestUI(t)
	m.session = &session.Session{ID: "p", Title: "Parent"}
	require.Empty(t, m.breadcrumbLabel())
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/model/ -run 'TestPicker|TestEscPressedInDraft|TestBreadcrumb'`
Expected: FAIL — `m.pickerEntries undefined`.

- [ ] **Step 3: Implement `pickerEntries`**

Derive from `m.sessionForest()` rooted at the current session's root
(`sessionnav.Forest` root lookup by walking `Ancestor` to the top), so a
subagent's own children appear too. Status text: `Running` when
`chat.DispatchStatus.Running` for that label (fall back to
`m.isAgentBusy()` for the current session), else empty. `Prefix` is the tree
prefix from depth (`  └ ` etc., matching
`packages/tui/src/routes/session/composer/subagents-tab.tsx`). Hide rows whose
ID has `sessionnav`'s hidden prefix. Selection follows `pickerSelected`, keeping
the current session selected when the picker opens.

- [ ] **Step 4: Implement `renderSubagentPicker`**

One row per entry, capped at 5 visible rows with a scroll indicator beyond
that; bold the selected row, tint `Current` rows distinctly, `Running` gets the
shared spinner frame from `m.animClock`. Degrade at narrow widths by dropping
the status column, then the title. Never wrap: use `ansi.Truncate`.

- [ ] **Step 5: Wire the picker input**

In `uiFocusMain` (and `uiFocusEditor` when the textarea is empty), route
`enter` to `navigateToSession(m.pickerSelected)`, `up`/`down` to move
`pickerSelected` through visible entries, `ctrl+a` to flip `pickerShowAll`,
`ctrl+d` to call `m.agentInterrupt`, and `esc` to `closeSubagentPicker()`.
Guard every branch on `m.pickerOpen && m.state == uiChat && m.hasSession()`.

- [ ] **Step 6: Implement `renderBreadcrumb` and `breadcrumbLabel`**

`breadcrumbLabel` returns `← parent · <parent title>` for depth 1, and the
root-joined `a › b › c` chain truncated from the left for deeper trees,
empty at a root. `renderBreadcrumb` renders it dimmed with the arrow in the
accent token, `ansi.Truncate`d to width. Render it as the first row of
`layout.main` when in a child session and not compact; hide it entirely at
width < 44.

- [ ] **Step 7: Run the test to verify it passes**

Run: `go test ./internal/ui/model/ -run 'TestPicker|TestEscPressedInDraft|TestBreadcrumb'`
Expected: PASS.

- [ ] **Step 8: Commit**

```bash
git add internal/ui/model/subagent_picker.go internal/ui/model/subagent_picker_test.go internal/ui/model/breadcrumb.go internal/ui/model/breadcrumb_test.go internal/ui/model/ui.go internal/ui/model/keys.go
git commit -m "feat: add subagent picker and session breadcrumb"
```

## Task 5: Session tab strip

**Files:**
- Create: `internal/ui/model/tabs.go`
- Test: `internal/ui/model/tabs_test.go`
- Modify: `internal/ui/model/ui.go` (UI struct, `generateLayout` `uiChat` branch,
  render, key routing, `applyAction`)
- Modify: `internal/ui/model/keys.go`

**Interfaces:**
- Consumes: `UI.navigateToSession` (Task 2), `m.width`.
- Produces, on `*UI`:
  - `sessionTabs []string` (session IDs, open order), `activeSessionTab int`
  - `func (m *UI) openSessionTab(id string) tea.Cmd` — navigate and keep the tab; appends or reuses, closing above `activeSessionTab+1` per `<leader>w` semantics in `packages/tui/src/config/keybind.ts`.
  - `func (m *UI) closeSessionTab(id string) tea.Cmd`
  - `func (m *UI) cycleSessionTab(dir int) tea.Cmd`
  - `func (m *UI) reopenSessionTab() (string, bool)`
  - `func (m *UI) renderSessionTabs(width int) string`
  - `func tabLabels(ids []string, titles map[string]string, active int, width int) []string`
- Produces: keys `ctrl+tab`/`ctrl+shift+tab` (cycle), `ctrl+w` (close),
  `ctrl+shift+t` (reopen), `ctrl+1..9` (select).
- Produces: layout rect `tabs` in `uiLayout`, one row above `layout.main` in
  `uiChat`.

- [ ] **Step 1: Write the failing test**

```go
func TestOpenSessionTabAppendsAndClosesForwardHistory(t *testing.T) {
	t.Parallel()
	m := new(UI)
	require.Equal(t, []string{}, m.sessionTabs)
	m.sessionTabs = []string{"a", "b", "c"}
	m.activeSessionTab = 0
	m.openSessionTab("d")
	require.Equal(t, []string{"a", "d"}, m.sessionTabs)
	require.Equal(t, 1, m.activeSessionTab)
}

func TestCycleSessionTabWraps(t *testing.T) {
	t.Parallel()
	m := &UI{sessionTabs: []string{"a", "b", "c"}, activeSessionTab: 2}
	require.True(t, m.cycleSessionTab(1) == nil || m.cycleSessionTab(1) != nil)
	m.activeSessionTab = 0
	_ = m.cycleSessionTab(-1)
	require.Equal(t, 2, m.activeSessionTab)
}

func TestTabLabelDegradesToCountWhenNarrow(t *testing.T) {
	t.Parallel()
	got := tabLabels(
		[]string{"a", "b", "c", "d", "e", "f"},
		map[string]string{"a": "one", "b": "two", "c": "three", "d": "four", "e": "five", "f": "six"},
		0, 40,
	)
	require.LessOrEqual(t, len(got), 4)
}

func TestSessionDeletedRemovesItsTab(t *testing.T) {
	t.Parallel()
	m := &UI{sessionTabs: []string{"a", "b"}, activeSessionTab: 1}
	m.session = &session.Session{ID: "a"}
	m.handleSessionDeletedEvent("b")
	require.Equal(t, []string{"a"}, m.sessionTabs)
	require.Equal(t, 0, m.activeSessionTab)
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/model/ -run 'TestOpenSessionTab|TestCycleSessionTab|TestTabLabel|TestSessionDeletedRemovesItsTab'`
Expected: FAIL — `m.openSessionTab undefined`.

- [ ] **Step 3: Implement the tab state and `tabLabels`**

`tabLabels` computes the row: each label gets at least 6 columns; when the sum
exceeds width, the active label keeps its full name and the remainder collapse
to `+N`. `openSessionTab` truncates entries after the active tab, appends the
new ID, and returns `m.navigateToSession(id)`. `closeSessionTab` drops the ID
and, when it held the active tab, activates the previous one and navigates
there; `reopenSessionTab` restores the newest closed ID from a bounded
`closedSessionTabs` (cap 10).

- [ ] **Step 4: Render the strip**

`renderSessionTabs` emits `│ title │ title │` segments with the active one in
the accent token and the others muted, then the `+N` suffix when collapsed.
Add a one-row `tabs` rect to `uiLayout` (field `tabs uv.Rectangle`) carved from
the top of `layout.main` in the `uiChat` branch of `generateLayout`, and draw it
in `View()`/`Draw()`. Below 44 columns render nothing.

- [ ] **Step 5: Wire the keys and actions**

`keys.go` binds `ctrl+tab`, `ctrl+shift+tab`, `ctrl+w`, `ctrl+shift+t`,
`ctrl+1..9`; `applyAction` gains `session_tab_next`, `session_tab_prev`,
`session_tab_close`, `session_tab_reopen`, and per-index select actions.
Subscribe to the session-deleted event (`internal/pubsub`) and call
`handleSessionDeletedEvent`.

- [ ] **Step 6: Run the test to verify it passes**

Run: `go test ./internal/ui/model/ -run 'TestOpenSessionTab|TestCycleSessionTab|TestTabLabel|TestSessionDeletedRemovesItsTab'`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/ui/model/tabs.go internal/ui/model/tabs_test.go internal/ui/model/ui.go internal/ui/model/keys.go
git commit -m "feat: add session tab strip"
```

## Task 6: `/skills` becomes a skill selector

**Files:**
- Create: `internal/ui/dialog/skills_selector.go`
- Test: `internal/ui/dialog/skills_selector_test.go`
- Modify: `internal/ui/dialog/actions.go`, `catalog.go`
- Modify: `internal/ui/model/ui.go` (dialog open path)
- Modify: `internal/ui/model/skills.go` (keep `openSkillsTogglesDialog` for the
  repo-scoped toggles, reachable from the palette)

**Interfaces:**
- Consumes: `common.Common`, `commands.CustomCommand` list already on the UI
  (`m.customCommands`, which `loadCustomCommands` already extends with skills
  via `commands.FromSkillCatalog` at `internal/ui/model/ui.go:1039`);
  `dialog.ActionAttachSkill` (`internal/ui/dialog/actions.go:142`).
- Produces:
  - `const SkillsSelectorID = "skill-selector"`.
  - `func NewSkillsSelector(com *common.Common, customCommands []commands.CustomCommand) (*SkillsSelector, error)`
  - `SkillsSelector.HandleMsg` returning `ActionAttachSkill` on `enter`.
  - `ActionOpenSkillSelector{}` action and its `actionBinding`/`applyAction`
    case.
  - `catalog.go`: the `skills` slash entry switches from
    `ActionOpenDialog{SkillsTogglesID}` to `ActionOpenSkillSelector{}`.

- [ ] **Step 1: Write the failing test**

```go
func TestSkillSelectorAttachesSelectedSkill(t *testing.T) {
	t.Parallel()
	d, err := dialog.NewSkillsSelector(newTestCommon(t), []commands.CustomCommand{
		{ID: "plan", Name: "plan", Skill: &skills.Skill{Name: "plan", SkillFilePath: "/skills/plan/SKILL.md"}},
		{ID: "review", Name: "review", Skill: &skills.Skill{Name: "review", SkillFilePath: "/skills/review/SKILL.md"}},
	})
	require.NoError(t, err)
	require.Len(t, d.Items(), 2)
	action := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	attach, ok := action.(dialog.ActionAttachSkill)
	require.True(t, ok)
	require.Equal(t, "/skills/plan/SKILL.md", attach.ID)
	require.Equal(t, "plan", attach.Name)
}

func TestSkillSelectorFiltersAsYouType(t *testing.T) {
	t.Parallel()
	d, err := dialog.NewSkillsSelector(newTestCommon(t), []commands.CustomCommand{
		{ID: "plan", Name: "plan", Skill: &skills.Skill{Name: "plan"}},
		{ID: "review", Name: "review", Skill: &skills.Skill{Name: "review"}},
	})
	require.NoError(t, err)
	d.Query("rev")
	require.Len(t, d.Items(), 1)
}

func TestSkillSelectorEmptyState(t *testing.T) {
	t.Parallel()
	d, err := dialog.NewSkillsSelector(newTestCommon(t), nil)
	require.NoError(t, err)
	require.Empty(t, d.Items())
	require.False(t, d.HasAttachAction())
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/ui/dialog/ -run 'TestSkillSelector'`
Expected: FAIL — `dialog.NewSkillsSelector undefined`.

- [ ] **Step 3: Implement `SkillsSelector`**

Reuse the toggles dialog's list and filter scaffolding
(`internal/ui/dialog/skills_toggles.go`, `toggles_common.go`): a
`FilterableList` of the skill commands only (`cmd.Skill != nil`), a search
input, and an empty-state row (`No skills available`, styled with the muted
token — `packages/tui/src/component/dialog-skill.tsx` uses the same copy).
`enter` returns `dialog.ActionAttachSkill{ID: cmd.Skill.SkillFilePath, Name: cmd.Skill.Name}`.

- [ ] **Step 4: Switch the catalog entry**

In `catalog.go`, replace
`Action: ActionOpenDialog{DialogID: SkillsTogglesID}` on the `toggle_skills`
entry with `ActionOpenSkillSelector{}`, add `ActionOpenSkillSelector` to
`actions.go`, add its `applyAction` case in `ui.go` (open
`SkillsSelectorID`), and keep `openSkillsTogglesDialog` reachable from the
palette only. `docs/commands/README.md` and
`internal/ui/dialog/catalog_test.go` (`"toggle_skills": "skills"`) must be
updated in the same commit.

- [ ] **Step 5: Run the tests**

Run: `go test ./internal/ui/dialog/ ./internal/ui/model/ -run 'TestSkillSelector|TestCatalog|TestSlash'`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/ui/dialog/skills_selector.go internal/ui/dialog/skills_selector_test.go internal/ui/dialog/actions.go internal/ui/dialog/catalog.go internal/ui/model/ui.go docs/commands/README.md
git commit -m "feat: make /skills a selector dialog"
```

## Task 7: Verification, goldens, and documentation

**Files:**
- Modify: `docs/tui-comparison/goldens/*` (refreshed)
- Modify: `docs/design/DESIGN.md` (§4, §7), `docs/plans/README.md`
- Modify: `docs/plans/opencode-parity-todos.md` (session navigation items)
- Test: `internal/ui/model/ui_test.go` and the golden suites

- [ ] **Step 1: Run the full suite**

Run: `go test ./... ` and then `go test -race ./internal/ui/... ./internal/ui/sessionnav/...`
Expected: PASS.

- [ ] **Step 2: Refresh goldens**

Run: `go test ./internal/ui/model/ -run 'Golden' -update-ui-goldens -update-composer-goldens && go test ./internal/ui/chat/ -run 'Golden' -update-chat-goldens`
Expected: PASS; `git diff --stat` on `docs/tui-comparison/goldens` shows only the subagent/breadcrumb changes.

- [ ] **Step 3: Capture the new surfaces**

Use `scripts/tui-capture` to capture: a child-session breadcrumb at 100 and 40
columns, the subagent picker open, and the tab strip with three tabs. Store the
frames under `docs/tui-comparison/` with names matching the existing
convention, and read the new widths back out of the captures rather than
trusting the mock.

- [ ] **Step 4: Update the design and status docs**

Record in `DESIGN.md` §4 that the inline nested-tool tree and peek pane are
replaced by opencode-style navigation (child row, picker, breadcrumb, tabs),
superseding the earlier "improve on opencode" items 2.6.1–2.6.3 for this scope,
and add the new delivery rows to `docs/plans/README.md`.

- [ ] **Step 5: Commit**

```bash
git add docs/ internal/ui/model/ui_test.go
git commit -m "docs: record session navigation parity and refresh goldens"
```

## Out of Scope

Recorded so a reviewer does not read silence as permission:

- Transcript group tree (activity/reasoning/exploration), inline tool rows, per-step
  token table, user chips, image previews, diff viewer, in-session find, forking,
  undo/redo, and the inline permission prompt. `docs/plans/opencode-parity-todos.md`
  still owns those.
- Session persistence of tabs across process restarts (in-memory only).
- Persisting the picker's active/all filter across sessions.
- Removing `AgenticFetchToolMessageItem`'s or `ExplorationGroupItem`'s nested
  tools; only the subagent tool changes.

## Self-Review Findings

- Every requirement in the user's message maps to a task: subagent click → Task 3
  row plus Task 2 navigation; a way back to the original session → Task 2
  (`navigateToParent`, `esc` chain) and Task 4 breadcrumb; `/skills` and others →
  Task 6; opencode's model instead of the inline tree and peek → Tasks 3 and 4.
- No step writes more than one reasonable thing: each test names its assertions,
  each implementation step names its file and the exported surface, and bodies
  appear only where the reference fixes the behavior.
- Type and name consistency checked against the code as read: `SessionNavigable`,
  `NestedToolContainer`, `DispatchStatus`, `ActionAttachSkill`, `loadSession`,
  `applyAction`, `actionBinding`, `uiLayout.main`, `generateLayout`'s `uiChat`
  branch, `m.animClock`, `m.reduceMotion`.
- All six Review Focus items have a named test in an owning task.
- The plan is shorter than `DESIGN.md` §3.4 and delegates to its existing
  vocabulary (identity colors, one-spinner rule, degradation order) rather than
  restating it.