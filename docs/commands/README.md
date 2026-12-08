# Slash Commands in Chat

This document explains how "`/something`" commands work in the Crush TUI and
where to change things when adding or modifying a command. It is written for
developers, not end users.

> **Design authority:** `docs/design/DESIGN.md` §6. Line numbers here are
> anchors, not contracts: prefer searching for the named symbol when the
> code has moved.

## TL;DR

- `/` on a **non-empty** session prompt is literal. On an empty session
  prompt it is typed and opens inline command completion; Enter or Tab runs a
  no-argument command, and trailing text is mapped to its arguments. Unknown
  names fall through as normal prompts. See `docs/design/DESIGN.md` §6.
- `Editor.Commands` (`/`) still opens the palette on the **home** screen only.
  `ctrl+p` (`KeyMap.Commands`) opens the palette from anywhere.
- The palette is a filterable dialog with three tabs: **System**, **User**
  (custom markdown commands + user-invocable skills), and **MCP** (MCP server
  prompts).
- Selecting an item yields an `Action` value; `UI.applyAction` dispatches it
  for both the palette and typed slash commands. Most actions either open another dialog, mutate UI/app state, or end in
  `UI.sendMessage(content)`.
- To add a built-in command: add a `Command` in `dialog.BuildCatalog` and
  handle its `Action` in `UI.applyAction`.
- To add a user command: drop a `.md` file in a commands directory; no Go code
  changes are needed.

## User-facing behavior

| Input | Result |
| --- | --- |
| `/` on an empty session editor | Types `/` and opens inline command completion (`ui.go` → `openSlashCompletions`) |
| `/` on the home screen | Opens the commands palette (`ui.go` → `openCommandsDialog`) |
| `/name` then Enter (`editor`) | Runs a known no-argument command; unknown names are sent as prompts |
| `ctrl+p` anywhere (including a non-empty editor) | Opens/brings the palette to front |
| `keybind` / `options.tui.keybindings` (crushrc/JSON) | Rebinds TUI keys; `leader <key>` moves an action behind the leader key (default `ctrl+x`, e.g. `keybind models leader m`) |
| Type in the palette | Filters the current tab's items (`list.SetFilter`) |
| `↑`/`↓` (wrapping) | Move selection |
| `enter` / `ctrl+y` | Run the selected command |
| `tab` / `shift+tab` | Cycle System → User → MCP tabs (only shown when the tab has items) |
| A key matching an item's `Shortcut()` | Runs that item directly (e.g. typing `ctrl+n`) |
| `esc` | Closes the palette |

The palette is a `dialog.Dialog` rendered on top of everything else through
`dialog.Overlay`. When a dialog is open, key messages go to it first
(`UI.handleKeyPressMsg` → `handleDialogMsg` when `m.dialog.HasDialogs()`).
Typed slash commands do not need a dialog: their actions reach `UI.applyAction`
through a top-level `slashActionMsg`.

## Architecture: end-to-end flow

```
 ctrl+p                  "/" on empty session editor
   │                              │
   ▼                              ▼
UI.openCommandsDialog()     UI.openSlashCompletions()  internal/ui/model/ui.go
   │                              │
   │  dialog.NewCommands(...)     │  dialog.BuildCatalog(...) → completion values
   ▼                              ▼
dialog.Commands (tabs)      completions popup (command mode)
   │  HandleMsg(enter)           │  Enter → CommandSelectionMsg
   ▼                              ▼
UI.applyAction(action)  ←  slashActionMsg  ←  UI.runSlashCommand
   internal/ui/model/ui.go
   ├── ActionOpenDialog{...} / ActionNewSession / ActionToggle* / ...  → state change
   ├── ActionRunCustomCommand  → [arguments dialog] → substituteArgs → UI.sendMessage
   ├── ActionAttachSkill       → UI.attachSkill  → markdown attachment in composer
   └── ActionRunMCPPrompt      → [arguments dialog] → UI.runMCPPrompt → UI.sendMessage
   ▼
UI.sendMessage(content) → Workspace.AgentRun → agent coordinator (local or via HTTP/SSE)
```

