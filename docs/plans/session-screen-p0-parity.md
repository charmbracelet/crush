# Session Screen P0 Parity Plan

> Status: historical proposal. Delivery phases S0–S2 are implemented; S3–S5
> are planned. **Design authority:** `docs/design/DESIGN.md` sections 5–7,
> which supersede this proposal where they differ (notably slash collision
> visibility and remaining-session behavior).
>
> Goal: reach P0 (foundational) parity with OpenCode's session screen,
> including typed `/` commands, without changing the server or RPC surface.
>
> Scope: the session screen only. P1/P2 work stays tracked in `docs/plans/opencode-parity-todos.md`.

## 1. Executive summary

Crush's session screen already has most of the visual pieces: a raised
user-message block, a framed composer with a metadata row and footer, a
queued-prompt dock, a grouped Ctrl+P palette, `@` mention completions,
custom markdown commands, MCP prompts, and user-invocable skills.

The largest remaining P0 gaps are behavioral, not visual:

1. `/` at an empty prompt opens a modal palette. It does not type a slash or
   offer inline command completion.
2. The palette and the composer have no shared command model, so typed slash
   commands cannot exist without duplicating the palette's command list.
3. Custom commands, MCP prompts, and skills are palette-only. They are not
   reachable by typing `/`.
4. The raised user block is hard-coded to the secondary/primary colors and
   is not a reusable primitive; it has no agent categorical tint or hover.
5. The footer reflects only the main agent's busy state, so subagent work
   disappears when the main agent is idle.
6. There is no editor-context label because Crush has no IDE editor-context
   integration; only a mention/attachment label is possible today.

This plan introduces one shared command registry, an inline command mode in
the existing completions popup, slash parsing on submit, a reusable raised
block, and the remaining composer/footer fixes. It ports only commands Crush
already supports and defers OpenCode-only commands. Unknown slash text falls
through to the model as a normal prompt. No server/RPC changes are needed,
and `crush run` is out of scope.

## 2. Interpretation and scope

### 2.1 What "P0 parity" means

P0 means foundational session-screen parity: the user can type `/`, see the
commands Crush actually supports, run them, and get the same raised block,
composer, footer, and queued-dock behavior expected from OpenCode. P0 is not
full command parity. P1 and P2 items remain in `docs/plans/opencode-parity-todos.md`.

### 2.2 In scope

- One shared command registry used by both the Ctrl+P palette and typed `/`
  commands.
- `/` at prompt offset 0 inserts `/` and opens inline command autocomplete.
- Slash parsing on submit, including aliases and argument-taking commands.
- Slash entries for custom markdown commands, MCP prompts, and skills.
- A reusable raised-block primitive with agent categorical tint, pending
  dimming, and hover.
- Composer/footer fixes: subagent activity, mention/attachment label,
  placeholder cleanup, queued-dock slash guard.
- Golden and unit coverage for the new behavior.

### 2.3 Out of scope

- OpenCode-only commands explicitly deferred: `/pair`, `/plugins`, `/diff`,
  `/stats`, `/terminal`, `/btw`, `/update`, `/cd`, `/fork`, `/undo`,
  `/redo`, `/export`, `/timeline`, `/find`.
- Other commands with no Crush equivalent: `/open`, `/rename`, `/copy`,
  `/agents`, `/usage`, `/speed`, `/status`, `/reload`, `/highlights`.
- Chips and inline image previews in the user block (TODO item 18, P1).
- Per-step usage table (TODO item 16, P1).
- Per-tool panel rollout (TODO items 3-9, P1).
- Server/RPC changes and `crush run` slash support.
- Plugin/pair/diff/stats/terminal/update UI.

## 3. Current Crush behavior

### 3.1 Session screen composition

- The session screen is assembled by `internal/ui/model/ui.go`. The composer
  is drawn by `renderEditorView` (`ui.go:5693-5725`), which stacks previews,
  attachments, the textarea, the metadata row, the frame, and the footer.
- `composerMetadataRow` renders agent, auto, model, provider, variant, speed,
  and context limit (`internal/ui/model/composer.go:209-273`).
- `composerFooterRow` shows either the busy/interrupt hint or `cwd:branch`
  (`composer.go:277-309`).
- The queued dock lives in `internal/ui/model/pills.go:24-45` and the expanded
  queue list in `pills.go:48-60`.

### 3.2 Raised user block

- `UserMessageItem` already renders a raised block: heavy left rule, raised
  background, padding `(1, 2)`, and focus/pending variants
  (`internal/ui/chat/user.go:76-124`).
- Styles are `Messages.BlockBlurred`, `BlockFocused`, and `BlockPending`
  (`internal/ui/styles/styles.go:394-398`, built in
  `internal/ui/styles/quickstyle.go:1132-1142`).
- The rule color is secondary when blurred, primary when focused, and the
  separator when pending. There is no agent categorical tint and no hover
  recolor. The block is private to `UserMessageItem`, not reusable.

### 3.3 Composer and footer

- The footer uses `isAgentBusy()` (`ui.go:5617-5622`), which tracks the
  server session's busy state, not subagents.
- `runningSubAgents()` already exists (`internal/ui/model/subagents.go:62-71`)
  and can drive a footer indicator, but nothing consumes it there.
