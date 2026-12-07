# Session Commands: Phases 0–5 Implementation Plan

> **Design authority:** `docs/design/DESIGN.md` §5–§7. Delivery phases here
> are S0–S5 in that document's glossary; where this record diverges from the
> original proposal, DESIGN.md records the authoritative decision.
>
> Status: Phases 0–2 **implemented** and committed on
> `feat/session-slash-commands`; Phases 3–5 **planned, not implemented**.
>
> Scope: **Phases 0–5** of
> [`session-screen-p0-parity.md`](session-screen-p0-parity.md). Phases 0–2 are
> done: one shared command catalog for the Ctrl+P palette and typed `/`,
> inline command autocomplete, no-argument slash dispatch, and dynamic
> commands (custom commands, MCP prompts, skills) with arguments. Phases 3–5
> are specified below but have no code yet.
>
> Out of scope everywhere: server/RPC changes and `crush run` slash support.
> The wider P1/P2 backlog lives in
> [`opencode-parity-todos.md`](opencode-parity-todos.md); this document only
> covers the P0 session-screen phases.

## 1. Goal

Make the session screen accept typed slash commands with an inline command
popup, driven by the same command catalog that powers the Ctrl+P palette,
without changing palette output.

At the end of this phase:

- `/` at an empty session prompt inserts `/` and opens command completion.
- Typing filters commands by name, alias, title, and description.
- Enter/Tab on a no-argument command runs it and clears the prompt.
- A known command followed by whitespace (for example `/help me`) is treated
  as prose and sent to the model.
- Unknown slash text falls through and is sent as a normal prompt, including
  when the popup is open but has no matches.
- Slash-dispatched commands never enter the prompt queue because they bypass
  `sendMessage`.
- Ctrl+P still opens the palette, including while the command popup is open.
- `/` mid-prompt, in bang mode, after a leading space, or on the home screen
  is literal/palette behavior as before.

## 2. Non-goals

- No slash entries for custom commands, MCP prompts, or skills — **Phase 2
  scope, now implemented** (§11).
- No positional argument mapping or `Prefill` on argument actions — **Phase 2
  scope, now implemented** (§11).
- No raised-block primitive, agent tint, hover, or queued-dock restyle
  (Phase 3/4).
- No composer/footer/subagent changes (Phase 4).
- No new commands that Crush does not already expose in the palette.
- No home/landing slash behavior change: `/` on the home screen keeps its
  current palette-opening behavior. Phase 0–1 is session-screen scope.
- No server, RPC, config, or provider changes.

## 3. Current behavior (verified)

### 3.1 Palette

- `internal/ui/dialog/commands.go` builds system commands in
  `systemCommandGroups()` and custom/MCP commands inline in
  `setCommandItems()`.
- `NewCommands(...)` stores `sessionID`, `hasSession`, `hasQueue`,
  `transparent`, `permMode`, `customCommands`, `mcpPrompts`,
  `dockerMCPAvailable`, and `windowWidth` (set from the draw area).
- `CommandItem` (`commands_item.go`) carries `id`, `title`, `shortcut`,
  `description`, `action`, `aliases`, `value`, `valueWarn`, `drill`.
  `Filter()` returns `title + aliases + description`.
- Existing palette tests (`commands_palette_test.go`, `commands_test.go`,
  `commands_reasoning_test.go`, `breadcrumb_test.go`) assert grouping,
  navigation, toggle values, drill markers, and build paths. They must keep
  passing unchanged.

### 3.2 Slash key and dispatch

- `internal/ui/model/keys.go` binds `Editor.Commands` to `/` with help
  `/ commands`.
- `internal/ui/model/ui.go` matches that binding only when
  `m.textarea.Value() == ""` and calls `m.openCommandsDialog()`.
- Bang mode is not exempted, so `/` can currently open the palette while
  `bangMode` is true and the prompt is empty.
- **Critical:** the `case dialog.Action…` switch is inside
  `handleDialogMsg` (`ui.go`), which runs only when
  `m.dialog.HasDialogs()` is true. `Overlay.Update` returns nil with zero
  dialogs. A raw `dialog.Action` emitted as a `tea.Cmd` therefore falls into
  the top-level `default` and is dropped. Slash dispatch must not rely on
  the palette being open.

### 3.3 Completions

- `internal/ui/completions/completions.go` has one popup used for `@`
  mentions (files, MCP resources, agents, skills).
- `SelectionMsg[T]` returns typed values; `selectCurrent()` switches on the
  concrete value type.
- `Filter()` always uses `applyNamePriorityFilter`, which is file-path-aware.
- `KeyMap.Select` binds `enter`, `tab`, and `ctrl+y`; `Cancel` binds `esc`.
- `UpInsert` binds `ctrl+p`; `DownInsert` binds `ctrl+n`. In mention mode
  these select and insert without closing (`KeepOpen`).
- `CompletionItem.Render` applies fuzzy match indexes computed against
  `Filter()` to the display `Text()`, so a separate filter string would
  misalign highlights.
- The model owns `completionsOpen`, `completionsStartIndex`,
  `completionsQuery`, `completionsPositionStart`, and routes keys to
  `m.completions.Update` before the normal editor switch.
- `composerAutocompleteVisible()` hides the popup on the home screen and when
  the editor is shorter than 14 rows.

### 3.4 Submit

- In the editor key switch, `Editor.SendMessage` resets the textarea and
  mentions, expands pastes, handles `exit`/`quit`, then handles bang mode.
- `sendMessage` (`ui.go`) marks the agent busy and enqueues when
  `turnInFlight(sessionID)`; therefore dispatching an action directly (not
  via `sendMessage`) is never queued.