Async command loading at startup (both are `tea.Cmd`s so no I/O happens in
`Update`):

- `UI.loadCustomCommands()` → `commands.LoadCustomCommands(cfg)` +
  `commands.FromSkillCatalog(ListSkills)` → `userCommandsLoadedMsg` →
  `Commands.SetCustomCommands`.
- `UI.loadMCPrompts()` → `Workspace.ListMCPPrompts` → `mcpPromptsLoadedMsg` →
  `Commands.SetMCPPrompts`. MCP prompts are reloaded on MCP state changes via
  `UI.handleStateChanged()`.

Both "loaded" messages refresh the dialog **if it is open**; otherwise they
only update `UI.customCommands` / `UI.mcpPrompts` for the next open.

## Command sources

### 1. System commands

Defined in `BuildCatalog` (`internal/ui/dialog/catalog.go`), which returns
`dialog.Command` values; `dialog.Commands.systemCommandGroups()` maps them to
`CommandItem` rows for the palette:

```go
Command{ID: "new_session", Title: "New session", Shortcut: "ctrl+n",
    Action: ActionNewSession{}, Aliases: []string{"clear"},
    Slash: &Slash{Name: "new", Aliases: []string{"clear"}}}
```

Fields: `id` (stable identity, used by `rebuildCommandItems` to keep selection),
`title` (also the filter text), `shortcut` (right-hand hint key), `action`,
optional `aliases` (extra filter words) and `description` (secondary line,
used for skills).

The current catalog, in palette group order (all conditional on
session/model/window/env state):

| ID | Title | Slash (aliases) | Condition | Action |
| --- | --- | --- | --- | --- |
| `new_session` | New session | `/new` (`clear`) | — | `ActionNewSession` |
| `switch_session` | Sessions | `/sessions` (`resume`, `continue`) | — | `ActionOpenDialog{SessionsID}` |
| `summarize` | Compact session | `/compact` (`summarize`) | has session | `ActionSummarize{SessionID}` |
| `quit` | Quit | `/exit` (`quit`, `q`) | — | `ActionQuit` |
| `toggle_help` | Help | `/help` | — | `ActionToggleHelp` |
| `toggle_sidebar` | Sidebar | `/sidebar` | window ≥ 120 cols, has session | `ActionToggleCompactMode` |
| `switch_theme` | Themes | `/themes` | — | `ActionOpenDialog{ThemeID}` |
| `select_notifications` | Notifications | `/notifications` | — | `ActionOpenDialog{NotificationsID}` |
| `toggle_transparent` | Background color | `/background` | — | `ActionToggleTransparentBackground` |
| `toggle_mouse` | Mouse | `/mouse` | — | `ActionToggleMouseSupport` |
| `switch_model` | Switch model | `/models` | — | `ActionOpenDialog{ModelsID}` |
| `file_picker` | File picker | `/files` | has session, vision model | `ActionOpenDialog{FilePickerID}` |
| `open_external_editor` | External editor | `/editor` | `$EDITOR` set | `ActionExternalEditor` |
| `toggle_thinking` | Thinking mode | — | reasoning model without effort levels | `ActionToggleThinking` |
| `select_reasoning_effort` | Reasoning effort | — | reasoning model with effort levels | `ActionOpenDialog{ReasoningID}` |
| `toggle_yolo` | Yolo mode | `/yolo` | — | `ActionToggleYoloMode` |
| `toggle_sysadmin` | Sysadmin mode | `/sysadmin` | — | `ActionToggleSysadminMode` |
| `toggle_pills` | Queue | `/queue` | queue shown | `ActionTogglePills` |
| `init` | Initialize project | `/init` | — | `ActionInitializeProject` |
| `worktrees` | Worktrees | `/worktrees` (`worktree`) | — | `ActionOpenDialog{WorktreesID}` |
| `toggle_mcps` | MCPs | `/mcps` | MCP configured | `ActionOpenDialog{MCPTogglesID}` |
| `toggle_skills` | Skills | `/skills` | skills paths configured | `ActionOpenDialog{SkillsTogglesID}` |
| `channels` | Channels | `/channels` | config present | `ActionOpenDialog{ChannelsID}` |
| `enable_docker_mcp` / `disable_docker_mcp` | Docker MCP catalog | `/docker-mcp` | catalog available/enabled | `ActionEnableDockerMCP` / `ActionDisableDockerMCP` |