- Placeholder fields `askExample`, `shellExample`, and `clipPlaceholder`
  exist (`ui.go:5661-5690`), but the composer does not consistently use the
  OpenCode `Ask anything "<example>"` / `Run a command "<example>"` wording.
- There is no IDE editor-context integration, so the OpenCode footer's
  editor-context file label has no source in Crush.

### 3.4 Queued dock

- The dock shows a count and the first queued prompt on one row
  (`pills.go:24-45`), with hover and cancel affordances elsewhere.
- There is no guard or warning when a slash command would be queued. OpenCode
  warns that a slash command cannot be queued (`prompt/submit.rs:51-55`).

### 3.5 Command surfaces today

- Ctrl+P opens the palette via the global `Commands` binding
  (`internal/ui/model/keys.go:102-105`), handled around `ui.go:3624-3628`.
- `/` is `Editor.Commands` (`keys.go:163-166`). It opens the palette only when
  the textarea is empty (`ui.go:3858-3861`); otherwise `/` is literal.
- The palette is a modal with System, User, and MCP tabs
  (`internal/ui/dialog/commands.go:42-46`). System commands are grouped into
  Session, View, Agent, and Project (`commands.go:505-636`).
- `CommandItem` supports aliases for filtering (`commands_item.go:69-92`).
- Custom commands are dispatched as `ActionRunCustomCommand`
  (`ui.go:2970-2995`); MCP prompts as `ActionRunMCPPrompt`
  (`ui.go:2996-3010`). Both use the `dialog.Arguments` form for named
  arguments.
- Custom command IDs use `user:` and `project:` prefixes
  (`internal/commands/commands.go:211-222`); named arguments are extracted
  from `$ARG` placeholders (`commands.go:190-208`).
- Skills appear as custom commands through `FromSkillCatalog`
  (`commands.go:66-87`).

### 3.6 Mentions and completions

- `@` triggers the completions popup at the start of a prompt or after
  whitespace (`ui.go:3876-3891`).
- Filtering is word-based and mention-specific (`ui.go:3932-3954`).
- `completions.Completions` supports files, MCP resources, agents, and
  skills (`internal/ui/completions/completions.go:51-73`, `180-246`), with
  generic `SelectionMsg[T]` (`completions.go:33-37`, `401-445`).
- There is no command mode and no command selection message.

## 4. OpenCode model

### 4.1 One command registry

OpenCode registers every action as a `TuiCommand`. Commands opt into the
palette with `.palette()` and into slash autocomplete with
`.slash(Slash{name, aliases, arguments})`. Examples:

- `app.rs:771-804`: `exit`, `help`, `sessions`, `new`, `open`, palette.
- `routes/session/actions.rs:76-117`: `rename`, `timeline`, `find`, `fork`,
  `compact`, `undo`, `redo`, `copy`, `export`.
- `features/system_commands.rs:16-60`: `reload`, docs, debug, console, and
  toggles.
- `prompt/editor.rs:1121-1127`: `editor`, `skills`.

The palette consumes the same command list, so a command is never registered
twice (`dialogs/palette.rs:16-24`).

### 4.2 Slash trigger and parsing

- Autocomplete opens command mode only when the slash is at offset 0:
  `parse::slash_trigger(before) == Some(0)`
  (`prompt/autocomplete/mod.rs:495-497`).
- `slash_head` splits `/name` from the text after the first whitespace
  (`prompt/submit.rs:438-448`).
- `argument_slash` finds a command whose `.slash.arguments` is true and
  matches the name or an alias (`prompt/submit.rs:430-436`).
- On submit, argument commands clear the prompt, wait for pending interrupts,
  and dispatch with the argument string (`submit.rs:51-66`).
- Non-argument commands are run by selecting their autocomplete row, which
  dispatches the command ID (`prompt/autocomplete/mod.rs:1128-1133`).

### 4.3 Autocomplete command mode

- `command_items` flattens every command with a slash name, includes aliases,
  and chooses `Action::Slash(name)` for argument commands or
  `Action::Run(id)` otherwise (`autocomplete/mod.rs:1120-1155`).
- Server commands are appended from the location data (`1120-1144`).
- Command rows display `/name`, sort by locale, and are padded for
  descriptions (`1145-1153`).
- Selecting an argument command inserts `/name `; selecting a no-argument
  command runs it immediately (`Action::Slash` vs `Action::Run`).

### 4.4 Palette sharing

- The palette looks up the same keymap commands and, for a slash command in a
  session, runs it after pending interrupts (`dialogs/palette.rs:16-24`).
- Slash commands and palette commands therefore share enablement, aliases,
  titles, and groups.

### 4.5 Submission and queueing

- A slash command cannot be queued; OpenCode warns
  "This prompt cannot be queued" (`submit.rs:51-55`).
- Queued prompts live in the session inbox (`routes/session/queued.rs`).

### 4.6 Raised message block

- The user block is a full-width raised surface with a heavy left border,
  padding top/bottom 1, left/right 2, chips, and images
  (`routes/session/messages/user.rs:40-108`).
- The border color is the agent categorical color, or `border.base` while
  pending (`user.rs:126-135`).
- Hover repaints the body (`user.rs:58-63`).

### 4.7 Composer metadata and footer

- Metadata layout drops agent and provider below 44 columns, then drops
  auto/provider, then truncates the model
  (`prompt/metadata.rs:189-294`).