## 4. Target architecture

### 4.1 Catalog types (`internal/ui/dialog/catalog.go`)

Add a data-only catalog whose entries can reproduce every current palette row.

```go
// Slash is a command's typed-slash identity.
type Slash struct {
    Name      string
    Aliases   []string
    Arguments bool
}

// Command is one catalog entry. It carries display, palette, and slash data;
// it owns no layout or list state.
type Command struct {
    ID          string
    Title       string
    Shortcut    string
    Description string
    Group       string
    Source      CommandType // SystemCommands, UserCommands, MCPPrompts
    Slash       *Slash      // nil means palette-only (Phase 2 adds dynamic)
    Action      Action
    Aliases     []string    // palette filter aliases (keep separate from Slash)
    Value       string
    ValueWarn   bool
    Drill       bool
}

// SystemCommandParams carries the dynamic inputs the palette reads today.
type SystemCommandParams struct {
    SessionID          string
    HasSession         bool
    HasQueue           bool
    Transparent        bool
    PermMode           permission.PermissionMode
    WindowWidth        int
    Config             *config.Config
    DockerMCPAvailable *bool
}

// NewSystemCommandParams fills Config and Docker availability from com.
func NewSystemCommandParams(
    com *common.Common,
    sessionID string,
    hasSession, hasQueue, transparent bool,
    permMode permission.PermissionMode,
    windowWidth int,
) SystemCommandParams

// BuildCatalog returns enabled system, custom, and MCP commands in
// deterministic order: system group order, then custom order, then MCP order.
func BuildCatalog(
    params SystemCommandParams,
    custom []commands.CustomCommand,
    mcp []commands.MCPPrompt,
) []Command

// LookupSlash resolves a name or alias case-insensitively. The first match in
// catalog order wins, which is the collision precedence.
func LookupSlash(cmdList []Command, name string) (Command, bool)

// CommandByID returns the enabled command with the given stable ID.
func CommandByID(cmdList []Command, id string) (Command, bool)
```

`BuildCatalog` evaluates enablement while building, so disabled commands are
absent from both surfaces. `Command.Aliases` stays the palette alias set and
is never derived from `Slash.Aliases`.

Exact dynamic mappings (must match today):

- Custom command: ID `"custom_"+cmd.ID`, title `cmd.Name`, description only
  when `cmd.Skill != nil` (the skill description), action `ActionAttachSkill`
  for skills or `ActionRunCustomCommand` otherwise, `Source: UserCommands`,
  `Slash: nil`.
- MCP prompt: ID `"mcp_"+cmd.ID`, title `cmd.PromptID`, no description,
  action `ActionRunMCPPrompt`, `Source: MCPPrompts`, `Slash: nil`.

`NewSystemCommandParams` sets `Config: com.Config()` and reads
`config.DockerMCPAvailabilityCached()` to fill `DockerMCPAvailable` only when
`known`.

### 4.2 Palette refactor (no visible change)

`internal/ui/dialog/commands.go`:

- Replace the body of `systemCommandGroups()` with a thin grouping of
  `BuildCatalog(params, c.customCommands, c.mcpPrompts)` by `Group`, in the
  existing order: `Session`, `View`, `Agent`, `Project`.
- Replace the user/MCP loop bodies in `setCommandItems()` with a filter of the
  same catalog by `Source`, mapping each `Command` to a `*CommandItem`.
- Add a small `Command.item(t *styles.Styles) *CommandItem` mapper that calls
  `NewCommandItem` and then `WithAliases`, `WithDescription`, `WithDrill`,
  `WithValue` exactly when the current code does.
- Keep `rebuildCommandItems()` behavior (preserve filter and selected ID)
  unchanged.
- `Commands` keeps a `params()` helper that reconstructs
  `SystemCommandParams` from its fields, so width/docker/queue changes still
  rebuild correctly.

Required output invariants:

- IDs, titles, shortcuts, descriptions, aliases, values, warn flags, drill
  markers, group labels, and row order are byte-for-byte identical to today.
- The System/User/MCP tabs filter the same underlying catalog.
- `commands.NewCommandItem` is not changed in a way that alters rendering.

### 4.3 Slash metadata (Phase 1)

System commands in `BuildCatalog` get `Slash` values. Use exactly this set;
do not invent commands outside §8 of the proposal.

| Command ID | Slash name | Slash aliases | Palette aliases today | Enablement |
| --- | --- | --- | --- | --- |
| `new_session` | `new` | `clear` | `clear` | always |
| `switch_session` | `sessions` | `resume`, `continue` | — | always |
| `summarize` | `compact` | `summarize` | `compact`, `summarize` | `hasSession` |
| `quit` | `exit` | `quit`, `q` | `exit` | always |
| `toggle_help` | `help` | — | — | always |
| `toggle_sidebar` | `sidebar` | — | — | `windowWidth >= 120 && hasSession` |
| `switch_theme` | `themes` | — | — | always |
| `select_notifications` | `notifications` | — | — | always |
| `toggle_transparent` | `background` | — | — | always |
| `toggle_mouse` | `mouse` | — | — | always |
| `switch_model` | `models` | — | — | always |
| `file_picker` | `files` | — | — | session + vision model |
| `open_external_editor` | `editor` | — | — | `$EDITOR` set |
| `toggle_yolo` | `yolo` | — | — | always |
| `toggle_sysadmin` | `sysadmin` | — | — | always |
| `toggle_pills` | `queue` | — | — | `hasQueue` |
| `init` | `init` | — | — | always |
| `worktrees` | `worktrees` | `worktree` | `worktree` | always |
| `toggle_mcps` | `mcps` | — | — | `len(cfg.MCP) > 0` |
| `toggle_skills` | `skills` | — | — | skill paths configured |
| `channels` | `channels` | — | — | always |
| `enable_docker_mcp` / `disable_docker_mcp` | `docker-mcp` | — | — | exactly one present: disabled-and-available, or enabled |