`select_reasoning_effort` and `toggle_thinking` stay palette-only: the
provider-dependent reasoning surface is a drill-in, not a slash command.
`/variants` is deferred for the same reason (DESIGN.md §7.3).

### Deferred OpenCode commands

These OpenCode commands have no Crush equivalent and are deliberately absent
from both surfaces: `/open`, `/rename`, `/timeline`, `/find`, `/fork`,
`/undo`, `/redo`, `/copy`, `/export`, `/agents`, `/usage`, `/variants`,
`/speed`, `/connect`, `/pair`, `/plugins`, `/diff`, `/stats`, `/terminal`,
`/btw`, `/update`, `/cd`, `/status`, `/reload`, `/highlights`.
`TestCatalogDefersOpenCodeOnlyCommands` pins this list.

### 2. User commands (markdown files)

`internal/commands/commands.go`:

- Sources from `buildCommandSources`, in order (later sources append):
  1. `~/.config/crush/commands` → IDs prefixed `user:`
  2. `~/.crush/commands` → IDs prefixed `user:`
  3. `<Options.DataDirectory>/commands` → IDs prefixed `project:`
- `loadFromSource` walks directories recursively; only files ending in `.md`
  (case-insensitive) are loaded. Invalid files are skipped.
- ID = `prefix + relative path with path separators replaced by ":"`, minus
  the `.md` suffix. Example: `~/.config/crush/commands/git/fixup.md` →
  `user:git:fixup`. The ID is both the displayed name and the filter text.
- File content is the **entire prompt text** sent to the model.
- `extractArgNames` regex-scans content for `\$[A-Z][A-Z0-9_]*` (variable
  `namedArgPattern`). Every distinct match becomes a **required** `Argument`
  with `ID == Title == token name`.

Example command file (`~/.config/crush/commands/review.md`):

```markdown
Review the changes in $SCOPE for correctness and report findings.
```

Selecting it opens the Arguments dialog asking for `SCOPE`, then the content is
substituted (`$SCOPE` → value) and sent.

### 3. Skills as commands

`commands.FromSkillCatalog(skillEntries)` converts catalog entries with
`UserInvocable: true` into `CustomCommand`s whose `Skill` field is set. Their
names get a `user:`/`project:` prefix. See `README.md` for the frontmatter
(`user-invocable: true`, `disable-model-invocation: true`).

Selecting a skill command does **not** send a message: `setCommandItems` maps
it to `ActionAttachSkill`, and `UI.attachSkill` reads the skill file and adds
it as a `text/markdown` attachment to the composer. The user then writes the
actual prompt around it.

### 4. MCP prompts

`commands.LoadMCPPrompts()` iterates `mcp.Prompts()` and produces `MCPPrompt`
values with `ID = "<server>:<prompt name>"`, `ClientID`, `PromptID`, description
and argument definitions (including `Required`). Selecting one maps to
`ActionRunMCPPrompt`; after arguments, `UI.runMCPPrompt` calls
`Workspace.GetMCPPrompt(clientID, promptID, args)` (MCP `prompts/get`, messages
joined with spaces) and emits `sendMessageMsg`.

## Arguments dialog

`internal/ui/dialog/arguments.go` (`NewArguments`):

- One `textinput` per `commands.Argument`; `↑/↓` and `tab`/`shift+tab` move
  focus with wrap-around and keep the field visible in a viewport;
  `description` is used as placeholder.
- On confirm, required fields are checked (warning via `util.ReportWarn`); the
  typed values are attached to a copy of the original action
  (`ActionRunCustomCommand.Args` / `ActionRunMCPPrompt.Args`), which is then
  returned as the new `Action`.
