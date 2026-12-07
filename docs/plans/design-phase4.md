# Phase 4 Implementation Plan: Steps 0-2

> **Design authority:** `docs/design/DESIGN.md`. This is an execution
> record; "Phase 4" here is the delegation implementation phase, not the
> session P0 delivery phase S4.

Status: approved scope. Step 0 and Step 1 (data model and agent identity
colors) are implemented; Step 2 remains planning only. This plan covers the
first three independently mergeable steps from the sequence in
`docs/design/DESIGN.md`.

Companion document: `docs/design/DESIGN.md` (Phase 3 spec).

---

## 0. Ground rules

1. Read `internal/ui/AGENTS.md` before touching UI code. Its rules override
   convenience: no IO in `Update`, no model mutation inside commands, use
   `ansi` helpers for width, and follow the imperative sub-component pattern.
2. Each step is one PR/commit and must be independently revertable.
3. New behavior lives in new packages. Upstream files get only additive,
   `omitempty` struct fields or one-line wiring.
4. No visible UI change in steps 0-2. The flag stays off by default.
5. No new dependencies. `go.mod` already has `charm.land/catwalk/v3`; it does
   not have `teatest`. The design's "teatest golden" wording is corrected
   here: use the existing catwalk/golden-file pattern from
   `internal/ui/model/composer_golden_test.go`. If teatest is genuinely
   wanted later, it needs its own justification PR.
6. Run `task fmt` and `task lint:fix` before review. Run the targeted tests
   after every change.

### Feature flag

Add one additive experimental flag:

```go
// internal/config/config.go
type ExperimentalOptions struct {
    // existing fields...
    DelegationTree *bool `json:"delegation_tree,omitempty" jsonschema:"description=Render delegation as an inline subagent tree. Unfinished and may change.,default=false"`
}

func (o *ExperimentalOptions) GetDelegationTree() bool {
    return o != nil && o.DelegationTree != nil && *o.DelegationTree
}
```

Default false. This is the smallest possible upstream edit and is easy to
rebase. All new rendering paths check it; data collection and projection run
regardless so tests can exercise them.

---

## Step 0: Baseline, golden harness, feature flag

### Objective

Create the safety net and the dark launch switch. No behavior change.

### Deliverables

1. `Experimental.DelegationTree` flag and `GetDelegationTree()` as above.
2. A small reusable golden helper in a new package:
   - `internal/ui/golden/golden.go`
   - `Assert(t *testing.T, dir, name, got string, update bool)` writes or
     compares a golden file.
   - `Strip(s string) string` wraps `ansi.Strip` so goldens are plain text.
   - `Normalize(s string, now time.Time) string` replaces elapsed timers and
     spinner frames with stable placeholders (`<elapsed>`, `<spinner>`), so
     animation frames do not make goldens flaky. Reuse the normalization
     ideas already used by `subagent_row_test.go` and the audit artifacts.
3. Baseline goldens for the current home and session, at 80 and 140 columns:
   - `docs/tui-comparison/goldens/home-80.txt`
   - `docs/tui-comparison/goldens/home-140.txt`
   - `docs/tui-comparison/goldens/session-idle-80.txt`
   - `docs/tui-comparison/goldens/session-idle-140.txt`
   - Add the captures next to `composer_golden_test.go`, following its
     `-update-*` flag pattern.
4. A config parse test proving the flag defaults to false and round-trips.

### Files

| File | Change |
| --- | --- |
| `internal/config/config.go` | Add `DelegationTree` and getter. |
| `internal/config/config_test.go` | Add parse/default test. |
| `internal/ui/golden/golden.go` | New package. |
| `internal/ui/golden/golden_test.go` | New tests for write/compare/normalize. |
| `internal/ui/model/home_golden_test.go` | New baseline captures. |
| `docs/tui-comparison/goldens/*.txt` | New baseline files. |

### Acceptance criteria

- `go test ./internal/ui/golden/... ./internal/config -run 'Golden|Delegation'`
  passes.
- Existing `TestComposerGoldenCaptures` still passes.
- With the flag unset, rendering is byte-identical to today.
- Goldens contain no live timers or spinner frames.

### Risks

- Golden instability from timers, random subagent names, and animation
  frames. Mitigation: normalize all three; seed names in tests.
- `docs/tui-comparison/goldens` may already be treated as an audit artifact
  directory. Keep new files prefixed (`home-*`, `session-*`) so the existing
  composer captures are untouched.

### Rollback

Delete the new package and goldens; revert the additive config field.

---

## Step 1: Additive data model and agent identity colors

### Implementation status

Done: `message.SubAgentReport` carries `Status`, `SessionID`, `DurationMs`,
`InputTokens`, `OutputTokens`, `CachedTokens`, `CostUSD`, and `Error`;
`reportDispatchResult`, the stopped path, and the interrupted replay path
populate them; background dispatches carry a `SessionID` on
`AgentBackgroundMetadata`; `session.AgentToolSessionID` exposes the derived
child ID to the UI.