All Phase 1 slash entries set `Arguments: false`. Aliases are lower-case and
filter-only (no separate completion row). `reasoning effort`/`thinking` keep
palette-only aliases and get no slash name in this phase.

### 4.4 Command completion mode (`internal/ui/completions`)

Extend the existing popup rather than adding a second one.

```go
type Mode uint

const (
    ModeMention Mode = iota
    ModeCommand
)

type CommandCompletionValue struct {
    ID               string
    Name             string
    Title            string
    Aliases          []string
    Description      string
    AcceptsArguments bool
}

type CommandSelectionMsg struct {
    ID               string
    Name             string
    AcceptsArguments bool
}
```

`Completions` changes:

- Add `mode Mode`; `Mode() Mode` getter.
- Add `OpenCommands(items []CommandCompletionValue)`. It sets
  `mode = ModeCommand`, `open = true`, clears `query`, builds one ordinary
  `CompletionItem` per command with display text `/name` and value the
  `CommandCompletionValue`, then sets `allItems`, `filtered`, the list
  items, focus, width/height, and selects the first item — mirroring
  `SetItemsWithMentions`. No filtered-text constructor is added.
- `Filter(query)` dispatches to `applyCommandFilter` when `mode ==
  ModeCommand`, else the existing `applyNamePriorityFilter`.
- `applyCommandFilter` filters `allItems` directly from each
  `CommandCompletionValue` (`Name`, `Title`, `Aliases`, `Description`)
  without calling `list.SetFilter`; it stable-sorts by tier (exact name/alias,
  name prefix, alias prefix, everything else), assigns `filtered`, calls
  `list.SetItems`, and updates size/selection. Because no fuzzy match is set,
  `Render` draws plain `/name` rows and the highlight-index mismatch cannot
  occur.
- `selectCurrent` returns `CommandSelectionMsg` in command mode using the
  selected item's `CommandCompletionValue`; mention mode is untouched.
- In command mode, `UpInsert`/`DownInsert` return `(nil, false)` (let Ctrl+P
  and the rest of the app handle those keys). In mention mode they keep the
  existing insert-without-closing behavior.
- In command mode, `Select` on an empty `filtered` list returns
  `(nil, false)` so Enter falls through to submit and unknown `/text` can be
  sent to the model.
- `Open` sets `mode = ModeMention`; `Close` resets to `ModeMention`.
- `Render` is unchanged.

### 4.5 Slash trigger and key precedence

Add `internal/ui/model/slash.go`:

```go
// ParseSlashHead splits "/name rest" into (name, rest, true).
// ok is false unless the text starts with '/' at offset 0 and the name is
// non-empty. The name ends at the first whitespace; rest drops the separating
// whitespace but preserves the remainder.
func ParseSlashHead(text string) (name, rest string, ok bool)
```

Trigger:

- Change the existing `Editor.Commands` case condition so it only opens the
  palette on the **home** screen:
  `m.textarea.Value() == "" && m.state != uiChat`. On `uiLanding`/
  `uiOnboarding`, behavior is unchanged.
- In the `uiChat` default edit branch, let `/` flow through the normal
  textarea update (preserving height and history bookkeeping). After the
  update, if **all** of these hold, open command completion:
  - `msg.String() == "/"`,
  - `m.state == uiChat`,
  - `m.homeDock == nil` (not the home→chat dock),
  - `!m.bangMode`,
  - `m.textarea.Value() == "/"`.
- Opening sets `completionsOpen = true`, `completionsQuery = ""`,
  `completionsStartIndex = 0`, and `completionsPositionStart =
  m.completionsPosition()` (after the textarea update), then calls
  `m.completions.OpenCommands(m.commandCompletionValues())`. If the catalog
  has no slash entries, leave the popup closed.
- `commandCompletionValues()` builds the catalog with
  `m.systemCommandParams()`, keeps entries with `Slash != nil`, sorts stably
  by slash name, and maps them to `CommandCompletionValue` (title from
  `Command.Title`).

Typing while the popup is open:

- The existing popup-first key routing already sends Up/Down/Tab/Enter/Esc to
  `completions.Update`. Tab is bound to `Select`, so in command mode Tab
  behaves like Enter for no-argument commands. Document this rather than
  adding a second Tab path.
- After a textarea edit in the default branch, when command mode is open,
  compute the query from the prompt: if the value does not start with `/`,
  close; if it contains any whitespace after the slash, close (space after a
  complete name closes; the text is kept); otherwise
  `completionsQuery = value[1:]` and `m.completions.Filter(query)`.
- Backspacing past the leading `/` closes the popup.
- The existing `CompletionItemsLoadedMsg` handler must only apply mention
  items when `completions.Mode() == ModeMention`, so an in-flight `@` load
  cannot overwrite command rows.

### 4.6 Submit and dispatch

**Action routing.** Extract the `switch msg := action.(type)` body of
`handleDialogMsg` into:

```go
func (m *UI) applyAction(action dialog.Action) tea.Cmd
```

`handleDialogMsg` becomes `action := m.dialog.Update(msg); if action == nil
{ return nil }; return m.applyAction(action)`. Add a top-level message:

```go
type slashActionMsg struct{ action dialog.Action }
```

Handled in `UI.Update` before dialog routing:

```go
case slashActionMsg:
    cmds = append(cmds, m.applyAction(msg.action))
```

Slash dispatch returns `slashActionMsg`, never a raw `dialog.Action`.

**Submit path.** In `Editor.SendMessage`, after the textarea/mention reset,
paste expansion, `exit`/`quit` special case, bang-mode branch, and attachment
reset:

1. Capture `rawValue` before trimming and note whether it begins with
   whitespace (`leadingWS`). Parse the trimmed value with `ParseSlashHead`.
2. Look it up with `dialog.LookupSlash` over the enabled catalog.
3. If `!leadingWS`, found, `!Slash.Arguments`, and there is **no whitespace
   after the name**, clear the editor state and dispatch:
   - clear textarea, mentions, pastes, and attachments (most are already
     reset before parsing; clear any remainder);
   - `m.closeCompletions()`;
   - `m.randomizePlaceholders()` and `m.historyReset()`;
   - return `m.runSlashCommand(cmd)` (a `slashActionMsg` command);
   - do **not** call `sendMessage`, so nothing is queued.
4. If found but there is whitespace after the name, or the command accepts
   arguments, fall through to `m.sendMessage(value, attachments...)` (the
   Phase 2 path will consume arguments).
5. If not found, `m.closeCompletions()` and fall through to `m.sendMessage`.

Selection from the popup (`CommandSelectionMsg` in the completions switch):

- No arguments: close completions, reset textarea/mentions/pastes/
  attachments, then look up the action by `ID` with `dialog.CommandByID` and
  return `m.runSlashCommand(cmd)`. Do not call `sendMessage`.
- `AcceptsArguments` is true (unused in Phase 1): close the popup, set the
  textarea to `/name `, move to end, and keep focus for Phase 2.

`/exit` uses the existing `quit` command action (`tea.QuitMsg{}`), which the
extracted `applyAction` handles. Because `slashActionMsg` is handled at the
top level, `/exit` works even with no dialog open.

### 4.7 Lookup and helpers

`internal/ui/model/slash.go` also holds:

```go
func (m *UI) systemCommandParams() dialog.SystemCommandParams
func (m *UI) commandCompletionValues() []completions.CommandCompletionValue
func (m *UI) runSlashCommand(cmd dialog.Command) tea.Cmd
```

- `systemCommandParams` uses `m.session.ID` when present, `hasSession :=
  m.session != nil`, `hasQueue := m.promptQueue.Shown() > 0`,
  `m.isTransparent`, `m.permModeCached()`, `m.width`, and
  `dialog.NewSystemCommandParams(...)`.
- `runSlashCommand` randomizes placeholders, resets history, and returns
  `func() tea.Msg { return slashActionMsg{action: cmd.Action} }`.

### 4.8 Dependency direction

`model` depends on both `dialog` and `completions`. `completions` must not
import `dialog`; it owns neutral value/message types and receives mapped
values from `model`. `dialog` must not import `completions`. This keeps the
existing graph acyclic.

## 5. Implementation tasks

### T1 — catalog scaffolding

- Add `internal/ui/dialog/catalog.go` with the types, `BuildCatalog`,
  `LookupSlash`, `CommandByID`, `NewSystemCommandParams`, and the
  `Command.item` mapper.
- Move system command definitions from `systemCommandGroups()` into
  `BuildCatalog`, preserving IDs, titles, shortcuts, aliases, values, warn
  flags, drills, groups, and order.
- Add `Slash` metadata per §4.3.
- Move custom/MCP action construction into `BuildCatalog` exactly per §4.1.
- Refactor `commands.go` `systemCommandGroups()` and `setCommandItems()` to
  consume the catalog.
- Acceptance: existing palette tests pass unchanged; a manual palette capture
  is unchanged.

### T2 — catalog tests

- Add `internal/ui/dialog/catalog_test.go` (see §6).
- Acceptance: catalog names, aliases, enablement, lookup order, and item
  fields are covered.

### T3 — command completion mode

- Add `Mode`, `ModeMention`, `ModeCommand`, `CommandCompletionValue` (with
  `Title`), `CommandSelectionMsg`, `OpenCommands`, `Mode()`,
  `applyCommandFilter`, and command-mode `selectCurrent`.
- Gate `UpInsert`/`DownInsert` and empty-list `Select` as described in §4.4.
- Keep mention/file behavior and `Render` unchanged; do not touch
  `item.go`.
- Acceptance: command mode opens `/name` rows, filters by name/title/alias/
  description without highlight mismatch, and selects; mention tests pass.

### T4 — slash parser, lookup, and trigger

- Add `internal/ui/model/slash.go` with `ParseSlashHead`,
  `systemCommandParams`, `commandCompletionValues`, and `runSlashCommand`.
- Restrict the palette-opening `/` branch to non-chat states.
- Add the post-edit `/` trigger with the `homeDock == nil` and `!bangMode`
  guards, plus the post-edit filter/close behavior.
- Guard `CompletionItemsLoadedMsg` on mention mode.
- Acceptance: `/` opens inline completion on the session screen; mid-prompt,
  bang mode, leading space, home dock, and the home screen do not.

### T5 — action routing, submit, and selection dispatch

- Extract `applyAction` from `handleDialogMsg`; add `slashActionMsg` and its
  top-level `Update` case.
- Add slash parsing and lookup to the `Editor.SendMessage` path with the
  leading-whitespace and trailing-whitespace/prose rules.
- Handle `CommandSelectionMsg` in the completions switch for no-argument
  commands and the future argument case.