- The footer owns run state and hints; the queued dock is separate.

## 5. Gap analysis

| Area | Crush today | OpenCode | P0 target |
| --- | --- | --- | --- |
| Typed slash | `/` on empty prompt opens a modal | `/` at offset 0 opens inline autocomplete | Insert `/` and open inline autocomplete |
| Registry | Palette-only command list | One `TuiCommand` registry for palette and slash | One registry, two surfaces |
| Command autocomplete | Mentions only | Command mode with names/aliases | Extend `Completions` with command mode |
| Slash submit | None | Parse head, run argument commands | Parse head, run any known command, fall through unknown |
| Custom/MCP/skills | Palette only | Server/custom commands are slash items | Same registry and slash entries |
| Arguments | Dialog-only | Free-form argument string | Inline trailing text, then dialog if incomplete |
| Raised block | Implemented, fixed colors, private | Agent tint, hover, reusable | Extract primitive, add agent tint and hover |
| Footer | Main agent only | Run state and hints | Include subagent activity |
| Editor context | No source | IDE editor-context label | Mention/attachment label; defer true editor context |
| Queued slash | No guard | Warns slash cannot be queued | Warn or bypass the queue |
| Command set | Crush subset | Larger set | Port supported, defer the rest |

## 6. Target architecture

### 6.1 Shared command registry

Create `internal/ui/dialog/catalog.go`. The registry lives in `dialog`
because `dialog` already owns `Action` and `CommandItem`, and the UI model
already imports `dialog`. If a non-dialog consumer appears later, extract the
data-only part into `internal/ui/uicmd` and keep `dialog` as the adapter; do
not create that package now.

The registry is data plus an action value. It does not own layout, styling, or
list state.

```go
type Slash struct {
    Name      string
    Aliases   []string
    Arguments bool
}

type Command struct {
    ID          string
    Title       string
    Description string
    Group       string
    Source      CommandType // System, User, MCP
    Slash       *Slash
    Palette     bool
    Action      Action
    Enabled     func() bool
    Aliases     []string // palette filter aliases
    Value       string   // toggle state shown in the info column
    ValueWarn   bool
    Drill       bool
}
```

`SystemCommandParams` carries the dynamic inputs the palette currently reads
from `Commands`:

```go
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
```

`BuildCatalog(params, custom, mcp, skills) []Command` returns system, user,
MCP, and skill commands in one slice. `systemCommandGroups` becomes a thin
grouping layer over the same slice. `setCommandItems` filters by
`CommandType` for the existing tabs.

### 6.2 Registry entry rules

- Every palette command gets a `Slash` entry unless it is marked
  `Palette`-only. P0 gives slash names to the core session commands and the
  high-value toggles listed in section 8.
- `Enabled` is evaluated when the catalog is built for both the palette and
  the slash popup, so a command hidden in the palette is also hidden from
  slash completion.
- Actions are the existing `dialog.Action` values. No new dispatch path is
  needed for system commands.
- Custom commands map to `ActionRunCustomCommand`; MCP prompts map to
  `ActionRunMCPPrompt`; skills map to `ActionAttachSkill` or the existing
  custom-command path, matching the palette.
- Command IDs stay stable (`new_session`, `summarize`, `worktrees`, etc.) so
  tests and keybindings do not churn.

### 6.3 Slash name derivation

Add `SlashName` rules in the catalog:

- Built-ins declare explicit names, for example `new`, `sessions`,
  `compact`, `models`.
- Aliases are explicit and lower-case.
- Custom commands strip the `user:` or `project:` prefix and use the leaf
  name, with `:` replaced by `-`. The full ID remains an alias so
  `/user:foo` and `/project:bar` still resolve.
- MCP prompts use the prompt name, with `server:prompt` as an alias.
- Skills use the skill name; if a skill and a custom command share a name,
  the custom command wins and the skill is still reachable by its full ID.
- Names are lower-case, and spaces become `-`.

Collision precedence, highest first: built-in, project custom, user custom,
MCP prompt, skill. Submit resolves by precedence. The authoritative decision
is in `docs/design/DESIGN.md` §6.3: shadowed duplicates are dropped from the
completion popup, while every entry remains in the catalog and the palette.
This is deterministic and testable.

### 6.4 Slash trigger and parse

Add a small parser in the model or catalog package:

```go
// ParseSlashHead splits "/name rest" into ("name", "rest", true).
func ParseSlashHead(text string) (name, rest string, ok bool)
```

Rules:

- `ok` only when the prompt starts with `/` at offset 0.
- The name ends at the first whitespace.
- The rest is everything after the first whitespace, preserving internal
  whitespace and quotes.
- Leading whitespace before `/` is not a slash trigger. This matches
  OpenCode's offset-0 rule and keeps `!` bang mode and normal prompts
  unambiguous.
- `/` in bang mode is literal.
- `/` in a multi-line prompt only triggers on the first character of the
  whole prompt, not on later lines.

Lookup checks the name and then aliases. `Enabled` must be true.

### 6.5 Command autocomplete

Extend `internal/ui/completions/completions.go` with a mode rather than adding
a second popup.

New types:

```go
type Mode uint
const (
    ModeMention Mode = iota
    ModeCommand
)

type CommandCompletionValue struct {
    ID                string
    Name              string
    Aliases           []string
    Description       string
    AcceptsArguments  bool
}

type CommandSelectionMsg struct {
    ID               string
    Name             string
    AcceptsArguments bool
}
```

New behavior:

- `OpenCommands(items []CommandCompletionValue)` sets `ModeCommand`, opens
  the popup, clears the query, builds `/name` rows, and selects the first
  item.
- Command filtering is name-first: exact name, prefix name, alias prefix,
  then description. Reuse the list but do not use the file-path priority
  rules from mention mode.
- Aliases are filter-only in the row list, matching Crush's existing
  `CommandItem.WithAliases` behavior. A query that matches an alias shows the
  primary row. This is a deliberate, low-noise divergence from OpenCode,
  which renders a row per alias.
- `selectCurrent` returns `CommandSelectionMsg` in command mode.
- `Render` is unchanged; command rows are ordinary completion items with a
  `/` prefix.
- The popup keeps the existing 14-row visibility guard
  (`composerAutocompleteVisible`, `composer.go:400-405`).

Key precedence in the UI model:

- If the popup is open, Up/Down/Tab/Enter/Esc go to completions first.
- Enter on a no-argument command runs it and closes the popup.
- Enter on an argument command replaces the `/query` prefix with `/name `,
  closes the popup, and leaves focus in the textarea.
- Esc closes the popup and keeps the typed text.
- Space closes the popup after a complete name; if the command accepts
  arguments, the text remains for argument entry. If the command takes no
  arguments, a space means the user is writing a prompt, so the text is not
  run as a command.
- Backspacing past the leading `/` closes the popup.

### 6.6 Palette integration

`NewCommands` builds its items from `BuildCatalog` and keeps the existing
System/User/MCP tabs by filtering on `Source`. The palette remains the
discoverable, grouped surface; slash completion is the fast path. Both use
the same `Enabled` and `Slash` metadata, so they cannot drift.

No keybinding changes are required. Ctrl+P keeps opening the palette. `/`
stops opening the palette.

### 6.7 Raised block primitive

Create `internal/ui/chat/block.go` and extract the chrome currently inside
`UserMessageItem`.

```go
type Block struct {
    Width      int
    Body       string
    Agent      string
    Pending    bool
    Focused    bool
    Hover      bool
    Background color.Color
}
```

The block:

- fills the capped message width,
- uses a heavy left rule only,
- pads top/bottom 1 and left/right 2,
- fills with `Messages.BlockRaised` (the raised surface),
- colors the rule with the agent categorical color, dimming to the separator
  when pending and brightening on hover (authoritative: DESIGN.md §7.1),
- exposes a single-line variant for the queued dock.

Add an agent color helper, for example
`internal/ui/common/agent_color.go`:

```go
func AgentColor(sty *styles.Styles, agent string) color.Color
```

It maps known agents (`coder`, `task`, `plan`, and configured agents) to
existing theme tokens and falls back deterministically for unknown names.
`Messages.BlockBlurred/Focused/Pending` remain as compatibility aliases, but
new code uses the block with an explicit agent color.

Reuse the block for `UserMessageItem` and, where the shape matches, for
`panel.go` and the queued dock. Chips and image previews stay in P1 (TODO
item 18).

### 6.8 Composer and footer

- Busy state becomes `m.isAgentBusy() || m.runningSubAgents() > 0`.
- If the main agent is busy, keep the existing `esc interrupt` hint.
- If only subagents are running, show a spinner and
  `N subagents working` (singular `1 subagent working`). Do not show an
  interrupt hint unless the main agent is interruptible.
- If both are running, keep the interrupt hint and append the subagent count.
- Add a mention/attachment label in the footer or metadata row only when
  there is a source: `N attachments`, or the first attachment name. True
  editor-context is deferred because Crush has no IDE integration.
- Resolve the placeholder fields: either wire
  `Ask anything "<example>"` and `Run a command "<example>"` or remove the
  unused fields. Do not leave dead fields.
- Keep the existing width gating at 44 columns and the existing metadata
  drop order.

### 6.9 Queued dock

- Slash commands are not queued. On submit, dispatch the command instead of
  enqueueing.
- If the command needs an idle agent (for example `/compact`), reuse the
  existing busy guard and report a warning instead of silently queueing.
- Optionally add a one-line warning when a slash command is submitted while
  the agent is busy, matching OpenCode's "This prompt cannot be queued".
- The dock keeps its current single-row layout; the block primitive is only
  used if it can be done without changing the dock's height.

## 7. Interaction specification

| Event | Popup closed | Popup open |
| --- | --- | --- |
| `/` at offset 0 | Insert `/`, open command autocomplete | Literal (popup already open) |
| `/` elsewhere | Literal | Literal |
| Letter/backspace | Normal textarea editing | Update query, filter commands |
| Up/Down | Textarea history/scroll as today | Move selection, wrap |
| Tab | Focus change as today | Complete selected command |
| Enter | Parse slash head; run known command, else send prompt | Run or complete selected command |
| Esc | Existing behavior | Close popup, keep text |
| Space | Normal text | Close popup; keep text for arguments |
| Shift+Enter / newline | Normal text | Close popup |
| Ctrl+P | Open palette | Open palette |
| `/` in bang mode | Literal | Not applicable |

