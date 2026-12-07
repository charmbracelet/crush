# Reasoning Effort Selection Plan

> Status: Phases 1–3 implemented (model-type-aware dialog, auto-prompt on
> model switch, effort carry-over, persistence via `models.<type>`, and a
> dedicated keybinding). Per-model restoration through `RecentModels` remains
> a possible follow-up.
>
> Goal: let users pick a reasoning effort from the levels the active model
> exposes, both on demand and as a confirmation step when switching models,
> with the last chosen effort carried forward as the default.

## 1. Current state (analysis)

Most of the first half already exists:

- **Dialog**: `internal/ui/dialog/reasoning.go` builds a filterable picker
  from `model.Reasoning.EffortLevels` (the levels the endpoint/catalog
  declares), marks the current level, and returns
  `ActionSelectReasoningEffort` (`reasoning.go:138`). The list is populated in
  `setReasoningItems` (`reasoning.go:218`).
- **Command palette**: `internal/ui/dialog/commands.go:570-595` adds a
  "Reasoning effort" row only when the coder model reports effort levels, and
  a "Thinking mode" toggle when the model reasons without levels.
- **Open path**: `internal/ui/model/ui.go:6199` routes `ReasoningID` to
  `openReasoningDialog` (`ui.go:6444`).
- **Apply path**: `internal/ui/model/ui.go:2927-2932` writes the chosen effort
  to the coder model through `updateCoderModel` (`ui.go:3196`), which persists
  via `Workspace.UpdatePreferredModel` and rebuilds the agent.
- **Validation**: `config.ValidateReasoningEffort` (`config.go:1069`) already
  checks an effort against the model's accepted levels.

What was missing or weak before this work:

- **Model switching never prompts.** `ActionSelectModel` is handled by
  `handleSelectModel` (`ui.go:3224`). It persists the new model and closes the
  dialogs, but never opens the effort picker.
- **The chosen effort is discarded on switch.** `ModelItem.SelectedModel`
  (`models_item.go:97-105`) always sets `ReasoningEffort` to the new model's
  `DefaultEffortLevel`. `applySelection` (`load.go:1028-1041`) also resets
  reasoning fields when the model changes, so the previous choice is not
  carried over.
- **The dialog assumes the coder agent's model type.**
  `setReasoningItems` (`reasoning.go:218-239`) resolves the model through
  `cfg.Agents[config.AgentCoder]`, so it cannot target the small model when
  the user switches that one.
- **No direct shortcut.** Effort is only reachable through the command
  palette; there is no key binding analogous to the models picker.
- **No remembered effort.** `RecentModels` (`store.go:1279`) stores only
  provider and model ID, not the effort, so switching A -> B -> A loses A's
  choice.

## 2. Desired UX

1. **Change effort on demand.** From the command palette (and optionally a
   key binding), open a popup listing every effort the active model exposes.
   The current effort is selected and marked. Enter/click applies it.
2. **Prompt on model switch.** When the newly selected model exposes effort
   levels, open the same popup after the model is applied. Preselect the last
   chosen effort when the new model supports it, otherwise the new model's
   default. Enter/click confirms.
3. **Model switch does not lose the choice.** Dismissing the popup keeps the
   effective effort that was applied with the model (preferred or default),
   not an empty value.
4. **No popup for non-effort models.** Models with no effort levels (plain
   thinking toggle, or no reasoning) keep the current behavior.

## 3. Design

### 3.1 Make the dialog target a model type

Add an explicit model type to the dialog instead of inferring the coder's:

```go
func NewReasoning(com *common.Common, modelType config.SelectedModelType, preferred string) (*Reasoning, error)
```

- `setReasoningItems` reads `cfg.Models[modelType]` and
  `cfg.GetModelByType(modelType)`.
- Keep the current effort source (`SelectedModel.ReasoningEffort`, falling back
  to `Reasoning.DefaultEffortLevel`).
- Resolve the initial selection in this order:
  1. `preferred`, if `slices.Contains(levels, preferred)`;
  2. the model's configured/default effort;
  3. the first level.
- Mark the resolved level as `current` and scroll it into view.

`openReasoningDialog` (`ui.go:6444`) passes the model type from the caller.
The command palette passes the coder agent's model type; the model-switch path
passes `msg.ModelType`.

### 3.2 Carry the last chosen effort

Two layers, simplest first:

- **In-memory memory (required).** Add
  `lastReasoningEffort map[config.SelectedModelType]string` to `UI`.
  - Initialize from `cfg.Models[type].ReasoningEffort` when a session/config
    is loaded.
  - Update it in the `ActionSelectReasoningEffort` handler before applying.
  - Update it whenever a model is applied with a non-empty effort.
