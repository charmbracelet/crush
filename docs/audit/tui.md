# Audit: TUI visual testing

Scope: session-screen rendering under `internal/ui/model` and
`internal/ui/chat`.

Environment: VHS is not installed on this Termux host, so the audit uses
deterministic Go render/golden tests instead of GIF capture. Artifacts are
plain-text renders under `docs/audit/artifacts/`.

| ID | Severity | Location | Issue | Evidence | Fix | Status |
| --- | --- | --- | --- | --- | --- | --- |
| D1 | medium | `internal/ui/model`, `internal/ui/chat` | No regression coverage for the full session screen across the required states. | Existing tests cover units and some catwalk snapshots, but not landing, prompt, and tool-state renders at multiple sizes together. | Add `visual_audit_test.go` covering landing/empty, prompt exchange, tool running/success/failure/permission, resize, and quit banner; capture stripped renders. | fixed |
| D2 | low | tool rows | No assertion that removed tool labels (`view`, `bash`, `multiedit`, `agentic_fetch`) never render. | Stale labels were found in prompts and one renderer (`View`). | Assert the rendered rows use `Read`/`Shell` and do not contain removed names. | fixed |

## Coverage

`internal/ui/model/visual_audit_test.go` renders each scenario at 80x24,
120x40, and 40x15 (plus a resize sequence) and writes stripped snapshots to
`docs/audit/artifacts/`:

| Test | Scenario | Artifacts |
| --- | --- | --- |
| `TestVisualAuditLanding` | first launch / empty prompt | `landing_{80x24,120x40,40x15}.txt` |
| `TestVisualAuditPromptAndToolStates` | prompt exchange; tool running, success, failure, permission request | `chat_tools_{80x24,120x40,40x15}.txt` |
| `TestVisualAuditResize` | shrink then grow back | (asserted in place, no artifact) |
| `TestVisualAuditPermissionDialog` | permission dialog overlay | `permission_80x24.txt` |
| `TestVisualAuditExitBanner` | quit/exit banner (full and compact) | `exit_banner_{full,compact}.txt` |

The tests fail on stale labels (`multiedit`, `agentic_fetch`,
`agent_dispatch`, `agent_status`, `sourcegraph`, `View tool`, `bash tool`)
and on the `read` tool rendering as anything other than `Read`.