- Ensure dispatch returns `slashActionMsg` and bypasses `sendMessage`.
- Acceptance: known no-arg commands run; unknown, leading-space, and
  trailing-text input go to the model; `/exit` quits through the existing
  path.

### T6 — model slash tests

- Add `internal/ui/model/slash_test.go`, including a `newSlashTestUI`
  helper (see §6).
- Acceptance: parser, trigger, submit, fall-through, alias, disabled, select,
  non-queue, empty-match, Ctrl+P, and home-dock behavior are covered.

### T7 — formatting and verification

- `gofmt -w` on touched Go files (use `unset LD_PRELOAD` first).
- `unset LD_PRELOAD; go build .`
- `unset LD_PRELOAD; go vet ./internal/ui/...`
- `unset LD_PRELOAD; go test ./internal/ui/dialog ./internal/ui/completions
  ./internal/ui/model -count=1`
- `unset LD_PRELOAD; go test ./internal/ui/... -count=1`
- Acceptance: all green. `task`, `gofumpt`, and `golangci-lint` are not
  installed here; report that separately if needed.

## 6. Test plan

### `internal/ui/dialog/catalog_test.go`

- `TestCatalogSystemSlashNames`: every table entry has the expected `Name`.
- `TestCatalogAliasesResolve`: each slash alias resolves with `LookupSlash`;
  lookups are case-insensitive; palette aliases stay separate.
- `TestCatalogEnablement`: `hasSession`, `hasQueue`, width `< 120`, missing
  `$EDITOR`, and docker availability remove the right commands (both surfaces).
- `TestCatalogLookupOrder`: synthetic catalogs with duplicate slash names
  prove first-in-order wins.
- `TestCatalogItemFieldsPreserved`: a sample of system commands keeps
  shortcut, value, warn, drill, palette aliases, and group.
- `TestCatalogCustomAndMCPEntries`: custom/skill/MCP entries keep the existing
  IDs, titles, actions, and descriptions; they have nil `Slash` in this phase.
- `TestCatalogDockerMCPIsUnambiguous`: only one of enable/disable is present
  in a given state.

### `internal/ui/completions/completions_test.go` (extend)

- `TestCommandModeOpenRows`: `OpenCommands` sets `open`, `ModeCommand`, builds
  `/name` rows, and selects the first.
- `TestCommandModeFilterNameTitleAliasDescription`: each field matches; aliases
  do not create extra rows; no fuzzy highlight indexes are applied.
- `TestCommandModeEmptySelectFallsThrough`: `Select` with zero matches
  returns `(nil, false)`.
- `TestCommandModeIgnoresCtrlP`: `UpInsert`/`DownInsert` return false in
  command mode.
- `TestCommandModeSelectionNoArgs`: `selectCurrent` returns
  `CommandSelectionMsg` with the right ID/name and closes the popup.
- `TestCommandModeSelectionAcceptsArguments`: the flag survives selection.
- `TestCommandModeCloseResetsMode`: reopening mention mode works after a
  command-mode close.
- Existing mention priority/selection/version-bump tests must keep passing.

### `internal/ui/model/slash_test.go`

Add a helper (in this file):

```go
// newSlashTestUI builds a focused uiChat model wired for slash tests:
// keyMap, textarea, completions, attachments, dialog, session, width 140,
// and a testWorkspace with agentReady set.
func newSlashTestUI(t *testing.T, sessionID string) (*UI, *testWorkspace)
```

Base it on the construction in `newBusyUI` but use `testWorkspace` and add
`completions.New(...)` with `common` styles.

- `TestParseSlashHead`: table for `/name`, `/name rest`, multiple spaces,
  quotes preserved, `/`, `/ name`, leading space, and multi-line first-token
  behavior.
- `TestSlashTriggerAtOffsetZero`: `/` on an empty session prompt inserts `/`
  and opens `ModeCommand`.
- `TestSlashTriggerHomeUnchanged`: `/` on the landing screen still opens the
  palette.
- `TestSlashTriggerMidPromptLiteral`: non-empty prompt keeps `/` literal and
  does not open completions.
- `TestSlashTriggerBangModeLiteral`: bang mode never opens command completion.
- `TestSlashTriggerHomeDockLiteral`: with `m.homeDock != nil`, `/` does not
  open command completion.
- `TestSlashSubmitKnownRunsAction`: `/help` with the popup closed emits
  `slashActionMsg` carrying `dialog.ActionToggleHelp`, clears the prompt, and
  does not call the agent.
- `TestSlashAliasRunsAction`: `/summarize` (alias) emits `ActionSummarize`
  with the current session ID.
- `TestSlashSubmitUnknownFallsThrough`: `/does-not-exist` reaches
  `AgentRun` as a prompt (use `testWorkspace.runPrompts`).
- `TestSlashSubmitUnknownWithEmptyPopupFallsThrough`: open the popup, type an
  unmatched query, press Enter; the text is sent as a prompt.
- `TestSlashSubmitTrailingTextFallsThrough`: `/help me` is sent as a prompt,
  not run as `/help`.
- `TestSlashSubmitLeadingSpaceLiteral`: `  /help` is sent as a prompt.
- `TestSlashSubmitDisabledFallsThrough`: `/compact` without a session, or
  `/sidebar` below 120 columns, is sent as a prompt.
- `TestSlashSelectionFromPopup`: open, filter, Enter on `/help` dispatches
  the action and closes the popup.
- `TestSlashCtrlPOpensPalette`: with the command popup open, Ctrl+P is not
  consumed by completions (no command runs) and reaches the palette handler.