Done: agent identity colors. Instead of a separate `internal/ui/agentcolor`
package, the mapping lives on `*styles.Styles` as `AgentColor(label)` and
`AgentHoverColor(label)` in `internal/ui/styles/identity.go`, backed by the
`Identity` token group. Known roles map to theme colors; unknown labels hash
deterministically into the fallback palette. `RenderSubagentName` and the
raised user block consume it.

The UI derives child session IDs from `messageID` + `toolCallID` instead of
adding `SessionID` to `AgentDispatchResponseMetadata`.

### Objective

Make everything the tree needs available to the UI without changing any
rendering. This is the data contract behind DESIGN.md section 3.6.

### Deliverables

1. Extend `message.SubAgentReport` with additive, `omitempty` fields:

```go
type SubAgentReport struct {
    Label        string `json:"label"`
    Output       string `json:"output"`
    Failed       bool   `json:"failed,omitempty"`
    Model        string `json:"model,omitempty"`
    // New:
    Status       string `json:"status,omitempty"`        // finished | failed | stopped | interrupted
    SessionID    string `json:"session_id,omitempty"`
    DurationMs   int64  `json:"duration_ms,omitempty"`
    InputTokens  int64  `json:"input_tokens,omitempty"`
    OutputTokens int64  `json:"output_tokens,omitempty"`
    CachedTokens int64  `json:"cached_tokens,omitempty"`
    CostUSD      float64 `json:"cost_usd,omitempty"`
    Error        string `json:"error,omitempty"`
}
```

Keep `PromptText()` output unchanged so the model-facing protocol does not
move.

2. Add `SessionID` to `AgentDispatchResponseMetadata` and populate it when
   the dispatch starts. Use `session.CreateAgentToolSessionID(messageID,
   toolCallID)`; do not invent a new ID scheme.

3. Populate the new report fields in `reportDispatchResult` and
   `recordDispatchReport`:
   - `Status` from the stop/outcome path (`finished`, `failed`, `stopped`,
     `interrupted`).
   - `SessionID` from the dispatched entry.
   - `DurationMs` from the dispatch start to settle.
   - Tokens and cost from the child `session.Session`.
   - `Error` with the full detail; keep `Output` as the readable summary.
4. Done. Identity mapping lives in `internal/ui/styles/identity.go` on
   `*styles.Styles`:
   - `AgentColor(label string) color.Color` returns the known role hue or a
     stable fallback hash.
   - `AgentHoverColor(label string) color.Color` brightens it for hover.
   - No separate `agentcolor` package was needed; `styles` already owns the
     palette.
5. Done. Identity tokens live in the `Identity` group on `Styles`:
   - `Parent`, `Explore`, `Review`, `Tests`, `Docs`, `Shell`, `Separator`,
     and `Fallback`.
   - `Tool.AgentName` is kept for backward compatibility and is tinted at the
     call site by `AgentColor`.

### Files

| File | Change |
| --- | --- |
| `internal/message/content.go` | Done: report fields added; `PromptText` intact. |
| `internal/message/parts_json_test.go` | Done: round-trip the new fields. |
| `internal/agent/agent_dispatch.go` | Done: populate report status, session, duration, usage, error. |
| `internal/agent/agent_dispatch_status.go` | Done: populate report on replay/stop paths. |
| `internal/agent/agent_dispatch_test.go` | Not yet: no new assertions added. |
| `internal/session/session.go` | Done: package-level `AgentToolSessionID` helper. |
| `internal/ui/styles/identity.go` | Done: `AgentColor`, `AgentHoverColor`, stable fallback hash. |
| `internal/ui/styles/identity_test.go` | Done: role mapping, fallback stability, hover brightening. |
| `internal/ui/styles/styles.go` | Done: `Identity` token group. |
| `internal/ui/styles/quickstyle.go` | Done: identity palette and raised-block chrome. |

### Acceptance criteria

- Old session JSON without the new fields still loads; new JSON round-trips.
- `PromptText()` is byte-identical for existing reports.
- Background dispatch metadata includes `SessionID`; child session IDs are
  otherwise derived from `messageID` + `toolCallID`.
- Finished reports carry status, duration, tokens, and cost.
- (Deferred.) `agentcolor.Hue` is stable across calls and processes for the
  same label.
- No UI output changes; existing goldens still pass.

### Risks

- Token and cost semantics differ for estimated usage. Use the existing
  `EstimatedUsage` flag and do not claim precision.
- Cost is session-level, not per-turn; the report records the child's total
  at settle time. Document that in the field comment.
- A renamed label can change a hash-derived hue. Known roles are fixed; for
  unknown roles, use the resolved label and accept that a rename may change
  the color once.