- **Compute the effective effort on switch (required).** In
  `handleSelectModel`, before `UpdatePreferredModel`:
  - `preferred := m.lastReasoningEffort[msg.ModelType]`, falling back to the
    outgoing model's `cfg.Models[msg.ModelType].ReasoningEffort`.
  - If `preferred` is in the new model's `ReasoningEffortLevels()`, set
    `msg.Model.ReasoningEffort = preferred`; otherwise keep the value from
    `ModelItem.SelectedModel` (the new model's default).
  - Persist this effective effort as part of the model selection.
- **Persistence (optional, phase 3).** Add a config field such as
  `last_reasoning_effort` keyed by model type, or extend `RecentModels`
  entries with the effort, so the memory survives restarts. Skip until the
  in-memory behavior is settled.

This makes "latest chosen effort" mean the last effort the user actually
selected, falling back to the effort that was active on the model being
replaced. Validation against the target model's levels avoids carrying an
unsupported value across providers.

### 3.3 Open the popup after a model switch

In `handleSelectModel`, after the model is persisted and the models dialog is
closed, but before returning:

```go
if !isOnboarding && !msg.ReAuthenticate && newModelHasEffortLevels {
    cmds = append(cmds, m.openReasoningDialog(msg.ModelType, effectiveEffort))
}
```

- Gate on `!isOnboarding` so setup is not interrupted.
- Gate on `!msg.ReAuthenticate` so the edit/re-auth flow is not doubled.
- Gate on `len(cfg.GetModel(providerID, msg.Model.Model).ReasoningEffortLevels()) > 0`.
- Open only after the `UpdatePreferredModel` success branch. On failure, keep
  the existing error path and do not prompt.
- The model picker already closes `ModelsID`; open `ReasoningID` on top so the
  breadcrumb reads naturally.
- If the agent is busy, the effort still applies to the next message; reuse
  the existing `nextMessageNote` copy.

### 3.4 Command palette and shortcut

- Move the capability check to the active model type rather than only the
  coder's model type where practical.
- Show the current effort as the row value, for example
  `WithValue(common.FormatReasoningEffort(effort), false)`, matching other
  stateful commands.
- Optional: add an `Effort` binding to `KeyMap` (`keys.go`). Avoid colliding
  with `ctrl+m`/`ctrl+l` (models), `ctrl+p` (commands), and `ctrl+s`
  (sessions). A dedicated binding is a follow-up, not required for parity.

## 4. Implementation phases

### Phase 1: Model-type-aware dialog

1. Add `modelType` and `preferred` to `Reasoning` and `NewReasoning`.
2. Rewrite `setReasoningItems` to use the supplied type.
3. Update `openReasoningDialog` and the `ActionOpenDialog` path to pass the
   coder's model type.
4. Add tests for large/small selection and preferred valid/invalid.

### Phase 2: Auto-prompt on model switch

1. Add `lastReasoningEffort` to `UI` and initialize it.
2. Compute and apply the effective effort in `handleSelectModel`.
3. Record explicit selections in the `ActionSelectReasoningEffort` handler.
4. Open the reasoning dialog after a successful effort-capable switch.
5. Add tests for:
   - effort-capable switch opens the dialog;
   - non-effort model does not;
   - preferred is carried when supported;
   - unsupported preferred falls back to the new default;
   - onboarding and re-auth skip the prompt;
   - dismissing keeps the applied effort.

### Phase 3: Persistence and shortcut

1. Persist the last effort per model type. The effective effort is already
   written to `models.<type>.reasoning_effort` on every selection, and `New`
   seeds `lastReasoningEffort` from it, so the last choice survives a restart.
   A separate `last_reasoning_effort` field is unnecessary.
2. Add a `ctrl+shift+e` binding and full-help text; it opens the coder model's
   picker and reports when the model declares no levels.
3. Golden/audit artifacts were checked by the full `internal/ui/...` suite; no
   changes were needed.

## 5. Edge cases

- Model with `ReasoningEffortLevels() == nil`: no popup, no command row.
- Model with `CanReason()` but no levels: keep the thinking toggle, no effort
  popup.
- Small model switch via Tab in the model picker: target
  `SelectedModelTypeSmall`, do not assume the coder's type.
- Provider auth/OAuth hand-off: prompt only after the model is actually
  applied; skip while a re-auth is in progress.
- Agent busy: effort is persisted and noted as applying to the next message.
- Dialog already open: `openReasoningDialog` brings it to front, or retargets
  it when a different model type is requested.
- Custom providers that declare levels in config (`load.go:202-231`): the
  same `Reasoning.EffortLevels` path works without special casing.

## 6. Test plan

- `internal/ui/dialog/reasoning_test.go` (new): item construction, initial
  selection, preferred fallback, model type resolution.
- `internal/ui/model/ui_test.go`: extend `handleSelectModel` coverage around
  the new prompt and effort carry-over. The existing
  `TestModelSettingsChangeWhileAgentBusy` (`ui_test.go:342`) shows the
  `updateCoderModel` persistence pattern to reuse.
- `internal/config`: reuse `ValidateReasoningEffort` tests; add coverage only
  if persistence is added.
- Run `go test ./internal/ui/... ./internal/config/...` and `task lint`.

## 7. Open questions

- Should the prompt also fire for the small model, or only the large/coder
  model?
- Should the in-memory memory be per model type (proposed) or one global
  effort?
- Is persistence across restarts required, or is session-level memory enough?
- Should dismissing the auto-opened popup keep the preferred effort (proposed)
  or revert to the new model's default?