- `TestSlashDispatchNotQueued`: seed the busy state
  (`m.agentBusyCache.set(true)`, and `common.StartTurn(sessionID)` if
  available); `/help` appends nothing to `runPrompts` and adds no queued
  prompt. If queue internals are hard to seed, assert the stronger invariant
  that dispatch never appends an `agentRunSubmittedMsg` command.
- `TestSlashSelectionDoesNotAffectMentions`: `@` mention open/select still
  works after command mode is used; an in-flight
  `CompletionItemsLoadedMsg` does not overwrite command rows.

Use `newSlashTestUI` and `tea.KeyPressMsg{Code: ...}`. Execute returned
`tea.Cmd`s in the same style as the existing model tests; `testWorkspace`
records `AgentRun` prompts and exposes `agentBusy`.

## 7. Acceptance criteria

Phase 0–1 is done when:

- [x] `/` at an empty **session** prompt inserts `/` and opens inline command
  completion; `/` mid-prompt, in bang mode, after a leading space, in the home
  dock, or on the home screen does not.
- [x] Ctrl+P still opens the palette, including while the command popup is
  open, and the palette is visually unchanged (verified byte-identical).
- [x] Palette and slash completion are driven by one enabled catalog.
- [x] Typing filters commands by name, alias, title, and description.
- [x] Enter/Tab on a no-argument command runs it and clears the prompt.
- [x] `/help`, `/exit`, `/sessions`, `/new`, `/models`, `/themes`, `/mcps`,
  `/skills`, `/worktrees`, `/compact`, and `/editor` behave like their palette
  equivalents when enabled (all mapped from the shared catalog; `file_picker`
  needs a vision model, `/editor` needs `$EDITOR`).
- [x] `/exit`, `/quit`, and `/q` quit through the existing path.
- [x] Trailing text after a no-argument command is sent as a normal prompt.
- [x] Unknown slash text is sent as a normal prompt, even with an empty
  command popup open.
- [x] Slash commands are never queued.
- [x] Existing mention, paste, queue, subtitle, and palette tests pass.
- [x] `go build`, `go vet`, and the UI test suite pass.

Deviations from the plan, all deliberate:

- Palette row output is byte-identical, checked with a scratch worktree dump
  at widths 60/100/140 plus a filtered pass. It caught one ordering bug
  (`Compact session` had moved ahead of `New session`), now fixed.
- `completions/item.go` is untouched, as planned: command rows are ordinary
  `CompletionItem`s and command filtering sets no fuzzy match, so
  `applyNamePriorityFilter` and its match highlighting are unaffected.
- `Tab` behaves like `Enter` in command mode because `KeyMap.Select` binds
  both; the plan documents this rather than special-casing it.
- `ui_test.go` was not modified: the no-session fall-through case was covered
  by `/sidebar` below 120 columns instead, so `testWorkspace.CreateSession`
  was never needed.

## 8. Risks and mitigations

| Risk | Mitigation |
| --- | --- |
| Palette output drifts during the catalog refactor | `TestCatalogItemFieldsPreserved` plus existing palette tests; compare a manual capture |
| Slash action is dropped when no dialog is open | `applyAction` extraction + top-level `slashActionMsg` case; `/exit` tested |
| Completion mode breaks `@` mentions | Mention mode remains default; command mode only via `OpenCommands`; guard async mention loads; regression tests |
| Filter/display highlight mismatch | Command filtering bypasses fuzzy match indexes; plain `/name` rows |
| Ctrl+P runs a command | `UpInsert`/`DownInsert` return false in command mode; regression test |
| Enter swallowed on zero matches | `Select` returns false when `filtered` is empty; test |
| Tab runs instead of completes | Document Tab == Enter for no-argument commands; Phase 2 adds argument insertion |
| `/help me` unexpectedly runs | Whitespace-after-name rule sends it to the model |
| Leading-space `/` runs | Require offset 0 on the raw value; test |
| Bang mode regression | Explicit `!m.bangMode` guard; test |
| Home screen changes unintentionally | Keep `uiLanding` on the palette path; `homeDock == nil` guard; tests |
| Import cycle | `completions` stays neutral; `model` maps catalog entries |
| Docker availability differs between palette and slash | Same `NewSystemCommandParams` helper; unknown availability omits the row on both surfaces |

## 9. Decisions

1. The catalog lives in `internal/ui/dialog` and reuses `CommandType` as
   `Source`.
2. `BuildCatalog` includes custom/MCP entries (so the palette has one source)
   but gives them nil `Slash` until Phase 2.
3. Slash is opt-in per command via `Slash`; absence means palette-only.
4. The trigger is offset-0 and session-only; home keeps palette behavior and
   the home dock is excluded.
5. Tab is `Select` in the popup, so it runs a no-argument command, matching
   Enter. Argument insertion is deferred to Phase 2.
6. A no-argument command followed by whitespace is prose and goes to the
   model.
7. Slash dispatch goes through `applyAction` via `slashActionMsg`; it does not
   rely on an open dialog and never calls `sendMessage`.
8. Disabled commands are absent from the built catalog, not filtered at
   render time.
9. Aliases are filter-only and resolve on submit; they do not create extra
   rows. Palette aliases and slash aliases are independent fields.
10. No keybinding changes; Ctrl+P remains the palette.
11. Command filtering is manual and does not use fuzzy match indexes, so
    `/name` rendering stays correct.
12. Exactly one docker-MCP command (enable or disable) is present at a time,
    so `docker-mcp` is unambiguous.

## 10. Verification environment and touch list

- Always run `unset LD_PRELOAD;` before `go` commands on this device.
- `task`, `gofumpt`, and `golangci-lint` are unavailable; use `gofmt`,
  `go vet`, and `go build`.
