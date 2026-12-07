> **Authority:** `docs/design/DESIGN.md`. This is a dated capture log,
> not a design or status source; stale observations below are kept only as
> evidence.

# Crush vs OpenCode TUI — comparison and improvement plan

Date: 2026-11-30

## Scope and method

- **Crush**: the checked-out source at `github.com/charmbracelet/crush` (build
  `v0.104.1-0.202611292122...`), plus a real capture of the initial screen.
- **OpenCode**: shipped binary `opencode v2.4.3` (new default TUI look since
  v2.4.0), official v2 docs/source at `opencode.ai/v2/docs` and the
  `anomalyco/opencode` v2.4.3 tag, plus a real capture of the initial screen.
- **Captures**: both apps were launched in an isolated ConPTY at 110×34 via a
  throwaway harness (`github.com/charmbracelet/x/xpty`), the ANSI stream was
  replayed into a final-screen grid, then rendered with
  `freeze` (Charmbracelet). See [Validation harness](#validation-harness).
- **Judging**: semantic (LLM-as-judge), lenient on whitespace/formatting and
  strict on content presence, hierarchy, and absence of broken characters.

**Honest limitations:** the captured frames are the *initial/onboarding*
screens, not a busy chat transcript. Windows ConPTY mangles a few non-ASCII
glyphs and the grid replay leaves minor artifacts (underlines, one stray green
bar). Claims about chat behaviour therefore come from source/docs review, not
from the screenshots. All such claims are attributed below.

## 1. Validation results (initial screens)

Custom criteria `agent-tui-initial`:

1. Brand/identity visible
2. Clear input/composer with placeholder or search field
3. Working directory / project context visible
4. Discoverable next actions (key hints)
5. Version or model/agent information visible
6. Clear visual hierarchy and separation
7. No broken characters or gross rendering artifacts

### Crush — `crush-onboarding.png`

| # | Requirement | Verdict | Evidence |
| --- | --- | --- | --- |
| 1 | Brand | PASS | Gradient `CRUSH` wordmark and `Charm™` badge |
| 2 | Input | PASS | `> Find your fave` provider/model search |
| 3 | CWD | FAIL (expected) | Onboarding screen; cwd is shown in chat header/sidebar per source |
| 4 | Key hints | PASS | `enter confirm · ↑/↓ choose` |
| 5 | Version/model | PASS | `v0.104.1-0.202611292122…` and model list |
| 6 | Hierarchy | PASS | Logo band, prompt block, tabbed list, help line |
| 7 | Artifacts | WARN | Capture-pipeline artifacts (mangled glyphs, stray bar) |

**Overall: PASS** (with capture warnings).

### OpenCode — `opencode-home.png`

| # | Requirement | Verdict | Evidence |
| --- | --- | --- | --- |
| 1 | Brand | PASS | `opencode` logo |
| 2 | Input | PASS | `Ask anything… "What is the tech stack of this project?"` |
| 3 | CWD | PASS | `…/AppData/Local/Temp/opencode/opencode-cwd` |
| 4 | Key hints | PASS | `shift+tab agents`, `ctrl+p commands` |
| 5 | Version/model | PASS | `Build · Hy4 flash Free · OpenCode` in composer metadata, `2.4.3` bottom right |
| 6 | Hierarchy | PASS | Logo panel, bordered composer, hint row, version footer |
| 7 | Artifacts | WARN | Same capture-pipeline caveat |

**Overall: PASS** (with capture warnings).

**Read-out:** both initial screens are clean and self-explanatory. OpenCode
front-loads more *context* (cwd, current agent/model, version) before the first
message; Crush's first-run screen is a focused provider/model chooser, which is
arguably better onboarding but gives no project context until chat starts.

## 2. Side-by-side comparison

Sources for OpenCode columns: [TUI](https://opencode.ai/v2/docs/cli/tui),
[keybinds](https://opencode.ai/v2/docs/cli/keybinds),
[config](https://opencode.ai/v2/docs/cli/config),
[themes](https://opencode.ai/v2/docs/themes),
[permissions](https://opencode.ai/v2/docs/permissions),
[changelog v2.4.3](https://opencode.ai/changelog/v2.4.3).
Crush columns reference repository paths.

| Area | Crush | OpenCode v2.4.3 | Edge |
| --- | --- | --- | --- |
| **Layout** | 6 regions: header (compact only), chat, pills, editor, right sidebar (32 cols), status/footer. Compact mode <120×30. `internal/ui/model/ui.go:4646` | Session tab strip/rail, transcript, bordered composer with metadata row, prompt footer with live counts, optional right pane, docked/overlay sidebar >~120 cols. Degrades progressively at <44/<80/<120 cols | **OpenCode** for graceful narrow-terminal degradation; **Crush** for always-visible operational detail when wide |
| **Status information** | Header: cwd, git branch, context%, LSP errors, subagent count, credits. Sidebar: model/provider/reasoning, tokens+context%, cost, changed files, LSP, MCP, skills, channels. `header.go`, `sidebar.go` | Composer metadata: agent, auto, model, provider, variant, speed, limit. Footer: subagents/shells/scripts, tokens, context%, cost, hints. Sidebar: Context, Limit, MCP, Todo, cwd:branch | **OpenCode**: its information survives narrow terminals; Crush's disappears with the sidebar |
| **Editor** | `bubbles/v2/textarea`, grow 3–15 rows, `/` palette (empty editor), `ctrl+p` palette anywhere, `@` tiered-fuzzy file mentions, `ctrl+f` image/file, `ctrl+v` paste image, large paste → text-file attachment, history, queue, `!` bang shell with live output, external editor. `keys.go:91`, `completions/`, `history.go` | Multiline; `/`, `@` frecency mentions with `#line-range` and `@agent`/`@skill`; `!` shell; image paste/drag with up to 3 thumbnails; large paste → placeholder; per-session drafts; prompt stash; queue; `<leader>e` external editor; Enter *steers* while busy, `<leader>Enter` queues | **OpenCode** for line-range refs, drafts/stash and steer-vs-queue; **Crush** for large-paste-to-file and bang ANSI handling |
| **Permissions** | Full dialog: gradient title, danger warning, tool params, highlighted command / diff, buttons `Allow` / `Allow for Session` / `Deny`, `t` split/unified, `f` fullscreen. Dangerous requests default to **Deny**. Progressive chrome degradation. `dialog/permissions*.go` | Inline `△ Permission required` panel: `Allow once` / `Always allow` (durable project rule) / `Reject` with a **rejection reason** textarea; `ctrl+f` fullscreen; `Esc` rejects. Default policy allow-all except `.env` | **Crush** for review quality and safe defaults; **OpenCode** for low-friction inline flow and durable allow rules |
| **Diff workflow** | Unified/split diffs in transcript (width-selected) and permission dialog (`t` toggle); scroll, increment lines, syntax highlighting. `internal/ui/diffview/`, `chat/tools.go:1214` | Inline diffs in timeline plus standalone `/diff` viewer: split/unified (`v`), file tree (`b`), scope (All/Committed/Uncommitted/Last turn/Base branch) (`d`), hunk nav (`[`/`]`), mark reviewed (`m`), fullscreen (`f`) | **OpenCode** clearly ahead on review workflow |
| **Session/Task management** | Sessions dialog `ctrl+s`, new session `ctrl+n`, todo + queue pills (auto-expand on tall terminals), prompt history, subagent reports. `dialog/sessions.go`, `pills.go`, `prompt_queue.go` | Persistent tabs with unread dots, quick-switch slots `<leader>1..9`, timeline, worktrees, fork/undo/redo, per-session drafts, stash, goals, incremental find in session (v2.4.3) | **OpenCode** clearly ahead |
| **Themes** | ~8 built-ins incl. **Kanso Morning Matcha / Evening Zen**; token-based `quickStyle`; custom JSON palettes with live preview/editor; host-terminal palette detection; provider-driven themes; Nerd-font detection with letter fallbacks. `internal/ui/styles/` | ~34 built-ins; JSON token tree with hues, state colors, syntax/diff/markdown groups; global + project theme dirs; `system`/`dark`/`light` mode | **Crush** for host integration and distinct Kanso identity; **OpenCode** for breadth and system mode |
| **Keybindings** | Fixed defaults in `internal/ui/model/keys.go:91` (leader-less, `ctrl+`-heavy: `ctrl+p`, `ctrl+l`, `ctrl+s`, `ctrl+b`, `ctrl+t`, `ctrl+y`, `shift+tab`) | Every command ID remappable in `cli.json`; leader `ctrl+x` with timeout; object bindings (`event`, `preventDefault`, `fallthrough`); which-key panel | **OpenCode** clearly ahead |
| **Tool rendering** | Per-tool renderers for Bash/Edit/View/Grep/Glob/Fetch/LSP/MCP/todos/subagents; status spinner, elapsed time, live output, expand/collapse, 3-state thinking view, copy/mouse selection. `chat/` | Inline rows + block views; shell output collapsed ~10 lines with paged viewer; inline diffs with LSP diagnostics; assistant footer with `tok/s` and expandable per-step token table; up to 3 image thumbnails; errors + retry/limit notices | Roughly even; **OpenCode** has better token observability, **Crush** better thinking-view granularity |
| **UX affordances** | Mouse cell/all motion, drag/double/triple-click selection, OSC99/native/bell notifications, Kitty graphics + block fallback, Sixel detected but unused, deep render caches (frame/item/chroma), command palette with System/User/MCP tabs | Mouse by default + copy-on-select, clickable paths/URLs/tabs/diffs, draggable panes, scroll speed/anchors, animations toggle, sounds with per-event packs, OSC title, capability probing, `opencode mini` scrollback mode | **OpenCode** for sounds/animation controls and find; **Crush** for caching depth and command-palette grouping |
| **Safety** | YOLO refuses dangerous commands; Sysadmin is explicit; dangerous permissions default to Deny; hooks can pre-approve | Default allow-all except `.env`; `--auto` accepts asks; saved "Always allow" rules are durable and historically easy to miss | **Crush** |

## 3. Improvement backlog for Crush

Ordered by user-visible impact. Each item names the OpenCode idea it borrows,
the Crush files to touch, and an acceptance check that the validation harness
can verify.

### P0 — do first

1. **Always-on compact status strip in full mode.**
   *Why:* Crush's model/context/cost/cwd disappear below 120×30; OpenCode keeps
   them in the composer metadata row and footer.
   *Files:* `internal/ui/model/header.go`, `internal/ui/model/status.go`,
   `internal/ui/model/ui.go` (`generateLayout`, `Draw`), `styles/styles.go`.
   *Acceptance:* at 100×24 and 120×30, model name, mode badge, context%, cost,
   and cwd:branch are visible without opening the sidebar or details overlay.

2. **User-rebindable keybindings plus a leader layer.**
   *Why:* OpenCode's `cli.json` remapping is the single biggest TUX advantage;
   Crush's keymap is compile-time only and `ctrl+`-saturated.
   *Files:* `internal/ui/model/keys.go`, `internal/config/config.go`,
   `internal/shellconfig/` (add a `keybind` builtin alongside `provider`/`hook`),
   `docs/crushrc/`, `docs/commands/`.
   *Acceptance:* a `crushrc` snippet remaps "switch model" to a leader chord;
   help hints in `ShortHelp`/`FullHelp` reflect the override.

3. **Session tabs / quick-switch and in-session find.**
   *Why:* OpenCode's persistent tabs, unread indicators, slots and v2.4.3
   incremental find make long multi-task sessions navigable; Crush only has a
   sessions dialog.
   *Files:* `internal/ui/model/session.go`, `internal/ui/dialog/sessions.go`,
   `internal/ui/list/list.go`, `internal/ui/model/filter.go`.
   *Acceptance:* capture with three active sessions shows a tab strip with an
   unread marker; `/find` filters the transcript and highlights matches.

### P1 — high value

4. **Standalone `/diff` review viewer.**
   *Why:* Crush renders diffs well but only inline; OpenCode's viewer has hunk
   navigation, scope switching and review marking.
   *Files:* reuse `internal/ui/diffview/diffview.go`; add a dialog under
   `internal/ui/dialog/`, a command in `dialog/commands.go`, keys in `keys.go`.
   *Acceptance:* `/diff` opens a full-screen viewer; `v` toggles split/unified,
   `[`/`]` move hunks, `m` marks reviewed.

5. **Permission UX: lightweight inline mode + rejection reason.**
   *Why:* OpenCode's inline panel is less disruptive for simple shell calls;
   rejection reasons give the model actionable feedback. Crush keeps the
   superior full diff dialog for edits.
   *Files:* `internal/ui/dialog/permissions.go`, `permissions_layout.go`,
   `permissions_content.go`, `internal/permission/permission.go`, config
   `TUIOptions` in `internal/config/config.go`.
   *Acceptance:* with `options.tui.permission_style = inline`, a bash permission
   renders as a panel above the composer; `Esc` opens a reason input; dangerous
   requests still default to Deny.

6. **Editor persistence and file references.**
   *Why:* OpenCode's `#line-range` mentions, per-session draft autosave and
   prompt stash save real time.
   *Files:* `internal/ui/completions/completions.go`, `model/history.go`,
   `dialog/commands.go`, session persistence in `internal/session/`.
   *Acceptance:* `@auth.ts#20-45` inserts a file chip with that range; switching
   sessions and back restores the unfinished draft; `/stash` and `/stash pop`
   work.

7. **Motion and sound controls / accessibility.**
   *Why:* OpenCode exposes `animations` and per-event sounds; Crush has a
   `reduceMotion` setting (`DESIGN.md` §3.5.4) but no screen-reader/a11y
   affordances.
   *Files:* `internal/ui/anim/anim.go`, `internal/ui/notification/`,
   `internal/config/config.go` (`TUIOptions`), `styles/styles.go`.
   *Acceptance:* `options.tui.animations = off` stops spinners/shimmer; optional
   `notifications.sound` events; a reduced-motion mode disables fades.

### P2 — polish / hygiene

8. **Theme `system` mode and broader palette catalogue.**
   `internal/ui/styles/host_theme.go`, `themes.go`, `theme_file.go`; document the
   token reference. Acceptance: `theme.mode = system` switches with the host.

9. **Sixel image path** (capability is already detected but unused):
   `internal/ui/common/capabilities.go`, `internal/ui/image/image.go`.

10. **Replace the stub fallback tool renderer**: `DefaultToolRenderContext.RenderTool`
    in `internal/ui/chat/tools.go` currently returns
    `"TODO: Implement Tool Renderer For: …"`. Route unknown tools to
    `chat/generic.go`.

11. **Make transcript diff mode configurable**: `options.tui.diff_mode` currently
    seeds only the permission dialog; chat diffs choose split purely by width
    (`chat/tools.go:1222`). Honour the option in the transcript too.

12. **Document the missing rendering-perf note** referenced from
    `internal/ui/chat/chat.go:120` (`docs/notes/2026-05-12-chat-rendering-perf.md`).

## 4. Validation harness

The pipeline used for the screenshots in this folder:

1. **Capture** — `xpty.NewPty(110, 34)` + `windows.SetConsoleOutputCP(65001)`,
   `pty.Start(cmd)`, read raw ANSI for ~6 s, kill the process tree, write
   `<name>.ansi`.
2. **Replay** — `github.com/charmbracelet/x/ansi` parser drives a simple grid
   that handles SGR, `H/f`, `J`, `K`, cursor moves and CRLF; emit the final grid
   as linear SGR text (`<name>.linear.ansi`). This step is required because
   `freeze` ignores cursor-control sequences.
3. **Render / judge** — `freeze <name>.linear.ansi -o <name>.png` (let it size
   from the content; current `freeze` treats `-W`/`-H` as *pixel* dimensions),
   then semantic LLM judging against custom criteria.

Artifacts in this folder: `crush-onboarding.png`, `opencode-home.png`.

Reproducing on Windows requires `freeze` (`go install
github.com/charmbracelet/freeze@latest`) and a Go toolchain. On Linux/macOS
replace ConPTY with a normal PTY; the replay and freeze steps are unchanged.

## 5. Bottom line

Crush already matches or exceeds OpenCode on *depth*: tool rendering, parseable
operational detail in the sidebar, safe permission defaults, theme/host
integration, and rendering performance work. The gaps are mostly about
*information survival and configurability*: OpenCode keeps the most important
state visible in narrow terminals, lets users rebind everything, and offers
session tabs, prompt stash, a real diff-review view, and in-session find.

Recommended sequence: **P0-1 (status strip) → P0-2 (keybindings/leader) →
P0-3 (tabs/find) → P1-4 (diff viewer)**. Each can be validated with the same
capture/replay/freeze pipeline before and after the change.

## 6. Implemented: the quiet first screen

The old first-run screen (gradient billboard, provider search, tabs and a long
model list) has been replaced with a single-action landing screen. Captures:

- [`crush-zen-repo.png`](crush-zen-repo.png) — first open in a Git repo with
  `ANTHROPIC_API_KEY` in the environment.
- [`crush-zen-scratchpad.png`](crush-zen-scratchpad.png) — first open in a
  non-Git directory.

The screen is deliberately quiet: a centered spaced wordmark in a 76-column
measure, a hairline left column, the working directory and branch, one focused
composer targeting the `Ask anything…` design target (the shipped prompt
reads `What shall we build?`), a breathing readiness dot with
the current model, and a single hint row (`tab agents · ctrl+p commands` when
ready, `ctrl+l set up` with no model, `? help` when narrow, `esc interrupt`
while working) above a footer with the working directory left and the version
right. Provider search and the forced model chooser are gone;
`ctrl+l` still opens the regular model picker, and selecting a model leaves
onboarding through the existing flow.

A one-shot, off-thread probe (`internal/ui/model/first_screen_probe.go`) adds
only what is already cheaply knowable: Git cleanliness (one `git status
--porcelain`), language manifests, context files, ambient credential variables,
and — from already-memoized state — LSP/MCP status and diagnostic counts. It
renders as at most two extra quiet rows; on short terminals it collapses to a
single "whisper bar". Single-key quick starts (`d` review diff, `e` fix
diagnostics) are live only while the composer is empty.

### Deviations from the Zen Crush reference spec

The full reference describes a much broader redesign. This pass intentionally
implements only the calmer first screen:

- **Deferred:** the "Situation Room" for configured repos (recent sessions,
  suggested actions with hotkeys), the first-run setup console, OpenAI-compatible
  endpoint discovery and capability probing, the config schema changes, Plan/Build/FAST
  and AST navigation, and the inline permission gate.
- **Kept:** the 76-column measure in `docs/design/DESIGN.md` §3.3, not 96ch —
  wide terminals buy calm, not density.
- **Not implemented:** terminal capability probing (kitty keyboard, OSC-52),
  loopback TCP probes for local inference, and the sub-15ms/cross-fade claims.
  Discovery is non-blocking so the composer is focused on the first frame; a
  hard 15ms guarantee is not meaningful once network probes are involved.
- Model names in the reference are illustrative; the status line uses the
  model name resolved by the running configuration.

## 7. Implemented: the quiet model picker

Opening the picker with `ctrl+l` now keeps the same restraint as the landing
screen; it no longer starts as a form with a gradient banner.

- The dialog opens as a **list**: the search field is hidden and blurred until
  requested, so arrow keys and double-click are immediately useful. The frame
  is capped at 64 cells (a dialog width, not the first screen's 76-column
  measure).
- `/` reveals the filter; typing a letter or digit opens it with that
  character already entered. `esc` clears the query first and only closes the
  picker on a second press. The help line follows along: `esc clear` while the
  field is open, `esc exit` otherwise, with `/ filter` shown only when it is
  still available.
- The banner becomes a small `model` wordmark, a hairline rule and the
  Large/Small switch. Provider group headers use the same hairline language,
  with the `Configured` badge kept only when the full label fits. On very
  narrow terminals the title row degrades instead of wrapping and clipping
  the frame.
- Hints are quiet and explicit: `enter use`, `↑↓ choose`, `tab large/small`,
  `/ filter`, `ctrl+e reconnect` (only on a configured provider).
- Every new colour is a token in `quickStyle` (`Dialog.Models.ModelPicker`),
  so custom themes inherit the quiet look rather than hardcoded Charmtone
  colours.

Capture the picker with the key-driving flag from the
[harness](../../scripts/tui-capture/README.md):

```sh
cd scripts/tui-capture
go run . -out models.ansi -secs 20 -settle 16s -w 110 -h 34 -keys 'ctrl+l' -- /path/to/crush
go run ./render -in models.ansi -out models.linear.ansi -w 110 -h 34
freeze models.linear.ansi -o crush-quiet-models.png
```

The longer settle leaves time for the terminal capability probes before
`ctrl+l` is sent. Add `,/` to `-keys` to capture the revealed filter instead.

[`crush-quiet-models.png`](crush-quiet-models.png) is a real capture of the
result. As with the other frames, grid replay leaves a few artifacts where the
landing screen's hints show through the transparent dialog frame; the layout
and key hints are the evidence here, not pixel fidelity.

## 8. Verified against the redesign strategy

Captures at 110×34 from the [harness](../../scripts/tui-capture/README.md).
These are dated observations, not proof that the full brief shipped; compare
them with the layouts in `docs/design/DESIGN.md` §3.3–3.4.

| Surface | Target (brief) | Capture |
| --- | --- | --- |
| Landing | One spine, small wordmark, context line, quiet input, one status/hint row, wd/version footer | [`design-landing.png`](design-landing.png) — wordmark and `scratchpad · … · no git checkpoints` on one axis, the `Ask anything…` design target, status `●  Coder · Claude Sonnet 4.6`, hints `tab agents  ·  ctrl+p commands` (ready), `ctrl+l set up` (no model), `? help` (narrow), `esc interrupt` (working), footer with the working directory left and the version right |
| Model picker | Titled, slot control, current marker, complete hint bar | [`design-picker.png`](design-picker.png) — `model ── ◉ Large Task ○ Small Task`, `●` on the current row, `enter use   esc exit   ↑↓ choose   tab large/small` with no ellipsis |
| Commands palette | Grouped, one right-column meaning, on/off values, risk states | [`design-palette.png`](design-palette.png) — Session/View/Agent/Project groups; shortcuts, `on`/`off` and `›` each own their row's right column; yolo/sysadmin read `off` |
| Sub-dialog | Breadcrumb trail, esc back one level | [`design-breadcrumb.png`](design-breadcrumb.png) — palette → Themes renders `Commands › Themes` |

The scrim is visible in the dialog captures: the landing column under the
panel reads as a dimmed wash, with the panel's own rows crisp. Captures used
fresh state directories with a credential in the environment, and the keys
`ctrl+l`, `ctrl+p`, and `ctrl+p,t,h,e,m,e,enter` respectively.

### Defects the capture pass found and fixed

1. **Truncated hint bars.** The picker's help line ended in `…`
   (`tab large/small …`). `shortHelpLine` now drops hints from the right by
   priority and separates keys and labels with three spaces, as specified.
2. **Breadcrumbs never appeared in the real app.** `ActionOpenDialog` closed
   the palette before opening the child, so the overlay stack had no parent.
   The palette now stays underneath: the child shows the trail and `esc`
   returns one level to the palette.
3. **Bleed-through in captures.** The replay ignored ECH (`CSI X`), the
   sequence used to erase runs of cells under a dialog, so old scene glyphs
   survived in the final grid. The replay now handles `X`. The scrim also
   writes real spaces rather than empty cells, so erased cells carry a
   character in the stream. The harness now kills with SIGKILL so the exit
   banner cannot become the captured final frame.

**Known artifact:** in frozen PNGs the selected row's fill can appear to
continue past the dialog border. The replay emits SGR `49` (default background)
at that border — `freeze` ignores `49`, so the preceding fill colour persists
in the image. The stream is correct; a terminal renders the border reset.

Unchanged from the brief by design: the dialogs keep their rounded frames
(tonal surfaces plus a quiet border reads better on a terminal than borderless
rectangles), the exit banner keeps its farewell copy (the brief objected to a
farewell *on arrival*), and the `ctx n%` status content lives in the chat
header rather than a second status row.