Submission rules:

1. Trim the prompt and expand pasted text exactly as today.
2. If it starts with `/` at offset 0, parse the head.
3. Look up the name and aliases in the enabled catalog.
4. If found:
   - clear the prompt and reset mentions/pastes,
   - run the action,
   - for argument commands, pass the trailing text,
   - do not enqueue.
5. If not found, send the original text as a normal prompt.
6. Keep the existing `exit`/`quit` special case before slash parsing, or fold
   it into the registry as `/exit` aliases. Do not regress typed `exit`.

Argument commands:

- The trailing text is the argument string.
- For custom commands and MCP prompts with declared named arguments, map
  whitespace-separated tokens positionally to the declared arguments.
- If required arguments are missing, open `dialog.Arguments` prefilled with
  the values already parsed.
- Add a `Prefill map[string]string` field to `ActionRunCustomCommand` and
  `ActionRunMCPPrompt`, and change the dispatch condition from "no Args" to
  "required arguments missing".
- Quote-aware splitting is a stretch goal; P0 may split on whitespace and
  document the limitation.

Disabled commands:

- A command whose `Enabled` is false is absent from both surfaces.
- A command that becomes disabled between autocomplete and submit falls
  through to a normal prompt, with a warning if the name was recognized.

## 8. Command mapping

Legend: **Port** = expose the existing Crush command through slash;
**Map** = expose under a different slash name or alias; **Defer** = not P0.

### 8.1 OpenCode commands

| OpenCode | Crush today | P0 | Slash / aliases | Notes |
| --- | --- | --- | --- | --- |
| `/exit` | Quit palette command | Port | `/exit`, `/quit`, `/q` | Uses the palette Quit action |
| `/help` | Help | Port | `/help` | Toggle help |
| `/sessions` | Sessions | Port | `/sessions`, `/resume`, `/continue` | Session picker |
| `/new` | New session | Port | `/new`, `/clear` | `/clear` maps to new session in Crush |
| `/compact` | Compact session | Port | `/compact`, `/summarize` | Only with a session |
| `/models` | Switch model | Port | `/models` | Model picker |
| `/themes` | Themes | Port | `/themes` | Theme picker |
| `/mcps` | MCPs | Port | `/mcps` | Only when MCP is configured |
| `/skills` | Skills | Port | `/skills` | Only when skill paths exist |
| `/worktrees` | Worktrees | Port | `/worktrees`, `/worktree` | Worktree picker |
| `/editor` | External editor | Port | `/editor` | Only when `$EDITOR` is set |
| `/open` | Sessions/worktrees | Defer | | No direct equivalent |
| `/rename` | None | Defer | | No session rename |
| `/timeline` | None | Defer | | Deferred explicitly |
| `/find` | None | Defer | | Deferred explicitly |
| `/fork` | None | Defer | | Deferred explicitly |
| `/undo` | None | Defer | | Deferred explicitly |
| `/redo` | None | Defer | | Deferred explicitly |
| `/copy` | Copy via `c`/`y` | Defer | | P1 copy UX |
| `/export` | None | Defer | | Deferred explicitly |
| `/agents` | None | Defer | | No agent switch |
| `/usage` | None | Defer | | TODO item 16 |
| `/variants` | Reasoning effort / Thinking | Map (optional) | `/variants` | Provider-dependent |
| `/speed` | None | Defer | | |
| `/connect` | Login/OAuth | Defer | | No standalone TUI action |
| `/pair` | None | Defer | | Deferred explicitly |
| `/plugins` | None | Defer | | Deferred explicitly |
| `/diff` | None | Defer | | Deferred explicitly |
| `/stats` | None | Defer | | Deferred explicitly |
| `/terminal` | None | Defer | | Deferred explicitly |
| `/btw` | None | Defer | | Deferred explicitly |
| `/update` | None | Defer | | Deferred explicitly |
| `/cd` | None | Defer | | Deferred explicitly |
| `/status` | None | Defer | | |
| `/reload` | None | Defer | | |
| `/highlights` | None | Defer | | |
| `/clear` | New session alias | Map | `/clear` | Maps to `/new` |

### 8.2 Crush-only commands exposed in P0

| Crush command | Slash / aliases | Notes |
| --- | --- | --- |
| Initialize project | `/init` | Project action |
| Channels | `/channels` | Dialog |
| Sidebar | `/sidebar` | Only wide and with a session |
| Notifications | `/notifications` | Dialog |
| Background color | `/background` | Toggle |
| Mouse | `/mouse` | Toggle |
| Yolo mode | `/yolo` | Toggle |
| Sysadmin mode | `/sysadmin` | Toggle |
| Queue | `/queue` | Only when a queue exists |
| File picker | `/files` | Vision models only |
| Docker MCP catalog | `/docker-mcp` | Enable or disable |

### 8.3 Dynamic command sources

| Source | Slash name | Arguments | Action |
| --- | --- | --- | --- |
| Custom markdown (`user:foo`) | `foo`, alias `user:foo` | `$ARG` names | `ActionRunCustomCommand` |
| Custom markdown (`project:bar`) | `bar`, alias `project:bar` | `$ARG` names | `ActionRunCustomCommand` |
| MCP prompt | prompt name, alias `server:prompt` | prompt arguments | `ActionRunMCPPrompt` |
| Skill | skill name, alias full ID | none in P0 | `ActionAttachSkill` |