- Do not commit during implementation; leave changes in the working tree.
- Touch only:
  - `internal/ui/dialog/catalog.go` (new)
  - `internal/ui/dialog/catalog_test.go` (new)
  - `internal/ui/dialog/commands.go`
  - `internal/ui/completions/completions.go`
  - `internal/ui/completions/completions_test.go`
  - `internal/ui/model/slash.go` (new)
  - `internal/ui/model/slash_test.go` (new)
  - `internal/ui/model/ui.go`

`internal/ui/completions/item.go` and the golden files must not change. If a
golden changes, stop and explain why.

## 11. Phase 2: dynamic commands and arguments

### 11.1 What it adds

- Custom markdown commands, MCP prompts, and user-invocable skills gain
  `Slash` identities in `BuildCatalog`, so they join `/` completion and
  dispatch through the same `slashActionMsg` path as the built-ins.
- Name derivation (`catalog.go`):
  - Custom commands drop their `user:`/`project:` prefix and normalize the
    leaf to lower-case with `:` and spaces turned into `-`. The full ID
    stays an alias, so `/user:deploy` and `/project:ship` still resolve.
  - MCP prompts use the prompt name, with `server:prompt` as an alias.
  - Skills use the skill name, with the full command ID as an alias.
- Collision precedence is the catalog order: built-in, project custom,
  user custom, MCP prompt, skill. `LookupSlash` resolves to the first match,
  and `commandCompletionValues` drops the shadowed duplicates from the popup,
  so the omitted rows cannot be selected while their winner cannot be. Every
  entry still exists in the catalog, so the palette keeps listing all of them.
- Arguments: `ParseSlashHead` splits the trailing text, `mapSlashArguments`
  maps it positionally onto the command's declared arguments (whitespace
  splits; quoted strings are not honored — documented limitation), and
  unknown trailing tokens are ignored.
- `ActionRunCustomCommand` and `ActionRunMCPPrompt` gained `Prefill
  map[string]string`. Their dispatch in `applyAction` now asks only for the
  **missing required** arguments instead of "no args at all", and
  `Arguments.WithPrefill` seeds the dialog with the parsed values, so
  `/deploy prod` opens the dialog with `ENV=prod` and `TARGET` blank.
- Custom commands with every required value run directly: the parsed values
  are substituted into the command content.
- Skills take no arguments in this phase and dispatch `ActionAttachSkill`.

### 11.2 Deliberate divergences from the proposal

- The proposal has colliding entries remain visible in autocomplete with a
  source label. This popup renders a `/name` row only, so shadowed duplicates
  are dropped instead of shown; submit still resolves by precedence, and the
  palette lists everything.
- The proposal splits arguments "whitespace-separated and positional"; that
  is what shipped. Quote-aware splitting is still a follow-up.
- The `User` palette tab now orders project commands ahead of user ones
  (needed for the same precedence). Skills still come after custom commands,
  as they did when they were appended to the loaded list.

### 11.3 Phase 2 tests

- `dialog/catalog_test.go`: `TestCatalogDynamicSlashNames`,
  `TestCatalogDynamicAliasesResolve`,
  `TestCatalogDynamicCollisionPrecedence`,
  `TestCatalogBuiltinShadowsDynamicCommand`, `TestCatalogSkillSortedLast`,
  `TestCatalogCustomArgumentsFlagTracksDeclaredArgs`.
- `dialog/arguments_test.go`: `TestArgumentsWithPrefillSeedsInputs`.
- `model/slash_test.go`: `TestSlashCustomCommandRuns`,
  `TestSlashCustomCommandAliasResolves`,
  `TestSlashMapsTrailingTextToArguments`,
  `TestSlashMissingArgumentsOpensDialog`, `TestSlashSkillRunsBySkillName`,
  `TestSlashCustomCommandShadowsSkill`,
  `TestSlashMCPPromptArgumentsOpensDialog`,
  `TestSlashMCPPromptPartialArgumentsOpensDialog`.

### 11.4 Phase 2 acceptance

- [x] Custom markdown commands, MCP prompts, and skills are reachable by slash.
- [x] `/user:foo` and `/project:bar` resolve as aliases.
- [x] Trailing text maps onto declared arguments positionally.
- [x] Missing required arguments open the arguments dialog, prefilled.
- [x] A complete argument set runs the command without the dialog.
- [x] Collisions resolve built-in > project > user > MCP > skill.
- [x] Palette output unchanged (verified byte-identical again).

## 12. Rollback

The work is additive and small enough to revert per task:

- T1–T2: revert `catalog.go`, `catalog_test.go`, and the `commands.go`
  refactor; the palette returns to its inline definitions.
- T3: revert `completions` changes; mention mode is unchanged.
- T4–T6: revert `slash.go`, its test, and the `ui.go` trigger/submit/
  `applyAction` edits; the old empty-prompt palette branch and dialog-only
  action switch return.

Phases 0–2 are committed; do not rewrite history without asking. Phases 3–5
below must each be independently revertible.

## 13. Phase 3 — raised block primitive

> Status: **planned, not implemented**.

### 13.1 Goal

Extract the raised user-message chrome into a reusable `chat.Block`, add a
deterministic agent categorical color, and give the block pending dimming and
hover brightening. Wire the user message through it; reuse it in `panel.go`
and, if the height permits, the queued dock.

### 13.2 Current state

- `internal/ui/chat/user.go` renders the raised block privately: heavy left
  rule, `Messages.BlockBlurred/Focused/Pending`, padding `(1, 2)`.
- Styles live in `internal/ui/styles/styles.go` (`Messages.Block*`, built in
  `quickstyle.go`). There is no raised-surface token and no agent color
  helper.