### Rollback

The fields are additive and unused by rendering; revert the agent population
and the new package independently.

---

## Step 2: Delegation tree projection primitives

### Objective

Build the pure logic that turns transcript entries into collapsible groups,
with no Bubble Tea, no styles, and no rendering. This is the engine behind
DESIGN.md sections 3.4.5-3.4.11 and 3.5.3.

### Deliverables

1. New package `internal/ui/delegation` with:
   - `Entry`: `{ID, Kind, Tool, Target, Status, StartedAt, FinishedAt,
     Error, Pinned}`.
   - `Node` as a sealed interface or tagged struct: `Leaf` and `Group`.
   - `GroupKind`: `activity`, `reasoning`, `exploration`, `delegation`.
   - `Project(entries []Entry, policy Policy) []Node` that merges adjacent
     runs of the same kind, like opencode's `groupEntries` but with Crush's
     vocabulary.
   - `Policy`: `AutoCollapse bool`, `KeepErrorsOpen bool`,
     `Retention time.Duration`, `Now func() time.Time`.
   - `Collapse` state: `SetPinned(id, bool)`, `AutoCollapse(node)`,
     `ShouldShow(node) bool`.
   - `Summary(node Node) string` producing:
     - finished: `4 reads, 2 greps`
     - running: `4 reads, 2 greps · reading internal/auth/token.go`
     - failed: `4 reads, 2 greps · 1 failed`
   - `Action(tool, target string) (verb, target string)` normalizing tool
     names (`read` -> `reading`, `grep` -> `grepping`, `shell` -> `running`).
2. Adapter in a new file (do not edit existing renderers):
   - `internal/ui/chat/delegation_adapter.go`
   - Maps `message.Message` parts and `AgentToolMessageItem` dispatch data
     into `delegation.Entry`.
   - Returns `[]delegation.Entry`; no rendering.
3. Table-driven tests:
   - adjacency and seam merging
   - singular/plural
   - running vs finished vs failed
   - error forced open
   - permission/pending partition
   - retention and auto-collapse
   - adapter against a fixture transcript with a parent, three children on
     different providers, one failure, and one permission wait.

### Files

| File | Change |
| --- | --- |
| `internal/ui/delegation/tree.go` | New. |
| `internal/ui/delegation/collapse.go` | New. |
| `internal/ui/delegation/summary.go` | New. |
| `internal/ui/delegation/action.go` | New. |
| `internal/ui/delegation/*_test.go` | New table tests. |
| `internal/ui/chat/delegation_adapter.go` | New adapter, no renderer edits. |
| `internal/ui/chat/delegation_adapter_test.go` | New fixture test. |

### Acceptance criteria

- `go test ./internal/ui/delegation/... ./internal/ui/chat -run Delegation`
  passes.
- `Project` is deterministic and does not mutate its input.
- Summaries match the vocabulary in DESIGN.md exactly.
- A failed or permission-waiting node is never auto-collapsed.
- The adapter produces the expected entries for the fixture without changing
  any existing chat output.
- No new dependencies; no imports of `lipgloss`, `tea`, or `styles` in
  `delegation`.

### Risks

- The adapter may tempt edits to `chat/messages.go` or `tools.go`. Keep it a
  standalone file and call it only from tests in this step.
- Projection depends on message ordering; write tests with out-of-order and
  replayed events.
- Time-dependent collapse needs an injected `Now` so tests are stable.

### Rollback

Delete the package and adapter. Nothing else references them yet.

---

## Merge order and review checkpoints

| Order | Commit | Visible change | Review focus |
| --- | --- | --- | --- |
| 1 | `feat(ui): add delegation flag and golden harness` | None | Golden stability, flag default |
| 2 | `feat(agent): expose subagent status, usage, and session on reports` | None | JSON compatibility, accurate status mapping |
| 3 | `feat(ui): add delegation tree projection primitives` | None | Pure logic, summary vocabulary, adapter boundary |

After each step, stop for review. Do not start Step 3 (shared clock and
one-spinner rule) until Steps 0-2 are merged and the data contract is
validated against a real session.

## Verification commands

```sh
go test ./internal/ui/... ./internal/message ./internal/agent ./internal/config
go test ./internal/ui/model -run Golden            # compare
go test ./internal/ui/model -run Golden -update    # only when intentional
go build .
task fmt
task lint:fix
```

## Definition of done for this plan

- Flag off: byte-identical UI and passing goldens.
- Flag on: data flows and projection works, but nothing new renders yet.
- Reports carry status, session ID, duration, tokens, and cost.
- Delegation projection has table-driven coverage for every state named in
  DESIGN.md section 3.4.
- Diff against upstream is dominated by new files and additive struct fields.
- No new dependencies, no keybinding changes, no dialog changes.