- `UI.substituteArgs` replaces each `"$" + name` in the custom command content.
  Note: this is a plain `strings.ReplaceAll`, so `$FOO` also matches inside
  `$FOOBAR`; MCP prompt arguments are passed through to the server instead.

## Key files

| File | Role |
| --- | --- |
| `internal/ui/model/keys.go` | Default bindings (`/` editor, `ctrl+p` global), rebindable via `keybind` / `options.tui.keybindings`; leader layer lives here |
| `internal/ui/model/ui.go` | Triggers, async loading, `applyAction` dispatch, `sendMessage`, `substituteArgs`, `attachSkill`, `runMCPPrompt` |
| `internal/ui/model/slash.go` | Slash parsing, lookup, completion values, dispatch |
| `internal/ui/dialog/catalog.go` | Shared catalog for the palette and slash completion |
| `internal/ui/dialog/commands.go` | Palette `Dialog`: tabs, key handling, filtering |
| `internal/ui/dialog/commands_item.go` | `CommandItem`: filter text, aliases, shortcut, rendering |
| `internal/ui/dialog/arguments.go` | Argument collection dialog |
| `internal/ui/dialog/actions.go` | All `Action*` type definitions |
| `internal/ui/dialog/dialog.go`, `overlay_test.go` | `Dialog` interface and overlay stack |
| `internal/commands/commands.go` | Command/skill/MCP-prompt discovery, IDs, `$ARG` extraction |
| `internal/workspace/workspace.go` | `AgentRun`, `AgentSummarize`, `ListSkills`, `ReadSkill`, `ListMCPPrompts`, `GetMCPPrompt` (local + client/server implementations) |
| `internal/agent/tools/mcp/prompts.go` | MCP prompt registry backing `mcp.Prompts()` |
| `internal/ui/AGENTS.md` | **Required reading before any UI change** |
| `docs/hooks/README.md` | Hook events that commands can trigger (e.g. `Summarize` → `PreCompact`) |

## Recipes: implementing changes

### Add a new built-in (system) command

1. Define an `Action` struct in `internal/ui/dialog/actions.go` if an existing
   one doesn't fit. Keep it a plain data type (no behavior).
2. Append a `Command` in `dialog.BuildCatalog` with the row fields and a
   `Slash` identity. Guard it with the relevant conditions (`hasSession`,
   model capabilities, config values) and add palette aliases so the filter
   finds it by intuitive words. Verify the item appears in both the palette
   and the slash completion.
3. Add a `case dialog.ActionMyCommand:` to `UI.applyAction` in
   `internal/ui/model/ui.go`. Close the palette (`m.dialog.CloseFrontDialog()`),
   do the work via `m.com.Workspace.*` if it needs app state, and return any
   `tea.Cmd` through `cmds`. **Do not do I/O in `Update`;** return a `tea.Cmd`
   that produces a message and handle the result in `Update`.
4. Add a test in `internal/ui/dialog/commands_test.go` (item present/absent,
   filter matches) and, for the action, in `internal/ui/model` tests if
   feasible.

### Modify an existing command

- Change its label/palette aliases/slash identity/condition in
  `dialog.BuildCatalog`.
- Change its behavior in the matching `case` of `UI.applyAction`.
- If the command needs to refresh an open palette, reuse the
  `userCommandsLoadedMsg` / `mcpPromptsLoadedMsg` pattern: update
  `UI.customCommands` / `UI.mcpPrompts` and call the dialog's `Set*`
  method. If fields used in rendering change, use
  `Commands.rebuildCommandItems()` to preserve filter and selection.

### Change custom command discovery or argument parsing

- Edit `buildCommandSources` (add/modify directories and prefixes),
  `loadCommand` (ID/content), or `extractArgNames` (placeholder syntax).
- Keep IDs unique and stable; IDs are used by skill catalog entries and tests.
- Update `internal/commands/commands_test.go` (uses `t.TempDir()`,
  `t.Parallel()`, `require`).

### Add a new command type (tab)