- `internal/ui/chat/panel.go` is a separate panel primitive with a similar
  shape; `internal/ui/model/pills.go` renders the single-row queued dock.

### 13.3 Implementation tasks

- [ ] Add `internal/ui/chat/block.go` with a `Block` carrying `Width`,
      `Body`, `Agent`, `Pending`, `Focused`, `Hover`, and `Background`; it
      fills the capped width, draws only the heavy left rule, pads
      top/bottom 1 and left/right 2, and uses a single raised surface.
- [ ] Add `internal/ui/common/agent_color.go` with
      `AgentColor(sty *styles.Styles, agent string) color.Color`, mapping
      `coder`/`task`/`plan` and configured agents to existing theme tokens
      with a deterministic fallback.
- [ ] Add a `Messages.BlockRaised` token in `styles.go`/`quickstyle.go`;
      keep `BlockBlurred/Focused/Pending` as compatibility aliases.
- [ ] Extract the chrome from `UserMessageItem` into `Block`, preserving
      focus and pending behavior and the current golden output except for
      the intentional agent tint.
- [ ] Reuse the block in `panel.go` where shapes match; leave the queued
      dock's single-row height unchanged (only use the block if height is
      preserved).
- [ ] Hover brightens the rule; pending dims it to the separator color.

Chip rows and inline image previews remain P1 (`opencode-parity-todos.md`
item 18), not part of this phase.

### 13.4 Tests and acceptance

- [ ] `internal/ui/chat/block_test.go`: width/padding, agent tint, pending
      dim, hover change, single-line variant.
- [ ] Update `internal/ui/chat/user_block_test.go` to assert reuse.
- [ ] Regenerate only the intentional goldens; review every diff.
- [ ] The user block is a reusable primitive with agent tint, pending
      dimming, and hover.
- [ ] No regression in focus/pending rendering or dock height.

## 14. Phase 4 — composer, footer, and queue

> Status: **planned, not implemented**.

### 14.1 Goal

Make the composer footer reflect both main-agent and subagent activity, add a
mention/attachment label only when a source exists, remove dead placeholder
fields, and finish the slash queue guard.

### 14.2 Current state

- `composerFooterRow` (`internal/ui/model/composer.go`) uses
  `isAgentBusy()` only; `runningSubAgents()` exists in `subagents.go` but is
  unused there.
- `askExample`, `shellExample`, and `clipPlaceholder` exist in `ui.go`
  without consistent use.
- The queued dock (`pills.go`) still has no warning for an idle-agent-only
  command submitted while busy; Phase 0–2 dispatch already bypasses
  `sendMessage`, so a slash command never enters the queue.

### 14.3 Implementation tasks

- [ ] Busy state is `m.isAgentBusy() || m.runningSubAgents() > 0`.
- [ ] Main agent busy: keep `esc interrupt`. Only subagents running: spinner
      and `N subagents working` (singular `1 subagent working`), with no
      interrupt hint unless the main agent is interruptible. Both running:
      interrupt hint plus the subagent count.
- [ ] Add a mention/attachment label in the footer or metadata row only
      when a source exists (`N attachments`, or the first attachment name).
      True editor-context is deferred: Crush has no IDE integration.
- [ ] Wire `Ask anything "<example>"` / `Run a command "<example>"` or
      delete the unused placeholder fields. No dead fields.
- [ ] Reuse the existing busy guard for slash commands that need an idle
      agent (for example `/compact`) and report a warning instead of
      queueing; optionally add the one-line "cannot be queued" warning.
- [ ] Keep the 44-column gate and the metadata drop order.

### 14.4 Tests and acceptance

- [ ] Footer tests for main-busy, subagents-only, both, and idle at wide and
      narrow widths; update `composer_golden_test.go` and goldens
      intentionally.
- [ ] Placeholder-field tests or removal assertions.
- [ ] Queue-guard tests for slash commands that require an idle agent.
- [ ] Existing `mentions_test.go`, `paste_test.go`, and
      `pending_queue_test.go` continue to pass.
- [ ] The footer shows subagent activity while the main agent is idle.
- [ ] The mention/attachment label appears only with a source.
- [ ] No dead placeholder fields remain.
- [ ] Slash commands are not queued; busy commands warn.

## 15. Phase 5 — polish and documentation

> Status: **planned, not implemented**.

### 15.1 Goal

Close out the P0 parity work: finish the command mapping/deferrals, update
goldens at wide and narrow widths, and align the docs and TODO board.

### 15.2 Implementation tasks

- [ ] Complete the §8 command mapping table in the source proposal:
      confirm every ported command has the intended slash name/alias and
      every deferred command is explicitly absent.
- [ ] Decide the optional `/variants` mapping (reasoning effort) or leave it
      documented as deferred; document the choice.
- [ ] Add quote-aware slash argument splitting, or formally defer it (the
      current positional whitespace split is the documented limitation).
- [ ] Update `docs/tui-comparison/goldens` at wide and narrow widths;
      review each diff rather than bulk-accepting.
- [ ] Update `docs/commands/README.md` if it documents the palette, and
      mark Phases 3–5 done in this document and in `docs/plans/README.md`.
- [ ] Add a pointer from `opencode-parity-todos.md` to the completed P0
      session phases.

### 15.3 Acceptance

- [ ] Every §13 criterion of the source proposal is met or explicitly
      deferred with a reason.
- [ ] Goldens pass at wide and narrow widths; all diffs reviewed.
- [ ] Command docs and the plan board reflect the final state.
- [ ] `go build`, `go vet`, and `go test ./internal/ui/...` are green.