## 9. File-level implementation checklist

### Registry and palette

- [ ] Add `internal/ui/dialog/catalog.go`: `Slash`, `Command`, `Source`,
  `SystemCommandParams`, `BuildCatalog`, `SlashName`, collision precedence.
- [ ] Refactor `internal/ui/dialog/commands.go`: build from `BuildCatalog`;
  keep tabs and groups; remove duplicated system command definitions.
- [ ] Extend `internal/ui/dialog/commands_item.go` only if needed; prefer
  carrying slash metadata in `Command` and mapping to items.
- [ ] Add `Prefill` to `ActionRunCustomCommand` and `ActionRunMCPPrompt` in
  `internal/ui/dialog/actions.go`.
- [ ] Update `internal/ui/model/ui.go` dispatch for partial arguments.

### Slash trigger and autocomplete

- [ ] Add `ParseSlashHead` and lookup helpers, either in `catalog.go` or a
  small `internal/ui/model/slash.go`.
- [ ] Add command mode to `internal/ui/completions/completions.go`:
  `Mode`, `CommandCompletionValue`, `CommandSelectionMsg`, `OpenCommands`,
  command filtering, command selection.
- [ ] Update `internal/ui/model/ui.go`:
  - `/` at offset 0 inserts `/` and opens command completion,
  - remove the empty-prompt-opens-palette branch,
  - handle command selection messages,
  - filter on typing and close on space/backspace,
  - parse slash on submit before `sendMessage`,
  - fall through unknown slash text,
  - guard queueing.
- [ ] Keep `Editor.Commands` bound to `/` in `internal/ui/model/keys.go`;
  update help text if needed.

### Raised block

- [ ] Add `internal/ui/chat/block.go` with the reusable block.
- [ ] Extract the chrome from `internal/ui/chat/user.go` and use the block.
- [ ] Add `internal/ui/common/agent_color.go` (or a styles helper).
- [ ] Add `Messages.BlockRaised` or equivalent in
  `internal/ui/styles/styles.go` and `quickstyle.go`; keep old aliases.
- [ ] Reuse the block in `internal/ui/chat/panel.go` where shapes match.
- [ ] Optionally use the single-line block in the queued dock
  (`internal/ui/model/pills.go`).

### Composer and footer

- [ ] Update `internal/ui/model/composer.go` busy logic to include
  `runningSubAgents()`.
- [ ] Add the subagent label and keep the interrupt hint only for the main
  agent.
- [ ] Add the mention/attachment label when a source exists.
- [ ] Wire or remove `askExample`, `shellExample`, and `clipPlaceholder`.
- [ ] Add the slash queue guard and optional warning.

### Tests and docs

- [ ] Add `internal/ui/dialog/catalog_test.go`.
- [ ] Extend `internal/ui/completions/completions_test.go`.
- [ ] Add `internal/ui/model/slash_test.go`.
- [ ] Update `internal/ui/dialog/commands_palette_test.go`.
- [ ] Update `internal/ui/dialog/worktrees_test.go`.
- [ ] Update `internal/ui/chat/user_block_test.go` and add `block_test.go`.
- [ ] Update `internal/ui/model/composer_golden_test.go` and
  `docs/tui-comparison/goldens`.
- [ ] Update `docs/commands/README.md` if it documents the palette.
- [ ] Optionally add a pointer to this plan from `docs/plans/opencode-parity-todos.md`.

## 10. Migration and compatibility

- Ctrl+P keeps opening the palette. Only `/` changes behavior.
- `/` at an empty prompt no longer opens the modal. This is the intended
  breaking change; the palette remains one key away.
- `/` elsewhere remains literal, so paths and prose are unaffected.
- Typed `exit` and `quit` continue to work. `/exit` is additive.
- Existing custom command IDs, argument forms, MCP prompts, and skills keep
  working. Slash names are additive aliases.
- No config changes are required. No new provider or server fields.
- No RPC changes. Slash commands execute in the TUI using existing actions.
- `crush run` is unchanged; slash commands are a TUI feature in P0.
- Unknown slash text is sent to the model, so a prompt that begins with `/`
  is never trapped by the UI.

## 11. Phases

### Phase 0: registry scaffolding

- Add `Command`, `Slash`, `BuildCatalog`, and `SlashName`.
- Refactor the palette to consume the catalog with no visible change.
- Add catalog tests for names, aliases, enablement, and collisions.
- Exit: existing palette tests pass; catalog matches the current palette.

### Phase 1: slash trigger and no-argument commands

- Add `ParseSlashHead` and lookup.
- Add command mode to `Completions`.
- Change `/` to insert and open autocomplete.
- Dispatch no-argument commands on selection and submit.
- Unknown slash falls through.
- Exit: `/help`, `/sessions`, `/new`, `/models`, `/themes`, `/compact`
  work; mid-prompt `/` is literal.

### Phase 2: dynamic commands and arguments

- Add custom command, MCP prompt, and skill entries to the catalog.
- Map trailing text to declared arguments.
- Add `Prefill` and open the arguments dialog when required values are
  missing.
- Exit: `/foo`, `/user:foo`, `/server:prompt`, and `/skill` work.

