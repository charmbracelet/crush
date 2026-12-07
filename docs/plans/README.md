# Plans and Todos — Single Source of Truth

This directory (`docs/plans/`) is the **only** home for planned work and its
status. `docs/plans/README.md` (this file) is the index and status board:
if a plan or todo is not listed here, it is not tracked.

Last updated: 2026-12-07.

## Rules

- Keep **detailed** plans as individual files in this directory.
- Track **status** in the table below and in each plan's own `Status:` line.
  Update both when work starts, lands, or is dropped.
- Do **not** add root-level `TODO.md`/`NOTES.md` or topic `FUTURE.md`
  scratchpads. Add the detail to the relevant plan (or its Backlog section,
  or the Backlog section below) and register it here.
- Reference plans by their path under `docs/plans/`.

## Status board

| Plan | Status | Scope |
|---|---|---|
| [`build-size-and-time.md`](build-size-and-time.md) | **Implemented** Step 0, Tiers 1–3; Tier 4 is analysis only | Binary size and compile-time work: build tags, `liteprovider`, UPX |
| [`liteprovider-implementation.md`](liteprovider-implementation.md) | **Implemented** C1–C7, C9; **C8 partial**; Google ported, Bedrock not ported | In-repo HTTP+SSE provider stack behind `-tags liteprovider` |
| [`opencode-parity-todos.md`](opencode-parity-todos.md) | **In progress** (items 6, 15, 17, 19 done; retry section not started) | OpenCode parity: tool views, session screen, retry logic |
| [`session-screen-p0-parity.md`](session-screen-p0-parity.md) | **Proposal** — not implemented | Session screen P0 parity incl. typed `/` commands |
| [`design-phase4.md`](design-phase4.md) | **Partial** — Step 0 + data-model half of Step 1 done; rest planning | UI Phase 4: baseline/golden harness, agent identity colors, delegation tree |
| [`test-improvements-plan.md`](test-improvements-plan.md) | **Implemented** U1–U12; U4 (golden regen) blocked | Test suite runtime/stability work derived from `TESTS_IMPROVEMENTS.md` |
| [`TESTS_IMPROVEMENTS.md`](TESTS_IMPROVEMENTS.md) | **Analysis** (source for the plan above) | Read-only investigation of the Go test suite |
| [`custom-agents.md`](custom-agents.md) | **Implemented** v1; follow-ups NOT done | Markdown-defined named agents with YAML frontmatter |
| [`custom-agents-implementation.md`](custom-agents-implementation.md) | **Implemented** Groups A–H; follow-ups NOT done | Detailed build plan derived from `custom-agents.md` |
| [`reasoning-effort-selection.md`](reasoning-effort-selection.md) | **Proposal** — not implemented | User-selectable reasoning effort levels |
| [`provider-registration-migration.md`](provider-registration-migration.md) | **Proposal** — not implemented | Move provider registration/auth to packages + credential store |
| [`hooks-backlog.md`](hooks-backlog.md) | **Backlog** — unimplemented ideas | Future hooks features (not part of the current contract) |
| [`config-backlog.md`](config-backlog.md) | **Backlog** — unimplemented ideas | Future config features (not part of the current contract) |
| [`home-screen.md`](home-screen.md) | **Implemented** | DESIGN §3.3 home refinements: footer, status/hint rows, 44-col gate, wordmark, resume removal |
| [`lsp-mcp-perf.md`](lsp-mcp-perf.md) | **Implemented** (`perf/lsp-mcp-lifecycle`); race parity remains | LSP candidate index/catalog reuse, MCP idempotent init, per-workspace scoping |

Reference material (not plans): [`docs/design/DESIGN.md`](../design/DESIGN.md)
(Phase 3 design proposal, partially implemented),
[`docs/perf/findings.md`](../perf/findings.md) (investigation), and the
[`docs/audit/`](../audit/) reports.

## Known open items

High-signal items pulled from the plans above; the plan is authoritative for
detail.

- **`liteprovider`:** port AWS Bedrock onto the in-repo stack
  (SigV4/eventstream); Google (Gemini/Vertex) is now ported. Build C8's
  cross-tag golden parity harness. Bedrock is unavailable under
  `liteprovider,nobedrock` until then.
- **`build-size-and-time`:** Tier 4 remains analysis (not implemented).
- **`design-phase4`:** Step 1 agent identity colors and Step 2 delegation-tree
  primitives remain.
- **`test-improvements-plan`:** U4 golden regeneration is blocked on a working
  local toolchain.
- **`opencode-parity-todos`:** all P0/P1/P2 items except 6, 15, 17, 19, and the
  entire retry-logic section.
- **`lsp-mcp-perf`:** race/CI parity (needs a supported runner); the rest is
  done. `bench.yml` can be dispatched once merged to `main`.
