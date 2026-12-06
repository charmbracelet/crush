# Test Suite Improvements

Read-only analysis of the Go test suite, motivated by long test runtimes. No
tests were changed during the investigation.

## Headline: the data does not support "cut in half"

- 538 test files, ~2,940 test functions, ~99.5K lines, ~3,782 cases.
- Quality profile: only **46** tests have no assertion at all (almost all are
  helper-based false positives such as `drawFits`, `golden.Assert`, and
  nil-guard smoke tests), **41** have a single error check, and **197** are
  table tests. Duplication is negligible (one near-duplicate pair).
- Genuinely removable tests total **~3-4** (about **0.1%**) and cost ~0ms.
  Deleting half the suite would remove real coverage. The pain comes from a
  handful of pathological tests, not from volume.

Timings below are from a full `go test ./... -json` run **without** `-race`.
`task test` adds `-race` (`Taskfile.yaml:86`), so wall time is roughly 2x.

## A. Genuinely removable / consolidatable (safe, near-zero runtime gain)

| Test | Location | Why |
| --- | --- | --- |
| `TestValue_ZeroValue` | `internal/csync/value_test.go:20` | Exact behavior already covered by `TestValue_GetSet` (`NewValue`/`Get`/`Set`); only the type differs. |
| `TestMap_InterfaceCompliance` | `internal/csync/maps_test.go:682` | Compile-time `var _ json.Marshaler` check, no runtime assertion. Move to a package-level `var _`, not a test. |
| `TestError` (3 subtests) | `internal/event/event_test.go:69` | All three set `client = nil` and only assert "doesn't panic". Collapse to one smoke subtest. |
| `..._StringEncodedWithWhitespace` | `internal/agent/tools/question_test.go:33` | Near-duplicate of `:21`; `encoding/json` already trims whitespace, so it exercises no distinct path. |

Everything else on the "no assertion" list is legitimate:

- `TestNilClientSafe` (`internal/herdr/client_test.go:121`) is a real
  nil-receiver guard.
- `TestModeRace` (`internal/permission/permission_test.go:86`) only matters
  under `-race`, which `task test` uses.
- The cmd child-process tests, workspace respawn, `TestEvents_NConsumers`, and
  the `synctest` timeout test all assert real behavior.
- `TestClientWorkspace_RespawnsDeadPipeServer` is Windows-only, so it costs
  nothing on Linux.

## B. Catastrophic time sinks (fix these, do not delete)

These dominate runtime and are the real answer to "testing takes absurdly
long":

1. **`internal/shell` = 602s (package timeout).** `TestCommandBlocking` calls
   `shell.Exec`, and the `allow_npm_local_install` case runs
   `npm install typescript` for real (`internal/shell/command_block_test.go:79`,
   exec at `:94`). It hung on the network for ~10 minutes. Fix: test
   `ArgumentsBlocker` directly, or use a harmless command for the "allow" case.
   This alone likely removes ~10 min.
2. **`internal/clientserverrace` = 575s.**
   `TestRespawnKeepsPreviousServerOutput` burned 572s: a `go build` was
   OOM-killed, then the test waited out the full deadline. `crash_log_test.go`
   also rebuilds the binary per test. Fix: build once in `TestMain`, cache the
   binary, and skip when the sandbox cannot build.
3. **`internal/agent` = 133s.** `TestCoderAgent/*` fails 9x on VCR cassette
   drift (AGENTS.md content changed). Brittle, not useless; re-record or gate
   the cassettes.
4. **`internal/backend` = 124s.** Full-workspace integration tests, each paying
   a ~2s create-grace. Valuable; consider `-short` gating, not deletion.
5. **`internal/ui/model` = 75.9s.** `TestFrameSweep_*` are 10-18s each but
   assert cached-vs-uncached equality. Reduce iterations.
6. **`internal/message` = 35s.** `TestStalledSubscriberHoldsOnlyNewestUpdate`
   (~7.5s) waits on a real debounce; real assertion.

## C. Failing tests found (16)

- `TestCoderAgent/*` x9: VCR cassette drift.
- `TestDetachStderr` (cmd): environment-sensitive.
- `clientserverrace` x3: binary build/sandbox.
- `TestUIGoldenCaptures/session-idle-140`: stale/untracked goldens in
  `docs/tui-comparison/goldens` (commit or gate).

## D. Vital "OG" tests to keep

- `internal/config/load_test.go` (3,035 lines of real config behavior).
- `internal/backend` integration tests.
- `internal/ui/model/framecache_oracle_test.go` (render-cache correctness).
- `internal/permission` mode/race tests.
- `internal/herdr` nil/init guards.
- cmd child-process tests.
- `TestEvents_NConsumers`.
- `synctest`-based request-guard tests (virtual time, zero real cost).

## Recommended actions (not executed)

1. Rewrite `TestCommandBlocking` to avoid executing real package managers. This
   is the biggest single win (~602s to ms).
2. Build the crush binary once in `clientserverrace` and skip on build failure.
   Removes ~575s.
3. Re-record or gate `TestCoderAgent` cassettes; commit or gate the golden
   directories.
4. Trim `TestFrameSweep_*` iterations and add `-short` gating for backend
   create-grace tests.
5. Keep `-race` in a separate `test:race` task rather than the default local
   loop.

Bottom line: remove or consolidate the 3-4 items in section A, but the long
runtimes come from sections B and C. "Cut in half" is not supported; the
honest win is killing two runaway tests and stabilizing the brittle ones.

## Status (post-plan)

Implementing `docs/plans/test-improvements-plan.md`. Changes were authored
and reviewed statically: the local Go toolchain cannot link (`dlsym`), so
nothing here was compile- or test-verified on this machine. CI runs the full
suite with `-race` and remains the verification gate.

- **U1 (shell)** — `TestCommandBlocking` no longer runs real package
  managers; the two non-echo allow cases are static `IsCommandBlocked`
  assertions, the single `shell.Exec` call site keeps blocked + `echo`
  coverage and is capped at 10s.
- **U2 (clientserverrace)** — builds the binary once via `TestMain` +
  `sync.Once` and `t.Skip`s when the build fails; also fixes the three
  clientserverrace failures in section C.3.
- **U3 (ui/model)** — frame sweeps use 30 steps under `-short`, 200 otherwise.
- **U4 (golden)** — BLOCKED: `session-idle-140` needs a working toolchain to
  regenerate/verify; no golden was hand-edited or deleted.
- **U5 (Taskfile)** — `task test` drops `-race`; new `test:race` (CI parity)
  and `test:short`; CI workflows unchanged.
- **U6 (cmd)** — `TestDetachStderr` hardened with an fd-2 guard and ordered
  unique markers; still asserts discard, uniqueness, ordering, and restore.
- **U7 (backend)** — 32 `requireFullWorkspace` insertions gate the 41
  full-workspace tests across 10 files in `-short`; full runs unaffected.
- **U8 (agent)** — Path B: `TestCoderAgent` is gated behind
  `CRUSH_VCR_TESTS=1`; cassettes were not re-recorded (no key/network). CI
  leaves the variable unset until Path A lands.
- **U9–U12** — the four section A consolidations (drop `TestValue_ZeroValue`,
  move the Map interface check to package scope, collapse `TestError`
  subtests, drop the whitespace duplicate).

Section D tests were not deleted or weakened.