### Phase 3: raised block primitive

- Extract `chat.Block`.
- Add the agent color helper.
- Add pending and hover states.
- Use the block in the user message and, where possible, the panel.
- Exit: block tests and goldens pass; user block has agent tint.

### Phase 4: composer, footer, and queue

- Include subagents in the busy state.
- Add the subagent label.
- Add the mention/attachment label when a source exists.
- Resolve placeholders.
- Add the slash queue guard.
- Exit: footer reflects main and subagent work; no dead placeholder fields.

### Phase 5: polish and documentation

- Complete the command mapping and deferrals.
- Update goldens at wide and narrow widths.
- Update command docs and `docs/plans/opencode-parity-todos.md`.
- Exit: acceptance criteria met.

## 12. Test plan

### Unit tests

- `dialog/catalog_test.go`
  - `TestCatalogSlashNames`: every P0 command has the expected slash name.
  - `TestCatalogAliases`: aliases resolve and are filterable.
  - `TestCatalogCollisions`: built-in > project > user > MCP > skill.
  - `TestCatalogEnabled`: disabled commands are absent from both surfaces.
  - `TestCatalogCustomCommandNames`: `user:`/`project:` prefixes map to leaf
    slash names.
- `completions/completions_test.go`
  - `TestCommandModeOpen`: opens with `/name` rows.
  - `TestCommandModeFilter`: name, alias, and description matching.
  - `TestCommandSelectionNoArgs`: returns `CommandSelectionMsg` with no args.
  - `TestCommandSelectionArgs`: returns an args-capable selection.
- `model/slash_test.go`
  - `TestParseSlashHead`: name/rest splitting, whitespace, empty rest.
  - `TestSlashTriggerAtOffsetZero`: only offset 0 opens.
  - `TestSlashTriggerMidPrompt`: literal slash.
  - `TestSlashSubmitKnown`: runs a known command and clears the prompt.
  - `TestSlashSubmitUnknownFallsThrough`: sends the text as a prompt.
  - `TestSlashSubmitArgs`: passes trailing text to a custom command.
  - `TestSlashQueueGuard`: slash is not queued; busy commands warn.
  - `TestSlashBangMode`: `/` in bang mode is literal.
- `chat/block_test.go`
  - `TestBlockWidthAndPadding`: full width, heavy left rule, padding.
  - `TestBlockAgentTint`: different agents produce different rule colors.
  - `TestBlockPending`: pending dims the rule.
  - `TestBlockHover`: hover changes the rule.
- `chat/user_block_test.go`
  - Update existing focus/pending/width tests to use the primitive.

### Integration and golden tests

- `dialog/commands_palette_test.go`: palette and catalog agree; groups and
  toggles unchanged.
- `dialog/worktrees_test.go`: `/worktrees` and the palette row both open the
  picker.
- `model/composer_golden_test.go`: add captures for `/` autocomplete and the
  subagent footer at wide and narrow widths.
- `docs/tui-comparison/goldens`: update expected captures intentionally.
- Existing `mentions_test.go`, `paste_test.go`, `pending_queue_test.go`, and
  `subagent_row_test.go` must continue to pass.

### Manual matrix

- Empty prompt, `/`, type `he`, Enter.
- Mid-prompt `/`, confirm literal.
- `/new`, `/sessions`, `/models`, `/themes`, `/mcps`, `/skills`,
  `/worktrees`, `/compact`, `/editor`.
- Custom command with and without arguments.
- MCP prompt with arguments.
- Skill by name.
- Unknown `/does-not-exist` sends as a prompt.
- Slash while the agent is busy.
- Slash in bang mode.
- Ctrl+P parity for the same commands.
- Footer with main agent busy, subagents only, and both.
- Wide and narrow terminals (44-column boundary).

## 13. Acceptance criteria

- [ ] `/` at prompt offset 0 inserts `/` and opens inline command
  autocomplete; `/` elsewhere is literal.
- [ ] Ctrl+P still opens the palette, and both surfaces list the same
  enabled commands.
- [ ] Typing filters commands by name, alias, and description.
- [ ] Enter on a no-argument command runs it and clears the prompt.
- [ ] Enter on an argument command inserts `/name ` or runs it with trailing
  text; missing arguments open the arguments dialog.
- [ ] `/exit`, `/help`, `/sessions`, `/new`, `/models`, `/themes`, `/mcps`,
  `/skills`, `/worktrees`, `/compact`, and `/editor` behave like their
  palette equivalents.
- [ ] Custom markdown commands, MCP prompts, and skills are reachable by
  slash.
- [ ] Unknown slash text is sent as a normal prompt.
- [ ] Slash commands are not queued; busy commands warn.
- [ ] The user block is a reusable primitive with agent tint, pending
  dimming, and hover.
- [ ] The footer shows subagent activity while the main agent is idle.
- [ ] The mention/attachment label appears only when a source exists.
- [ ] No dead placeholder fields remain.
- [ ] Golden captures pass at wide and narrow widths.
- [ ] `crush run` and the server/RPC surface are unchanged.

## 14. Risks and mitigations

