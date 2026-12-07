# Home Screen Refinements (DESIGN §3.3, Phase 1) — Implementation Plan

> **Design authority:** `docs/design/DESIGN.md` §3.3 and §5. This is an
> execution record; "Phase 1" here means H1 in the DESIGN.md glossary.

> Status: Implemented. All tests/goldens regenerated and green.
>
> Source of truth: `docs/design/DESIGN.md` §3.3 (lines ~458–530).
> Architecture rules: `internal/ui/AGENTS.md`, root `AGENTS.md`, plan rules
> in `docs/plans/README.md`.
>
> Supersedes the Phase 1 section (tasks 1.1–1.7) of
> `docs/plans/redesign-home-session-composer.md`, which exists only in the
> dangling commit `a79eb9f4` (not on any branch). Line references are to
> HEAD `4a05f47a`; re-grep before editing if HEAD drifts.

## 1. Objective

Land the home-screen half of the UI redesign (DESIGN §3.3):

1. **Footer** bottom-anchored: working directory left, version right,
   replacing `ctrl+p commands · ctrl+c quit`. Narrow terminals keep one side.
2. **Single status line while working**: model chip and busy line collapse
   into one row (`◜ working · 12s` shape), with one hint row beneath.
3. **Context line drops strictly below 44 terminal columns** (terminal
   width 44 keeps it, 43 drops it); add `firstScreenTinyWidth = 44` and
   gate on the terminal width `m.width`, not the content width.
4. **Wordmark** centered and spaced: `c r u s h` (currently left-padded
   `crush`).
5. **Resume line removed at all widths**, along with the unused probe
   fields `LastSessionTitle` / `LastSessionAge` and their population.
6. **No regressions**: reduced motion, transparent background,
   onboarding / no-model / connecting / ready / working states, narrow
   layout, and the home goldens' overall structure must hold.

## 2. Scope

### Included

- `internal/ui/model/first_screen.go` — footer, status/hint rows, wordmark,
  context-line gate, resume-block deletion, `firstScreenTinyWidth`.
- `internal/ui/model/first_screen_probe.go` — delete
  `LastSessionTitle`/`LastSessionAge` fields + the `ListSessions`
  population block + the now-unused `go-humanize` import.
- `internal/ui/model/first_screen_redesign_test.go` and
  `first_screen_probe_test.go` — rewrite/extend per §6.
- `docs/tui-comparison/goldens/home-80.txt`, `home-140.txt` — regenerate.
- `docs/audit/artifacts/landing_80x24.txt`, `landing_120x40.txt`,
  `landing_40x15.txt` — regenerate and commit. These are tracked, and
  `TestVisualAuditLanding` is not flag-gated, so every
  `go test ./internal/ui/...` run rewrites them; after the home change they
  carry the new wordmark, split chip/hint rows, and footer.

### Explicit non-goals

- Session screen, composer, popups, dialogs, motion/animation, keys,
  `ctrl+x` prefix, delegation tree — all out of scope (later phases of
  the dangling `redesign-home-session-composer.md` plan).
- No style-token changes: `styles.Styles.FirstScreen` and the
  `quickstyle.go` FirstScreen block already contain every token this work
  needs (`Wordmark`, `ContextParent`, `Status`, `Dot`, `HintKey`,
  `HintText`, `Warn`, `Notice`). Do not touch `styles/` at all.
- No layout/`ui.go` changes: `homeFooter` is already drawn into
  `layout.status` (`internal/ui/model/ui.go:4240`), which is
  bottom-anchored; `firstScreenView`/`firstScreenEditorView` already draw
  into `layout.main`/`layout.editor`.
- No `humanize` dependency removal from `go.mod` — it is still used by
  `internal/ui/dialog/sessions_item.go:83`.
- No DESIGN mockup re-derivation: the 80/140-col ASCII mockups in
  §3.3.2/§3.3.3 are illustrative; implement the six required outcomes
  above, not a byte-for-byte mockup match (the mockups' exact indentations
  already differ from the shipped column axis).

## 3. Existing Architecture

### 3.1 Relevant files

| Area | File |
| --- | --- |
| Home render | `internal/ui/model/first_screen.go` (383 lines) |
| Probe | `internal/ui/model/first_screen_probe.go` |
| Tests | `internal/ui/model/first_screen_redesign_test.go`, `first_screen_probe_test.go` |
| Goldens | `internal/ui/model/home_golden_test.go` → `docs/tui-comparison/goldens/home-80.txt`, `home-140.txt` |
| Draw wiring | `internal/ui/model/ui.go:4172-4243` (home Draw), `:4996-5010` (home layout), `:4929+` (`generateLayout`) |
| Styles | `internal/ui/styles/styles.go:140-159` (`FirstScreen`), `internal/ui/styles/quickstyle.go:819-838` (tokens) |
| Version | `internal/version/version.go:12` (`Version = "devel"`) |
| Path helper | `internal/home/home.go:57` (`Short`) |

### 3.2 Gap analysis (HEAD `4a05f47a` vs DESIGN §3.3)

| DESIGN | Requirement | Current code | Gap |
| --- | --- | --- | --- |
| 3.3.1 item 7 | Footer = wd left, version right | `first_screen.go:359-383` `homeFooter` renders `ctrl+p commands · ctrl+c quit` (narrow: `ctrl+p`) | Wrong content; no version, no wd; never truncates, so a long directory overflows the status rect at both narrow and wide widths |
| 3.3.1 item 2 | Wordmark `c r u s h` centered | `first_screen.go:206` `pad + s.Wordmark.Render("crush")` — left-padded on the axis | Not spaced, not centered |
| 3.3.1 "Nothing else" | No resume line | `first_screen.go:219-227` renders `resume "<title>" · age · ctrl+s` when probe data exists | Line must go; fields are otherwise unused |
| 3.3.1 item 5 / 3.3.4 | One status line while working | `first_screen.go:347-350` appends **chip** (`:237-266`) **and** `firstScreenBusy` (`:271-281`) as two rows | Two rows; chip also carries a right-hand `ctrl+l switch` key not in the DESIGN status line |
| 3.3.4 | Hint table (no-model / connecting / ready / working / narrow) | Hints are: chip's right key (`ctrl+l switch`/`set up`), quick-starts row (`first_screen.go:207-218`, ≥60 cols), footer keys | No single hint row; ready state has no `tab agents`; working has no `esc interrupt`; narrow has no `? help` |
| 3.4.15 rule 7 | Context line drops below 44 terminal cols, `==44` keeps | `first_screen.go:206` always renders context; only `firstScreenNarrowWidth = 60` (`:32`) exists | No 44-col gate; no `firstScreenTinyWidth`; context is currently ungated |
| probe | Remove dead resume fields | `first_screen_probe.go:26-27` fields, `:95-103` population via `ListSessions` | Dead after resume-line removal |

