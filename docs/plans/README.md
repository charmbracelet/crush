# Plans and Todos — Status Board

**Design authority:** [`docs/design/DESIGN.md`](../design/DESIGN.md). This
board is the single source of truth for **status** only: it says where work
stands, not what the work means. Phase names and design decisions come from
DESIGN.md §5; if a plan here disagrees with DESIGN.md, DESIGN.md wins.

This directory (`docs/plans/`) is the home for tracked work. If a plan or todo
is not listed here, it is not tracked.

Last updated: 2026-12-10.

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
| [`liteprovider-implementation.md`](liteprovider-implementation.md) | **Implemented** C1–C9; Google ported, Bedrock not ported | In-repo HTTP+SSE provider stack behind `-tags liteprovider` |
| [`opencode-parity-todos.md`](opencode-parity-todos.md) | **In progress** (items 1, 6, 13–15, 17, 19 done; retry section not started) | OpenCode parity: tool views, session screen, retry logic |
| [`2026-12-09-session-nav-opencode-parity.md`](2026-12-09-session-nav-opencode-parity.md) | **Proposed** — not started | OpenCode v2.4.3 session navigation + slash parity: session family nav, one-line subagent rows (replaces the inline tree and peek pane), subagent picker, breadcrumb, session tabs, `/skills` selector |
| Session screen P0 (S0–S5) | S0–S5 **implemented** (PR #3) | Tracked in `docs/design/DESIGN.md` §§5–8; no separate plan file |
| Home screen (H1) | **Implemented** | Tracked in `docs/design/DESIGN.md` §§5.2, 8; no separate plan file |
| [`design-phase4.md`](design-phase4.md) | **Partial** — Steps 0–1 implemented; Step 2 planning only | UI Phase 4: baseline/golden harness, agent identity colors, delegation tree |
| [`test-improvements-plan.md`](test-improvements-plan.md) | **Implemented** U1–U12; U4 (golden regen) blocked | Test suite runtime/stability work derived from `TESTS_IMPROVEMENTS.md` |
| [`TESTS_IMPROVEMENTS.md`](TESTS_IMPROVEMENTS.md) | **Analysis** (source for the plan above) | Read-only investigation of the Go test suite |
| [`per-session-worktrees.md`](per-session-worktrees.md) | **Implemented** — Phases 0–4 done (per-location MCP deferred); persisted worktree inventory included | Per-session working directories/worktrees via a location runtime (OpenCode-style) |
| [`custom-agents.md`](custom-agents.md) | **Implemented** v1; follow-ups NOT done | Markdown-defined named agents with YAML frontmatter |
| [`custom-agents-implementation.md`](custom-agents-implementation.md) | **Implemented** Groups A–H; follow-ups NOT done | Detailed build plan derived from `custom-agents.md` |
| [`reasoning-effort-selection.md`](reasoning-effort-selection.md) | **Implemented** Phases 1–3; per-model `RecentModels` restore is a follow-up | User-selectable reasoning effort levels |
| [`provider-registration-migration.md`](provider-registration-migration.md) | **Proposal** — not implemented | Move provider registration/auth to packages + credential store |
| [`hooks-backlog.md`](hooks-backlog.md) | **Backlog** — unimplemented ideas | Future hooks features (not part of the current contract) |
| [`config-backlog.md`](config-backlog.md) | **Backlog** — unimplemented ideas | Future config features (not part of the current contract) |
| [`lsp-mcp-perf.md`](lsp-mcp-perf.md) | **Implemented** (`perf/lsp-mcp-lifecycle`); race parity remains | LSP candidate index/catalog reuse, MCP idempotent init, per-workspace scoping |
| [`rust-execution-supervisor.md`](rust-execution-supervisor.md) | **P0–P1 implemented** (stub provider); P2–P5 pending/follow-on | Rust execution supervisor before any Rust TUI: run loop, 429/retry, cancellation, background jobs, subagents behind the v1 proto seam; Rust replaces Go server, sole SQLite writer, execution-subset endpoints + client handshake fix |

Reference material (not plans): [`docs/design/DESIGN.md`](../design/DESIGN.md)
(design authority; status tracked here and in its §§4, 8),
[`docs/perf/findings.md`](../perf/findings.md) (investigation), and the
[`docs/audit/`](../audit/) reports.

## Known open items

High-signal items pulled from the plans above; the plan is authoritative for
detail.

- **`liteprovider`:** port AWS Bedrock onto the in-repo stack
  (SigV4/eventstream); Google (Gemini/Vertex) is now ported. The C8 cross-tag
  golden parity harness is complete. Bedrock is unavailable under
  `liteprovider,nobedrock` until then.
- **`build-size-and-time`:** Tier 4 remains analysis (not implemented).
- **`design-phase4`:** Step 2 delegation-tree projection primitives remain.
- **`test-improvements-plan`:** U4 golden regeneration is blocked on a working
  local toolchain.
- **`opencode-parity-todos`:** all P0/P1/P2 items except 1, 6, 13–15, 17, 19,
  and the entire retry-logic section.
- **`2026-12-09-session-nav-opencode-parity`:** proposed; when implemented it
  supersedes `DESIGN.md` §4's inline-delegation scope (nested-tool tree and
  peek pane) for subagent presentation.
- **`per-session-worktrees`:** Phases 0–4 are implemented: sessions carry a
  directory, a per-directory location runtime and coordinator router exist, the
  TUI switches one session at a time, and server/client mode has matching
  session-directory and worktree endpoints. Worktrees persist in a
  workspace-scoped inventory reconciled with Git, creating one moves the
  active session into it, busy-session moves are queued until the turn ends,
  moves are recorded as hidden transcript messages, per-location skills are
  discovered, and `--worktree` creates a worktree plus session from the CLI.
  Per-location MCP servers remain out of scope.
- **`lsp-mcp-perf`:** race/CI parity (needs a supported runner); the rest is
  done. `bench.yml` can be dispatched once merged to `main`.