| Risk | Mitigation |
| --- | --- |
| Import cycle between `dialog`, `completions`, and `model` | Keep the registry in `dialog`; map to completion values in `model`; extract a neutral package only if a second consumer appears |
| Command name collisions | Deterministic precedence; shadowed duplicates dropped from autocomplete (`DESIGN.md` §6.3) |
| `/` breaks normal prompts or paths | Trigger only at offset 0; fall through unknown names |
| Enter conflicts between autocomplete and submit | Completions handle keys first when open; explicit precedence table |
| Multi-line prompts accidentally trigger | Parse only the first character of the whole prompt |
| Bang mode conflicts | `/` is literal in bang mode; `/` does not enter bang mode |
| Pasted text starting with `/` runs unexpectedly | Only known names run; unknown text is sent to the model; document the behavior |
| Argument mapping is ambiguous | P0 splits on whitespace, maps positionally, and opens the dialog for missing values; quote-aware parsing is a follow-up |
| Golden churn | Update captures deliberately and review the diffs |
| Palette regressions | Catalog tests assert the palette and slash lists stay in sync |

## 15. Decisions

1. "0 parity" means P0 foundational parity, not full parity.
2. One shared command registry powers both the Ctrl+P palette and typed slash
   commands.
3. `/` at prompt start inserts `/` and opens inline autocomplete; Ctrl+P
   remains the palette.
4. Port slash commands Crush already supports; defer OpenCode-only commands
   (`/pair`, `/plugins`, `/diff`, `/stats`, `/terminal`, `/btw`, `/update`,
   `/cd`, `/fork`, `/undo`, `/redo`, `/export`, `/timeline`, `/find`).
5. Expose custom markdown commands, MCP prompts, and skills through the same
   slash registry.
6. Unknown slash text falls through and is sent as a normal prompt.
7. No server/RPC changes for P0; `crush run` slash support is out of scope.
8. The registry lives in `internal/ui/dialog` (or a neutral package using
   closures) to avoid import cycles with `dialog.Action`.
9. Extend `completions.Completions` with a command mode rather than adding a
   second popup.
10. Add a reusable raised-block primitive with agent categorical tint; chips
    and images remain P1 item 18.
11. The footer gains an editor-context label only if a source exists. Crush
    has no IDE editor-context integration, so use a mention/attachment label
    or defer.
12. Keep the existing System/User/MCP palette tabs, built from the shared
    catalog.

## 16. Open questions

1. Should aliases render as separate autocomplete rows (OpenCode) or remain
   filter-only (Crush palette convention)? Proposal: filter-only.
2. Should `/clear` map to new session or clear the current transcript?
   Proposal: map to `/new`, matching Crush's existing palette alias.
3. Should `/variants` map to reasoning effort/thinking in P0? Proposal:
   optional, because it is provider-dependent.
4. Should a known no-argument command typed and submitted with the popup
   closed run, or fall through like OpenCode's argument-only submit path?
   Proposal: run it. This is a deliberate robustness divergence.
5. Should the queued dock use the block primitive? Proposal: only if the
   single-row height is preserved.
6. Should pasted text beginning with a known slash command run? Proposal:
   yes, because the trigger is text-based; document it.
7. Should `/exit` open the quit confirmation dialog or quit immediately?
   Proposal: use the palette Quit action for parity with Ctrl+P.

## 17. References

### Crush

- `internal/ui/model/keys.go`: `Commands` and `Editor.Commands` bindings.
- `internal/ui/model/ui.go`: key handling, `openCommandsDialog`, custom
  command and MCP dispatch, `renderEditorView`, `sendMessage`.
- `internal/ui/model/composer.go`: metadata and footer.
- `internal/ui/model/pills.go`: queued dock.
- `internal/ui/model/subagents.go`: `runningSubAgents`.
- `internal/ui/dialog/commands.go`: palette tabs, groups, item building.
- `internal/ui/dialog/commands_item.go`: aliases and filtering.
- `internal/ui/dialog/actions.go`: actions and argument fields.
- `internal/ui/completions/completions.go`: popup, items, selection.
- `internal/ui/chat/user.go`: raised user block.
- `internal/ui/chat/panel.go`: reusable panel primitive.
- `internal/ui/styles/styles.go`, `quickstyle.go`: `Messages.Block*`.
- `internal/commands/commands.go`: custom commands, MCP prompts, skills.

### OpenCode

- `packages/cli-rs/crates/tui/src/app.rs:771-804`: app command registry.
- `.../routes/session/actions.rs:76-117`: session commands and slash.
- `.../features/system_commands.rs:16-60`: system commands and slash.
- `.../prompt/editor.rs:1121-1127`: editor and skills slash.
- `.../prompt/autocomplete/mod.rs:495-497`: offset-0 slash trigger.
- `.../prompt/autocomplete/mod.rs:1120-1155`: command items and aliases.
- `.../prompt/submit.rs:51-66`, `:430-448`: slash submit and head parsing.
- `.../dialogs/palette.rs:16-24`: palette sharing.
- `.../routes/session/messages/user.rs:40-135`: raised user block and agent
  color.
- `.../prompt/metadata.rs:189-294`: metadata layout.
- `.../routes/session/queued.rs`: queued prompts.

### Related plans and TODO

- `docs/plans/opencode-parity-todos.md`: session-screen items 13, 14, 18, and the P1/P2 backlog.
- `docs/plans/provider-registration-migration.md`: plan style reference.
- `docs/tui-comparison/goldens`: golden captures.