1. Extend `CommandType` and `String()`; add a `bool`-flag argument to
   `NewCommands` / field as appropriate.
2. Add the tab to `commandsRadioView`, `nextCommandType`,
   `previousCommandType`, `hasCommandTypes`, and `setCommandItems`.
3. Load the new data asynchronously in `UI.Init` and handle its "loaded"
   message, mirroring `loadCustomCommands` / `loadMCPrompts`.
4. Add an `Action*` and its handler in `UI.applyAction`.

## Constraints and gotchas

- **Single Bubble Tea model**: `UI` is the only `tea.Model`. `Commands` is a
  plain dialog implementing `ID()`/`HandleMsg()`/`Draw()`; it must not spawn
  nested models. Keep state changes in `HandleMsg`/`UI.Update`, not inside
  `tea.Cmd` closures (commands may only produce messages).
- **No I/O or expensive work in `Update` / `HandleMsg`**: use `tea.Cmd`
  (e.g. `loadCustomCommands`, `runMCPPrompt`, `checkDockerMCPAvailabilityCmd`).
- **Filtering uses `CommandItem.Filter()`**: title + aliases + description. Add
  aliases for verbs users are likely to type.
- **Rendering**: follow `internal/ui/AGENTS.md` dialog rules — size to the
  dialog's *content* width (`area.Dx() - frame`), use `Padding` not `Margin`,
  render styled segments separately, use shared helpers
  (`renderDialogHelp`, `sizeDialogInput`, `common.DialogTitle`,
  `joinScrollbar`, `applyInfoColumnVisibility`). Use `github.com/charmbracelet/x/ansi`
  for ANSI string manipulation, never byte slicing.
- **Client/server mode**: `UI` talks only to `Workspace` methods. A new command
  that needs app state must be added to `internal/workspace/workspace.go` and
  implemented by both `AppWorkspace` and `ClientWorkspace` (HTTP endpoint +
  `Client` RPC + server handler in `internal/server`), otherwise it will work
  locally but break in server mode.
- **"Commands" naming collision**: `internal/commands` is the data-discovery
  package; `dialog.Commands` is the palette. `UI.customCommands` holds
  `[]commands.CustomCommand`.
- **TUI compact mode** (`options.tui.compact_mode`) is unrelated to context
  compaction/summarization; don't confuse the two.
- `/compact` is the `summarize` command item with a `compact` alias: the
  palette filters aliases, so typing `/compact` selects it. It reuses
  `ActionSummarize` → `Workspace.AgentSummarize` → `Agent.Summarize`, which
  writes a summary message with `IsSummaryMessage` and sets
  `Session.SummaryMessageID`; older messages stay in the database for the UI
  transcript while future turns read from the summary onward.
- `/worktree` opens `dialog.Worktrees`. List/create/remove run in `tea.Cmd`
  through `Workspace.ListWorktrees`/`CreateWorktree`/`RemoveWorktree`, backed by
  the workspace-scoped worktree inventory (`internal/worktree`) and `internal/gitutil`.
  Creating a worktree moves the active session into it. Switching calls
  `Workspace.SetSessionDirectory`, which moves only the active session. Each
  session keeps its own directory, so other sessions keep running in theirs.
  If the session is busy, the move is queued and applied after its current
  turn finishes; the running turn keeps the directory it started in. The
  process working directory and the workspace config are never changed.
- `crush --worktree[=name]` and `crush run --worktree[=name]` create a Git
  worktree and a new session in it, then start there. Without a name Crush
  generates a timestamped branch name. Because the flag takes an optional
  value, use `--worktree=my-feature` to name the branch.

## Tests

- `internal/commands/commands_test.go` — discovery, IDs, argument extraction,
  skill catalog conversion.
- `internal/ui/dialog/commands_test.go` — picker rendering, filter retention
  on resize, scrollbar, help/tab visibility.
- `internal/ui/dialog/arguments_test.go` — argument form behavior.
- Run with `go test ./internal/commands ./internal/ui/dialog` (UI snapshot
  tests may need `-update` after intentional rendering changes).