Consumers to keep working (no behavior change intended):

- `firstScreenQuickStarts` / `d`/`e` quick-start keys
  (`first_screen_probe.go:108-119`, `ui.go:3697-3701`) — stays gated at
  `width >= firstScreenNarrowWidth`.
- `firstScreenNotice` row (`first_screen.go:351-353`) — stays last.
- `permModeCached` `!` warn prefix on the chip
  (`first_screen.go:257-259`) — stays.
- `homeDock` / `applyHomeDock` (`first_screen.go:60-101`) — untouched;
  the dock keeps rendering `firstScreenEditorView` during the first send
  (`ui.go:4215`), so the status/hint rows must keep working mid-dock.
- Reduced motion: `animClock.reduceMotion` freezes `homeFrame`, so the
  arc glyph sits still (`first_screen.go:292-295`, test
  `TestReduceMotionFreezesClockAndDock`). HEAD's `ensoArcFrame` has **no**
  `reduceMotion` branch — do not add one (that belongs to a different,
  out-of-scope change; see §9 risk R1).

### 3.3 Prior art — dangling commits (verified, recover them)

A dangling chain exists, none of it an ancestor of HEAD and on no branch
(`git branch -a --contains <sha>` is empty for all):

```
4c2d4c7f (ancestor of HEAD; relevant files byte-identical to HEAD)
  └─ a79eb9f4 docs: add redesign home/session/composer implementation plan
      └─ 2fb83e36 feat(ui): thread delegation flag into transcript building   (out of scope)
          └─ 271e4c8c fix(ui): freeze spinners to static state glyphs        (out of scope)
              └─ fa0ec77e fix(ui): render static tool spinners …            (out of scope)
                  └─ 1e441362 feat(ui): add ctrl+x prefix key state machine  (out of scope)
                      └─ 38dbbeb9 feat(ui): center spaced wordmark and drop resume line   ← recover
                          └─ 63dd8e8c feat(ui): refine home status line, hints, and footer ← recover
```

Verified with `git diff 4c2d4c7f HEAD` (empty for `first_screen.go`,
`first_screen_probe.go`, `styles.go`, `quickstyle.go`,
`first_screen_redesign_test.go`, `first_screen_probe_test.go`;
`home_golden_test.go` differs only by an added `t.Parallel()`) and with
`git apply --check`:

| Patch | Result against HEAD |
| --- | --- |
| `git show 38dbbeb9` (4 files: `first_screen.go`, `first_screen_probe.go`, `first_screen_probe_test.go`, `first_screen_redesign_test.go`) | **Applies clean** |
| `git show 63dd8e8c -- internal/ui/model/first_screen.go` **after** 38dbbeb9 | **Applies clean** |
| `git show 63dd8e8c -- internal/ui/model/first_screen_redesign_test.go` | **One hunk fails**: the final hunk (`@@ -284,3 +287,51 @@`) uses `TestReduceMotionRendersStaticArcGlyph` as trailing context; that test was added by the out-of-scope intermediate commits and does not exist at HEAD (file ends at line 257 with `TestConnectingClearsWhenTheAgentReportsReady`). The other three hunks apply: the `internal/version` import, the footer-test rewrite, and the `"switch"`→`"commands"` assertion. |

**Decision: recover the two commits' diffs; do not copy whole files.**

> **Manual adjustment after recovery (44-column gate).** `63dd8e8c` gates
> the context line on `firstScreenView`'s `width` argument, which is the
> **content** width (`layout.main.Dx()` = terminal − 4). DESIGN §3.4.15
> means terminal columns, so after applying the patch change the single
> gated line to `if m.width >= firstScreenTinyWidth`. `firstScreenView` is
> a method on `*UI`, so `m.width` is available with no signature change
> and no `ui.go` edit. The recovered direct-call test must also set
> `ui.width` (see §4.3 and T3).

- `git show 63dd8e8c:internal/ui/model/first_screen.go` also contains the
  out-of-scope `ensoArcFrame` `reduceMotion` branch (from `271e4c8c`),
  which would change reduced-motion behavior beyond Phase 1.
- The full `redesign_test.go` from `63dd8e8c` contains
  `TestReduceMotionRendersStaticArcGlyph`, which **fails** at HEAD
  (`&UI{reduceMotion: true}` → `ensoArcFrame()` returns `◜`, not `◐`).

Recovery recipe (verified by `git apply --check`, then reverted):

```sh
git show 38dbbeb9 | git apply                              # clean
git show 63dd8e8c -- internal/ui/model/first_screen.go | git apply   # clean after step 1
git show 63dd8e8c -- internal/ui/model/first_screen_redesign_test.go | git apply --reject
# -> applies hunks 1-3 (import, footer-test rewrite, "switch"->"commands");
#    the final hunk (.rej) must NOT be applied. `git apply --reject` exits
#    non-zero and leaves `.rej`/`.orig` files: ignore that exit status, keep
#    the three applied hunks, delete the `.rej`/`.orig` files, then append
#    the new tests manually at EOF of
#    first_screen_redesign_test.go (see §6 task T3).
```

`a79eb9f4` (the full 5-phase plan doc) is **not** recovered by this plan;
only Phase 1 is in scope. Note its existence in the handoff for whoever
plans later phases.

## 4. Technical Design

All changes live in `internal/ui/model/first_screen.go` plus the probe
file and tests. No new files, no style tokens, no `ui.go` edits.

### 4.1 Footer → working directory + version (`homeFooter`)

Replace the key-bar body (`first_screen.go:359-383`) with:

```go
left := "  " + s.ContextParent.Render(home.Short(m.com.Workspace.WorkingDir()))
if width < firstScreenNarrowWidth {
    return ansi.Truncate(left, width, "…")
}
right := s.HintKey.Render(version.Version) + "  "
rightW := ansi.StringWidth(right)
avail := width - rightW - 1
if avail < 1 {
    // Too narrow for the version, a gap, and any directory: keep the
    // directory only rather than overflow the status rect.
    return ansi.Truncate(left, width, "…")
}
left = ansi.Truncate(left, avail, "…")
gap := max(1, width-ansi.StringWidth(left)-rightW)
return left + strings.Repeat(" ", gap) + right
```

- Add import `github.com/charmbracelet/crush/internal/version`.
- Keep the `width <= 0` guard and the doc comment (rewrite the comment to
  describe wd-left/version-right).
- Narrow threshold stays `firstScreenNarrowWidth` (60): `< 60` keeps only
  the directory; `>= 60` shows both sides. This satisfies "narrow
  terminals keep one side".
- **Overflow policy (ANSI-aware, per `internal/ui/AGENTS.md`)**: the
  footer must never exceed `width`, so the left directory is truncated
  with `github.com/charmbracelet/x/ansi`, not sliced by bytes.
  - Narrow (`width < 60`): `ansi.Truncate(left, width, "…")`; no version.
  - Wide (`width >= 60`): reserve the rendered version width plus at
    least one gap column, truncate the directory to
    `width - ansi.StringWidth(right) - 1` with `…`, then set
    `gap = max(1, width - leftW - rightW)`. The version is therefore
    always visible and flush right; total rendered width is exactly
    `width`.
  - Defensive fallback: if `avail < 1` (no room for the version plus a
    gap plus any directory), drop the version and return the truncated
    directory only. Unreachable for the current `"devel  "` right side at
    `>= 60`, but keeps the function safe if the version string grows.
  - Truncation cuts the **tail** of the path, so on a genuinely long path
    the leaf may be hidden while the head survives. `firstScreenContext`
    instead elides the parent and keeps the leaf; that difference is
    accepted here (see Q5).
- Already bottom-anchored: drawn into `layout.status` at `ui.go:4240`
  after `m.status.SetHideHelp(isHome)`; no layout change.
- Decision (matches `63dd8e8c`): left starts at absolute column 2, not on
  the home column axis. The DESIGN mockups show ~column 3; the one-column
  difference is cosmetic and the prior art's two-space indent is what the
  recovery tests assert. Do not "fix" it to the axis.
- `version.Version` is `"devel"` under `go test` (ldflags unset; `init()`
  keeps the default when build info says `(devel)`), so goldens are
  deterministic.

### 4.2 Single status line + hint row

Split the current chip into three pieces in `first_screen.go`:

1. **`firstScreenChip(column int)`**: keep the `column` argument only to
   select the narrow (model-only) status; drop the right-hand key/gap
   logic. Returns only `glyph + "  " + status-text`, with the `! ` warn
   prefix when `permModeCached() != PermissionModeNormal`. State mapping
   unchanged: connecting → arc frame + `"connecting"`; model present →
   `ensoFull` + `<Agent> · <model>` (agent prefix omitted when
   `model.Agent` is empty, or when `column < firstScreenNarrowWidth`,
   which matches the 3.3.4 Narrow row's model-only status); else
   `ensoOpen` + `"no model yet"`; `homeConnectFrames > 0` forces
   `ensoHalf`. The ready status mirrors DESIGN §3.3.4: render
   `titlecase(model.Agent) + " · " + firstScreenModelName(model)` as one
   `s.Status.Render` string (e.g. `Coder · Claude Sonnet 4`).
   `titlecase` already exists (`composer.go:350`) and `model.Agent` is
   populated by `workspace.AgentModel`; no new dependency. DESIGN's
   `Build` is illustrative; the codebase's agent display name is
   `titlecase(Agent)` (`Coder`/`Plan`), consistent with the composer
   metadata (`composer.go:101`).
2. **`firstScreenHints(column int)`** — new function, the one hint row per
   DESIGN 3.3.4 (state table), in this precedence order:

   | Condition | Hint |
   | --- | --- |
   | `m.isAgentBusy()` | `esc interrupt` |
   | `m.homeConnecting` | *(none — empty string)* |
   | `column < firstScreenNarrowWidth` | `? help` |
   | `m.selectedLargeModel() == nil` | `ctrl+l set up` |
   | otherwise (ready) | `tab agents  ·  ctrl+p commands` |

   Render each key with `s.HintKey` and verbs/`·` with `s.HintText`,
   reusing the local `key(k, verb)` closure pattern already in
   `homeFooter`. At most two hints — the table never yields more. The
   table is a strict precedence: because `isAgentBusy()` is checked
   first, a busy narrow screen (e.g. column 50) shows `esc interrupt`,
   not `? help`.
3. **`firstScreenEditorView`** (`:347-353`): replace the chip+busy
   append with:

   ```go
   if m.isAgentBusy() {
       lines = append(lines, textPad+m.firstScreenBusy())
   } else {
       lines = append(lines, textPad+m.firstScreenChip(column))
   }
   if hints := m.firstScreenHints(column); hints != "" {
       lines = append(lines, textPad+hints)
   }
   if m.firstScreenNotice != "" {
       lines = append(lines, textPad+s.Notice.Render(m.firstScreenNotice))
   }
   ```

   While working the screen now shows exactly one status row
   (`◜  working  12s` via unchanged `firstScreenBusy`, `:271-281`) plus
   the `esc interrupt` hint — the chip is gone for that frame, which is
   the "collapse into one row" requirement. `firstScreenBusy` itself is
   unchanged; DESIGN's `·` separator between `working` and the elapsed
   time is rendered as two spaces by prior art — keep prior art (tests
   assert `Contains`, not exact spacing; see §9 R4).

Column budget check (non-narrow, idle): `1 pad + H textarea + 1 pad +
1 chip + 1 hints = H+4` = `firstScreenEditorMargin`-based editor height
(`ui.go:5000` `homeEditorHeight = textarea.Height()+4`), so the hint row
exactly fills the previously spare row. Busy: same count. Idle+notice
overflows by one row — pre-existing for busy+notice at HEAD; Ultraviolet
draws clip to the rect, so the notice may be clipped, never wrapped (see
§9 R3).

### 4.3 `firstScreenTinyWidth = 44` and the context-line gate

- Add `firstScreenTinyWidth = 44` to the const block (`:24-33`), next to
  `firstScreenNarrowWidth`.
- In `firstScreenView` (`:198-230`), build the wordmark line first, then
  gate the context line:

  ```go
  lines := []string{"", <centered wordmark line>}
  if m.width >= firstScreenTinyWidth {
      lines = append(lines, "", pad+m.firstScreenContext())
  }
  if width >= firstScreenNarrowWidth {
      // quick-starts row unchanged
  }
  ```

- **Decision — 44 means terminal columns** (DESIGN §3.4.15). Gate on the
  terminal width `m.width`, not on `firstScreenView`'s `width` argument
  (which is `layout.main.Dx()` = terminal width − 4; `ui.go:4975-4981`).
  `firstScreenView` is a method on `*UI`, so use `m.width` directly — no
  signature change, no `ui.go` edit. Change the recovered line (which
  reads `if width >= firstScreenTinyWidth`) to
  `if m.width >= firstScreenTinyWidth`.
- **Boundary**: `m.width == 44` (content width 40) keeps the context line;
  `m.width == 43` (content width 39) drops it. Tests must set `ui.width`
  to the terminal width and call `firstScreenView(ui.width-4, h)`; a bare
  `firstScreenView(44, …)`/`(43, …)` call no longer exercises the gate
  because the gate reads `m.width`.
- "Extra hints drop below 44" holds transitively: the multi-hint states
  (ready two-key row, quick-starts row) are gated at
  `firstScreenNarrowWidth` (60) ≥ 44, and below 60 the only hint is the
  single `? help`/`esc interrupt`. No extra gating is added at 44 beyond
  the context line — this matches `63dd8e8c`. (Alternative reading —
  suppress even `? help` below 44 — is rejected; see §9 Q2.)
- `firstScreenNarrowWidth` (60) is **unchanged** and still compares
  against the content column (as at HEAD); the 60-col semantics are out
  of scope for this plan. Only the new 44 gate uses `m.width`.

### 4.4 Centered spaced wordmark

In `firstScreenView` (replacing `:203-206`):

```go
offset, column := firstScreenMetrics(width)
pad := strings.Repeat(" ", offset+firstScreenAxisIndent)
wordmark := "c r u s h"
leftPad := max(0, (column-ansi.StringWidth(wordmark))/2)
lines := []string{"", strings.Repeat(" ", offset+leftPad) + s.Wordmark.Render(wordmark)}
```

Centered within the home **column** (not the raw terminal). For the
direct call `firstScreenView(80, h)` used by the test,
`firstScreenMetrics(80)` returns `column=76, offset=2`; the 9-cell
`c r u s h` gets `leftPad=(76-9)/2=33`, so the line has
`2 + 33 = 35` leading spaces and starts at absolute column
`main.Min.X (2) + 35 = 37`, matching the DESIGN mockup's visual center
closely. (Production passes `layout.main.Dx()` = terminal − 4 as this
`width`, so the golden coordinate at an 80-column terminal is computed
from 76, not from the 80-cell direct-call example.)

### 4.5 Remove the resume line and probe fields

- Delete `first_screen.go:219-227` (the `LastSessionTitle` block inside
  the `width >= firstScreenNarrowWidth` branch) — recovered with 38dbbeb9.
- `first_screen_probe.go`: delete the `LastSessionTitle`/`LastSessionAge`
  struct fields (`:26-27`) and the `ListSessions` population block
  (`:95-103`); drop the `github.com/dustin/go-humanize` import. Keep the
  `ctx`/`cancel` (still used by `exec.CommandContext`) and `time` (still
  used by the 2s timeout).
- Verified no other readers: `grep -rn 'LastSessionTitle\|LastSessionAge'`
  hits only `first_screen.go`, `first_screen_probe.go`, and
  `TestHomeResumeLine` in `first_screen_redesign_test.go`.
- `probeWorkspace.ListSessions` in `first_screen_probe_test.go:28-30`
  becomes unused-but-harmless; leave it (removing it would also require
  dropping the `session` import — optional cleanup, not required).

## 5. Interfaces & Dependencies

- **New import** in `first_screen.go`: `internal/version` (only
  `version.Version`).
- **Chip signature**: keep `firstScreenChip(column int)`; the `column`
  argument now only selects the narrow model-only status. Remove the
  right-hand key/gap output (single call site `first_screen.go:347`,
  updated in the same change); no test calls it directly.
- **New method**: `(*UI) firstScreenHints(column int) string` — call site
  in `firstScreenEditorView` only.
- **New const**: `firstScreenTinyWidth = 44`, compared against the
  terminal width `m.width` (not `firstScreenView`'s content `width`).
- **Reused**: `titlecase` (`composer.go:350`) and
  `workspace.AgentModel.Agent` for the ready status prefix; no new
  dependency.
- **Removed**: `firstScreenProbe.LastSessionTitle`, `LastSessionAge`.
- **Unchanged contracts**: `firstScreenView(width, height)`,
  `firstScreenEditorView(width)`, `homeFooter(width)`,
  `firstScreenBusy()`, `firstScreenQuickStarts()`,
  `firstScreenProbeCmd()`, `firstScreenMetrics`,
  `firstScreenInputWidth`, `firstScreenFill`, `homeElapsed`,
  `ensoArcFrame`, `homeAnimating`, `startHomeDock`, `applyHomeDock`.
- **No dependency changes** in `go.mod` (`humanize` stays; used by
  `internal/ui/dialog/sessions_item.go:83`).
- Cross-section dependencies: none on composer/session/popups/motion.
  Later phases of `redesign-home-session-composer.md` (composer footer,
  hairline, groups, tree) consume this file only through
  `firstScreenEditorView`'s row order — Phase 1 does not block them
  beyond merge order in `first_screen.go`.

## 6. Implementation Tasks

Ordered; each task is individually actionable. T1–T4 can be collapsed
into the two recovered commits (see T6 commit strategy).

### T1 — Wordmark centering + resume-line removal + probe cleanup
*(recovery: `git show 38dbbeb9 | git apply` — verified clean)*

- **Files**: `internal/ui/model/first_screen.go`,
  `internal/ui/model/first_screen_probe.go`,
  `internal/ui/model/first_screen_probe_test.go`,
  `internal/ui/model/first_screen_redesign_test.go`.
- **Behavior**: wordmark renders `c r u s h` centered in the column
  (§4.4); no `resume …` line at any width; probe struct loses
  `LastSessionTitle`/`LastSessionAge` and the `ListSessions` block;
  `go-humanize` import dropped from the probe file;
  `TestFirstScreenViewScratchpad` asserts `"c r u s h"` instead of
  `"crush"`; `TestHomeResumeLine` becomes `TestHomeHasNoResumeLine`
  (asserts no `resume` and no `ctrl+s` at widths 48/80/140);
  `TestHomeWordmarkIsSpacedAndCentered` added (asserts exact leading
  spaces = `offset + (column-9)/2` at width 80).
- **Dependencies**: none (first commit).
- **Tests**: `go test ./internal/ui/model -run 'TestHome|TestFirstScreen'`.

### T2 — Status line, hint row, tiny-width gate, footer
*(recovery: `git show 63dd8e8c -- internal/ui/model/first_screen.go |
git apply` after T1 — verified clean)*

- **Files**: `internal/ui/model/first_screen.go`.
- **Behavior**: §4.1 footer, including ANSI-aware truncation of long
  directories so the version never overflows the status rect; §4.2
  chip/hints/busy single-row composition (ready status = `<Agent> ·
  <model>`, narrow = model only); §4.3 `firstScreenTinyWidth` + context
  gate. **After applying the patch, change the recovered gate line from
  `if width >= firstScreenTinyWidth` to
  `if m.width >= firstScreenTinyWidth`** so 44 means terminal columns
  (§4.3), and keep/restore the chip's `column` parameter if the patch
  dropped it, for the narrow model-only status. Doc comments updated
  (chip comment now says "status line", footer comment says
  wd-left/version-right and notes the truncation; comments capitalized,
  period-terminated, ≤78 columns per repo rules).
- **Dependencies**: T1 (patch context assumes the post-T1 file).
- **Tests**: compile + existing tests still green (redesign_test updates
  land in T3 in the same commit — see T6).

### T3 — Rewrite/extend the redesign tests
*(recovery: hunks 1–3 of `git show 63dd8e8c -- …redesign_test.go` apply —
the `internal/version` import, the footer-test rewrite, and the
`"switch"`→`"commands"` assertion; the final hunk is appended manually —
verified: only that hunk fails)*

- **Files**: `internal/ui/model/first_screen_redesign_test.go`;
  `internal/ui/model/ui_test.go` only to add an optional `dir string`
  field to `testWorkspace` (`WorkingDir()` returns `w.dir` when non-empty,
  else `/tmp/crush-test`, so existing tests are unchanged) for the
  long-path footer test.
- **Apply/land** (apply with `--reject`; its non-zero exit is expected —
  ignore it, then delete the generated `.rej`/`.orig` files):
  - Add `internal/version` import.
  - `TestHomeFooterIsGlobalAndTerse` →
    `TestHomeFooterShowsWorkingDirAndVersion`: sets
    `ui.com.Workspace = &testWorkspace{cfg: …}`; width 120 contains
    `/tmp/crush-test` and `version.Version`, does **not** contain
    `commands`/`quit`; width 40 contains the dir, not the version.
  - `TestHomeChipConnectFillRendersHalfRing`: final assertion
    `"switch"` → `"commands"` (the ready hint row now carries
    `ctrl+p commands`; the chip no longer shows a right-hand key) and
    the filled chip asserts `ensoFull+"  Coder · Claude Sonnet"` (agent
    prefix + `·`; `homeReadyModel`'s agent is `config.AgentCoder`).
  - **Delete `TestHomeChipIsKeyedUnit`** and fold its assertions into
    `TestHomeHintsFollowStateTable`: after the chip loses its right-hand
    key, "chip is a keyed unit" no longer describes anything. Move the
    no-model case (`ensoOpen+"  no model yet"`, `ctrl+l`, `set up`, and
    not-`begin`) into the hint-table test.
  - Extend `TestHomeChipShowsConnectingArc`: keep the `connecting` and
    arc assertions, and add `require.NotContains` for `help`,
    `commands`, and `set up` (DESIGN 3.3.4: Connecting shows no hint).
  - Append at EOF (do **not** add `TestReduceMotionRendersStaticArcGlyph`):
    - `TestHomeStatusLineIsSingleRowWhileWorking` (busy view contains
      `working` + `12s`, contains neither `no model yet` nor `commands`).
    - `TestHomeHintsFollowStateTable` (no-model → `ctrl+l set up` plus
      the folded `TestHomeChipIsKeyedUnit` assertions; ready →
      `tab agents` + `ctrl+p commands`; busy → `esc interrupt`;
      narrow(50) → `? help`, no `commands`).
    - `TestHomeReadyStatusNamesAgentAndModel` (ready view contains
      `Coder · Claude Sonnet`; narrow view contains `Claude Sonnet` but
      not `Coder ·`).
    - `TestHomeDropsContextLineBelow44Columns` (set `ui.width = 44`,
      call `ui.firstScreenView(40, 19)` → contains the workspace leaf
      `crush-test`; set `ui.width = 43`, `ui.firstScreenView(39, 19)` →
      does not). This is the one place the gate reads terminal width; do
      not pass 44/43 as the `firstScreenView` argument.
    - `TestHomeNarrowBoundaryAt59And60`: set `ui.width = 64` (terminal;
      the 44 gate is not under test here). `ui.homeFooter(59)` contains
      the working directory but not `version.Version`; `ui.homeFooter(60)`
      contains both. `firstScreenEditorView(59)` renders two fewer lines
      than `firstScreenEditorView(60)` (the top and bottom surface
      padding rows drop below 60). With
      `ui.firstScreenProbe.GitStatus = "2 modified"`,
      `firstScreenView(60, 19)` contains `review diff` while
      `firstScreenView(59, 19)` does not (quick-start row gated at 60).
      These call each function with its own width argument (footer =
      status rect/terminal width in production; view/editor = content
      column), matching the existing narrow gate's content-width
      comparison.
    - `TestHomeBusyHintWinsAtNarrowWidth`: set
      `ui.agentBusyCache.set(true)` and
      `ui.homeBusySince = time.Now()`; `firstScreenEditorView(50)`
      contains `esc interrupt` and `working`, and does **not** contain
      `? help` (busy precedence beats the narrow hint).
    - `TestHomeFooterTruncatesLongWorkingDir`: set
      `ui.com.Workspace = &testWorkspace{cfg: ui.com.Workspace.Config(),
      dir: longDir}` where `longDir` is a ~120-column path (e.g.
      `/opt/` + `strings.Repeat("very/deep/nested/", 8) + "project"`).
      Narrow: `ansi.Strip(ui.homeFooter(40))` has
      `ansi.StringWidth <= 40`, contains `…`, and not
      `version.Version`. Wide: `ansi.Strip(ui.homeFooter(60))` (and
      `homeFooter(120)`) has `ansi.StringWidth <= 60` (resp. `<= 120`),
      contains `version.Version`, and ends with `version.Version + "  "`
      (the version stays visible and flush right, never pushed
      off-screen).
- **Dependencies**: T1, T2 (tests compile against new signatures).
- **Tests**: `go test ./internal/ui/model -run 'TestHome|TestFirstScreen'`.

### T4 — Golden and visual-audit artifact refresh

- **Goldens**: `docs/tui-comparison/goldens/home-80.txt`,
  `home-140.txt`.
- **Behavior**: regenerate only the home cases with
  `go test ./internal/ui/model -run 'TestUIGoldenCaptures/home' -update-ui-goldens`
  and **review the diff**. Expected changes:
  - wordmark line moves to the centered position (`c r u s h`);
  - chip line gains the agent prefix and `·`
    (`●  Coder · Claude Sonnet 4` for the golden's
    `config.AgentCoder` + `CatwalkCfg.Name`) and loses the right-aligned
    `ctrl+l switch`;
  - a new hint row (`tab agents  ·  ctrl+p commands`) appears directly
    under the chip, filling the previously spare editor row at 80×24
    (at 140×40 it shifts the blank rows below, not the footer);
  - footer becomes `  /tmp/crush-test` … `devel  ` (left at col 2,
    version flush-right with two trailing spaces);
  - session-* goldens must be **unchanged** (chat state does not use
    `homeFooter`). The `/home` filter excludes them; confirm with
    `git diff --exit-code -- docs/tui-comparison/goldens/session-*`
    after the refresh.
- **Visual-audit artifacts**: `docs/audit/artifacts/landing_80x24.txt`,
  `landing_120x40.txt`, `landing_40x15.txt` (tracked).
  `TestVisualAuditLanding` is not flag-gated and rewrites them on every
  `go test ./internal/ui/...` run, so the T5 run regenerates them
  automatically. Review the diffs (new wordmark, split chip/hint rows, new
  footer) and commit them with the goldens; do not restore or revert them
  to the old home render.
- **Dependencies**: T1–T3.
- **Tests**: `go test ./internal/ui/model -run TestUIGoldenCaptures`
  without the flag, after regeneration, plus
  `go test ./internal/ui/model -run TestVisualAuditLanding` to confirm the
  artifacts are the reviewed versions.

### T5 — Verification pass

- **Files**: none.
- **Behavior/commands**:
  ```sh
  task fmt
  task lint
  go test ./internal/ui/... -count=1
  go test ./internal/ui/model -run 'Golden|Home|FirstScreen|ReduceMotion|Connecting' -count=1
  ```
  Manual spot-checks if a terminal is available: home screen at 80×24,
  140×40, 43×20 (context gone), 44×20 (context kept), 40×12 (footer
  keeps dir only); a long/deep working directory at 80×24 (footer path
  ends in `…`, version still flush right); toggle transparent
  background; reduced motion (`crush` with reduced motion on) — arc still
  frozen, no dock step; while working, confirm one status row + `esc
  interrupt`.
- **Dependencies**: T1–T4.

### T6 — Commit strategy

Recommended (provenance-preserving, mirrors the dangling chain):

1. `git cherry-pick -n 38dbbeb9` → commit
   `feat(ui): center spaced wordmark and drop resume line`
   (semantic commit rule; message already exists upstream).
2. Apply 63dd8e8c's `first_screen.go` + the resolved `redesign_test.go`
   → commit `feat(ui): refine home status line, hints, and footer`.
3. Golden files + the three `docs/audit/artifacts/landing_*.txt` files →
   commit `test(ui): refresh home goldens for redesign`.

Alternative: one combined commit
`feat(ui): refine home status line, hints, and footer` (matches the
"Commit:" line of the dangling Phase 1 plan). Either is acceptable; the
three-commit split is preferred because each cherry-pick is verified to
apply and keeps golden churn reviewable in isolation.

## 7. Acceptance Criteria

| # | Criterion |
| --- | --- |
| A1 | Footer (width ≥ 60) = `  <home.Short(wd)>` left, `<version>` right, bottom row; footer (width < 60) = directory only. No `ctrl+p`, `ctrl+c`, or `quit` text anywhere on the home screen footer. Long directories are ANSI-truncated with `…` so the footer never exceeds its width (narrow: to the width; wide: reserving the version plus ≥1 gap), and the version stays visible at ≥60. |
| A2 | While `isAgentBusy()`, `firstScreenEditorView` contains exactly one status row (`working` + elapsed, arc glyph) — the chip (`no model yet` / `<Agent> · <model>`) is absent for that frame — plus an `esc interrupt` hint row. |
| A3 | Home states match the 3.3.4 table. Ready status line = `<glyph>  <titlecase(Agent)> · <model>` (e.g. `●  Coder · Claude Sonnet 4`; prefix omitted when `Agent` is empty); narrow status = model only. Hints: no-model → `ctrl+l set up`; connecting → no hint row (no `help`/`commands`/`set up` text); ready → `tab agents` + `ctrl+p commands` (≤2 hints); working → `esc interrupt`; column < 60 → `? help`. Busy precedence beats narrow: at column 50 while `isAgentBusy()`, the hint is `esc interrupt`, not `? help`. Narrow boundary at 59/60: footer one side vs both, `firstScreenEditorView` drops its surface padding rows below 60, quick-start row is gated at 60. |
| A4 | 44 is a **terminal**-column threshold: `m.width == 44` (content 40) renders the context line; `m.width == 43` (content 39) does not; the gate reads `m.width`, not `firstScreenView`'s content `width`; `firstScreenTinyWidth == 44` exists; quick-starts stay gated at 60 (content width, unchanged). |
| A5 | The wordmark line contains `c r u s h` with leading spaces `offset + max(0, (column-9)/2)` (centered in the column), at every width; for `firstScreenView(80, h)` that is `2 + (76-9)/2 = 35` leading spaces, absolute column `main.Min.X (2) + 35 = 37`. |
| A6 | No `resume` string and no `ctrl+s` in any home view at widths 48/80/140; `firstScreenProbe` has no `LastSessionTitle`/`LastSessionAge` fields; no `ListSessions` call in `firstScreenProbeCmd`; `go-humanize` import gone from the probe file (dependency itself stays in `go.mod`). |
| A7 | Regressions absent: `TestReduceMotionFreezesClockAndDock`, `TestHomeDockStepsThePromptDown`, `TestHomeCursorUsesTheCenteredColumn`, `TestHomeNarrowLayoutDropsPadding`, `TestHomeRiskMarker`, `TestHomeChipShowsConnectingArc`, `TestFirstScreenViewScratchpad`, `TestFirstScreenQuickStartKeyGate` all pass unchanged in intent; transparent-background branch (`isTransparent`) untouched; onboarding (`uiOnboarding`) and landing (`uiLanding`) both render through the same paths. New gap tests pass: `TestHomeNarrowBoundaryAt59And60`, `TestHomeBusyHintWinsAtNarrowWidth`, `TestHomeFooterTruncatesLongWorkingDir`. `TestHomeChipIsKeyedUnit` is folded into `TestHomeHintsFollowStateTable`, so the obsolete "chip is a keyed unit" intent is gone. |
| A8 | `home-80.txt`/`home-140.txt` regenerated with `-run 'TestUIGoldenCaptures/home'` and reviewed; `session-idle-80/140` byte-identical (verify with `git diff --exit-code -- docs/tui-comparison/goldens/session-*`); `docs/audit/artifacts/landing_80x24.txt`, `landing_120x40.txt`, `landing_40x15.txt` regenerated, reviewed, and committed; full `go test ./internal/ui/...` green; `task fmt` + `task lint` clean. |

## 8. Testing Strategy

- **Unit tests** (all `t.Parallel()`, testify `require`, package
  `model`): recovered from `38dbbeb9`/`63dd8e8c` per T1/T3 —
  `TestHomeWordmarkIsSpacedAndCentered`, `TestHomeHasNoResumeLine`,
  `TestHomeFooterShowsWorkingDirAndVersion`,
  `TestHomeStatusLineIsSingleRowWhileWorking`,
  `TestHomeHintsFollowStateTable`,
  `TestHomeReadyStatusNamesAgentAndModel`,
  `TestHomeDropsContextLineBelow44Columns`, plus the updated
  `TestHomeChipConnectFillRendersHalfRing` and
  `TestFirstScreenViewScratchpad`. New gap tests:
  `TestHomeNarrowBoundaryAt59And60`,
  `TestHomeBusyHintWinsAtNarrowWidth`,
  `TestHomeFooterTruncatesLongWorkingDir`; `TestHomeChipShowsConnectingArc`
  gains the no-hint assertions, and `TestHomeChipIsKeyedUnit` is folded
  into `TestHomeHintsFollowStateTable`.
- **Boundary cases**: **terminal** widths 43/44 (context; set `ui.width`
  and pass content width 39/40 to `firstScreenView`), 59/60 passed to
  each function's own width (footer one-side vs both; surface padding
  rows drop in `firstScreenEditorView`; quick-start row gating in
  `firstScreenView`), 40/48/80/140 (full layout); height 8 vs 19 for
  `firstScreenView` truncation (`firstScreenFill` clamps to height — the
  80×24 golden already truncates the context line via main-rect height,
  which is expected and unchanged).
- **Overflow cases**: long/deep working directory at narrow (40) and wide
  (60, 120) footer widths, asserting the rendered width never exceeds the
  argument, the directory is elided with `…`, and the version is still
  present and flush right when wide.
- **Golden**: `TestUIGoldenCaptures` (`home-80`, `home-140`) with
  `-update-ui-goldens` only in T4, scoped with
  `-run 'TestUIGoldenCaptures/home'` so `session-*` never rewrites;
  `golden.Normalize` collapses spinner
  glyphs and elapsed times, and the footer version is stable `"devel"`
  under `go test`, so captures are deterministic.
- **Visual-audit artifacts**: `TestVisualAuditLanding` writes the tracked
  `docs/audit/artifacts/landing_*.txt` files unconditionally, so any
  `./internal/ui/...` run refreshes them; T4 reviews the regenerated
  versions and T6 commits them with the goldens (see T4/A8).
- **State matrix smoke** (covered by existing + new tests): no-model,
  connecting (`homeConnecting`, and no `help`/`commands`/`set up` hint),
  connect-fill (`homeConnectFrames`), ready (`homeReadyModel`), working
  (`agentBusyCache` + `homeBusySince`, including busy-at-narrow showing
  `esc interrupt` not `? help`), risk mode (`permModeCache`), narrow,
  reduced motion.
- **Not covered here** (out of scope): composer/session/popups goldens,
  motion-phase tests.

## 9. Risks & Open Questions

| ID | Risk / question | Resolution |
| --- | --- | --- |
| R1 | Whole-file copy from `63dd8e8c` would import the out-of-scope `ensoArcFrame` reduced-motion branch and `TestReduceMotionRendersStaticArcGlyph` (which fails at HEAD without that branch: `&UI{reduceMotion:true}` → `◜` ≠ `◐`). | **Apply diffs, not files.** T1/T2/T3 recipe in §3.3 is `git apply`-verified; never `git checkout 63dd8e8c -- …`. |
| R2 | `humanize` import removal could tempt a `go mod tidy` that drops the module. | Don't run `go mod tidy`; `internal/ui/dialog/sessions_item.go:83` still imports it. |
| R3 | Row budget: idle + notice now needs `H+5` rows in an `H+4` editor rect (busy+notice already overflowed at HEAD). Ultraviolet clips to the rect, so the notice may be cut rather than wrapping. | Pre-existing class of issue; notice is transient and never set by current code paths (`firstScreenNotice` is only cleared at `ui.go:3684`). No action unless a future task starts setting it — then revisit. |
| R4 | DESIGN shows `◜ working · 12s` and ready `● Build · claude-sonnet-4.5`. Prior art rendered the working line as two spaces and the ready chip as model only. | **Ready fixed:** status renders `<titlecase(Agent)> · <model>` (prefix omitted if `Agent` is empty), matching §3.3.4; narrow stays model-only. The working line keeps prior art's two-space separator (cosmetic; tests use `Contains`). See Q1. |
| R5 | Footer left is absolute col 2, not the home column axis (col 4 at width 80); DESIGN mockup implies ~col 3. | Keep prior art's `"  "`; tests assert content, not column. |
| R6 | Golden embeds `version.Version` (`"devel"`). A test run with `-ldflags -X …Version=…` would churn goldens. | `Taskfile.yaml` `test` target runs plain `go test`; acceptable. If CI ever injects version ldflags into tests, normalize it in `golden.Normalize`. |
| R7 | Cherry-pick provenance: `38dbbeb9`'s parent chain contains 4 out-of-scope commits; `git cherry-pick` only takes the named commit's diff, so they do not come along. | Verified: `38dbbeb9` touches only the 4 in-scope files; `63dd8e8c` only `first_screen.go` + `redesign_test.go`. |
| R8 | `63dd8e8c` gates the context line on the content width, and its direct-call test uses `firstScreenView(44/43, …)`; DESIGN's 44 is terminal columns. | After applying the patch, gate on `m.width` (§4.3) and update the test to set `ui.width` to 43/44 and pass content width 39/40. No `ui.go` or signature change needed. |
| Q1 | Add `·` between `working` and elapsed, and/or the agent prefix on the chip? | Agent prefix + `·` on the **ready** chip: **yes** — implemented in §4.2/T2 (data already on `workspace.AgentModel.Agent`; reuse `titlecase`). The **working** line keeps prior art's two spaces; adding `·` there is an accepted cosmetic follow-up, not a Phase 1 requirement. |
| Q2 | Does "extra hints drop below 44" mean suppressing even `? help` under 44? | Default: no — only the context line is gated at 44; ≤1 hint already holds below 60 (matches `63dd8e8c` and DESIGN's Narrow row `? help`). If the reviewer wants zero hints below 44, add an early `m.width < firstScreenTinyWidth → ""` branch in `firstScreenHints` plus a test. |
| Q3 | One commit or three? | See T6; three-commit split preferred, either acceptable. |
| Q4 | Recover `a79eb9f4`'s full plan doc into `docs/plans/`? | Out of scope for this plan; later phases should recover or re-derive it. Not registered on the status board here. |
| Q5 | Footer truncation cuts the tail of the path (`ansi.Truncate`), so a very long path can hide its leaf; `firstScreenContext` instead elides the parent and keeps the leaf. Which end should survive in the footer? | Default: tail-truncate in the footer with `…` (simple, ANSI-safe, keeps the version flush right). Preserving the leaf (middle elision, reusing `firstScreenPathParts`' `…/parent/leaf` shape) is a cosmetic follow-up, not required by DESIGN; if chosen, keep the same width reservation so the version still never overflows. |

## 10. Handoff Instructions

1. **Read first**: `docs/design/DESIGN.md` §3.3 (lines 458–530 — the
   mockups and the 3.3.4 state table are the acceptance oracle),
   `internal/ui/AGENTS.md` (ANSI rules via `x/ansi`, no IO in `Update`,
   comment style), this plan's §3.3 recovery recipe.
2. **Recover, don't rewrite**: execute T1 → T2 → T3 with the verified
   `git apply` recipe (§3.3). Do not copy whole files from `63dd8e8c`
   (R1). For `redesign_test.go`, `git apply --reject` exits non-zero and
   leaves `.rej`/`.orig` files — that is expected: keep the three applied
   hunks, delete the reject files, and append the new tests listed in T3
   manually at EOF. Do not touch `styles/`, `ui.go`, `composer.go`, or any
   `chat/` file.
3. **Tests land with the code**: T1's test edits come from `38dbbeb9`'s
   diff; T3's from `63dd8e8c`'s `redesign_test.go` diff with the failing
   `TestReduceMotionRendersStaticArcGlyph` hunk rejected and the new tests
   appended at EOF instead (the import, footer, and
   `"switch"`→`"commands"` hunks apply). **Then apply the
   post-recovery fixes:** gate the context line on `m.width` (§4.3/R8);
   assert the ready agent prefix (`<Agent> · <model>`, §4.2/T3); add the
   ANSI-aware footer truncation (§4.1/T2); delete
   `TestHomeChipIsKeyedUnit` and fold its assertions into
   `TestHomeHintsFollowStateTable`; extend
   `TestHomeChipShowsConnectingArc` with the no-hint assertions; add
   `TestHomeNarrowBoundaryAt59And60`,
   `TestHomeBusyHintWinsAtNarrowWidth`, and
   `TestHomeFooterTruncatesLongWorkingDir` (with the optional
   `testWorkspace.dir` field in `ui_test.go`).
4. **Goldens and audit artifacts**: only in T4. Refresh the goldens with
   `go test ./internal/ui/model -run 'TestUIGoldenCaptures/home'
   -update-ui-goldens` (scoped to the two `home-*.txt` files), then review
   the diff (expect: centered wordmark, status line with agent prefix +
   `·` and no right key, new hint row, wd/version footer). Confirm
   `session-*` stayed byte-identical with
   `git diff --exit-code -- docs/tui-comparison/goldens/session-*`; never
   regenerate them. Also review and commit the three tracked
   `docs/audit/artifacts/landing_*.txt` files that
   `TestVisualAuditLanding` rewrites during the `go test ./internal/ui/...`
   run (new wordmark, split chip/hint rows, new footer).
5. **Verify** (T5): `task fmt`, `task lint`,
   `go test ./internal/ui/... -count=1`, then the targeted `-run` list.
   Note: the planning environment's Go toolchain could not execute
   (`CANNOT LINK EXECUTABLE "go"`); the implementor must confirm the
   baseline `go test ./internal/ui/model` passes before applying patches
   so pre-existing failures are not misattributed.
6. **Stop for review** after the commits land; do not start composer /
   session / motion work in the same change.
7. **If a patch fails to apply**, HEAD has drifted — re-derive from the
   gap analysis (§3.2) and the per-change designs (§4) rather than
   forcing context; the designs are complete enough to re-implement
   without re-reading DESIGN.md.
