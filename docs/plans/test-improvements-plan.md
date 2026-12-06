# Implementation Plan: Test Suite Improvements (Sections A–D of TESTS_IMPROVEMENTS.md)

Source analysis: `docs/plans/TESTS_IMPROVEMENTS.md` (read-only findings; no tests
were changed there). This plan converts those findings into small, ordered,
auditable work units. **Section B (time sinks) and Section C (failing tests)
come first; Section A (removable tests) comes last. Section D tests must not
be deleted or weakened under any unit.**

## 1. Objective

- Eliminate the two catastrophic runtime sinks: `internal/shell` (602s,
  real `npm install`) and `internal/cmd/clientserverrace` (575s, per-test
  `go build` + deadline waits).
- Stabilize the failing tests enumerated in `TESTS_IMPROVEMENTS.md` §C —
  **14 tests** (`TestCoderAgent/*` x9 + `TestDetachStderr` + clientserverrace
  x3 + `session-idle-140` = 9+1+3+1; the source header at
  `docs/plans/TESTS_IMPROVEMENTS.md:66` says "(16)" but its own bullets sum
  to 14 — cite the bullets, not the header): VCR cassette drift,
  `TestDetachStderr`, clientserverrace build/sandbox, one stale golden
  capture.
- Trim the secondary time sinks (`internal/ui/model` frame sweeps,
  `internal/backend` full-workspace boots) via `-short` gating, not deletion.
- Split `-race` out of the default local test loop so local iteration is fast
  while CI keeps full race coverage.
- Remove/consolidate the ~4 genuinely redundant tests in Section A.
- Never touch the vital "OG" tests listed in Section D.

## 2. Scope

**In scope**

- Test-only edits (`*_test.go`), `Taskfile.yaml`, docs updates
  (`AGENTS.md`, status note in `docs/plans/TESTS_IMPROVEMENTS.md`), and
  regeneration/committing of `docs/tui-comparison/goldens/*.txt`.
- One new test file: `internal/cmd/clientserverrace/main_test.go`
  (build caching + skip logic).
- No production-code changes. No changes to `.github/workflows/*`
  (CI must keep `go test -race -failfast ./...`).

**Out of scope**

- Deleting or weakening Section D tests (list in §3.4).
- Rewriting production behavior to make tests pass (except where a test
  asserts behavior that is itself buggy — report, do not "fix" silently).
- Replacing the `charm.land/x/vcr` dependency or changing its matcher.
- Running `task test`, `go test ./...`, or `go build` as a whole-suite
  verification step during this work (too slow on this machine).

## 3. Existing Architecture (grounded in the code)

### 3.1 Section B — time sinks

| Sink | Evidence | Mechanism |
| --- | --- | --- |
| `internal/shell` 602s | `internal/shell/command_block_test.go:74-81` case `allow npm local install` runs `shell.Exec(t.Context(), "npm install typescript")` at `:94` | `Exec` → interpreter middleware `blockHandler` (`internal/shell/run.go:409-426`) only rejects *blocked* commands; the allow case really executes npm and hangs on the network until the package test timeout. `t.Context()` has no deadline. Blocked cases (`:17-72`) never reach exec, so they are already safe. |
| `clientserverrace` 575s | `internal/cmd/clientserverrace/race_test.go:286-318` `buildCrushBinary` runs `go build` **per test**; deadline is derived from `t.Deadline()` (the 10-min package deadline), so an OOM-killed build waits out nearly the whole deadline. | Three tests build independently: `race_test.go:58`, `crash_log_test.go:18` (via `crushBinary`, `sandbox_test.go:15-27`), `run_signal_test.go:25`. No `TestMain` exists. `crushBinary` skips only for `-short`/Windows/no-`go` on PATH — **not** for a failing build. On this sandbox the `go` toolchain itself cannot even link (`dlsym` error), so every build attempt fails slowly. |
| `internal/agent` 133s / 9 failures | `internal/agent/agent_test.go:54-418` `TestCoderAgent` has **8 subtests** (`simple test`, `read a file`, `update a file`, `bash tool`, `glob tool`, `grep tool`, `write tool`, `parallel tool calls`); the report's "9" = 8 + the parent. Cassettes: `internal/agent/testdata/TestCoderAgent/prism-flash/*.yaml` (8 files). | `vcr.NewRecorder` defaults to `ModeRecordOnce` (`charm.land/x/vcr@v0.1.1/recorder.go:38-45`) and the custom matcher does **full request-body `reflect.DeepEqual`** (`matcher.go`), so any prompt/tool-schema drift invalidates a cassette. `task test:record` (`Taskfile.yaml:88-93`) wipes `internal/agent/testdata` and re-records; it needs `CRUSH_HYPER_API_KEY` + network. No `.env` exists and CI (`.github/workflows/build.yml`) has no such secret — CI only *replays* cassettes. |
| `internal/backend` 124s | Every `CreateWorkspace` call boots a real workspace: `config.Init` → `projects.Register` → `db.Connect(WithDataDirLock)` → `skills.DiscoverFromConfig` → `app.New` (`internal/backend/backend.go:449-563`). 48 `CreateWorkspace(` call sites, but in **exactly 10 test files** (31 of them in `backend_test.go`; verified by `grep -rn "CreateWorkspace(" internal/backend/*_test.go`). 15 sites call `SetCreateGrace(2 * time.Second)`. | No `testing.Short()` usage anywhere in `internal/backend` today. Cheap tests use `newTestBackend`/`insertTestWorkspace` (`backend_test.go:28-60`) and never boot. |
| `internal/ui/model` 75.9s | `internal/ui/model/framecache_oracle_test.go:111-123` `runFrameSweep` does `for i := range 200`, and each step calls `viewChecked` (`:19-28`) which renders **twice** (cached + uncached). Three sweeps: `TestFrameSweep_ScrollbarAlways` (`:125`), `_ScrollbarDefault` (`:131`), `_WithShellItems` (`:138`). | 200 × 2 renders × 3 tests ≈ 1200 full frame renders. |
| `internal/message` 35s | `message_test.go:845` `TestStalledSubscriberHoldsOnlyNewestUpdate` + `drainEvents` (`:831-841`) | Real assertion (debounce coalescing + must-deliver terminal updates). **Keep as-is — no unit for this.** |

### 3.2 Section C — failing tests

1. `TestCoderAgent/*` x9 — VCR cassette drift (see above).
2. `TestDetachStderr` (`internal/cmd/stderr_other_test.go:17-54`, build tag
   `!windows`) — exact-string assertion on process-wide fd-2 capture:
   `require.Equal(t, "go write\nchild write\nrestored write\n", string(got))`
   at `:52` and `os.Stderr.Fd() == 2` at `:53`. Any foreign write to
   `os.Stderr` during the capture window (background goroutine logging via
   `slog` default handler, harness noise) or a non-fd-2 stderr setup breaks
   it. Root cause is not determinable by reading alone — a targeted
   single-test run is required (allowed; it is one small test).
3. `clientserverrace` x3 — same build/sandbox failure as Section B.2.
4. `TestUIGoldenCaptures/session-idle-140`
   (`internal/ui/model/home_golden_test.go:75-106`) — all 8 goldens in
   `docs/tui-comparison/goldens/` **are tracked** (`git ls-files` shows all
   8; added in `cd463f46`), so the failure is content drift, not untracked
   files. Note: the working tree is *not* fully clean — the untracked
   `docs/plans/test-improvements-plan.md` exists — but that is unrelated to
   the goldens; do not treat "tree clean" as a precondition. Diagnosis must
   compare the current render against `session-idle-140.txt` (the test's
   `-update-ui-goldens` flag at `home_golden_test.go:22` regenerates it).

### 3.3 Section A — removable/consolidatable (4 items)

| Test | Location | Plan |
| --- | --- | --- |
| `TestValue_ZeroValue` | `internal/csync/value_test.go:20-28` | Delete; identical coverage to `TestValue_GetSet` (`:10`) plus `TestValue_Struct` (`:30`). `require` import stays (used by 8 other tests in the file). |
| `TestMap_InterfaceCompliance` | `internal/csync/maps_test.go:682-687` | Move the two `var _ json.Marshaler/Unmarshaler` lines to **package scope in `maps_test.go`** (keep the compile-time check, drop the test function). `encoding/json` remains used elsewhere in the file (`:378` etc.), so no import churn. |
| `TestError` (3 subtests) | `internal/event/event_test.go:69-120` | Collapse to a single subtest that sets `client = nil` and exercises all three call shapes (`Error("test error", "key", "value")`, `Error(nil)`, `Error(newDefaultTestError(...), ...)`). `newDefaultTestError` stays (`event_test.go:153`). |
| `..._StringEncodedWithWhitespace` | `internal/agent/tools/question_test.go:33-42` | Delete; `encoding/json` trims leading/trailing space inside the embedded JSON string, and `:21-31` already covers the double-encoded path. |

### 3.4 Section D — vital tests (DO NOT DELETE OR WEAKEN)

- `internal/config/load_test.go` (full file).
- All `internal/backend` integration tests (gating behind `-short` is
  allowed; deletion is not).
- `internal/ui/model/framecache_oracle_test.go` (trim iteration counts only;
  the cached-vs-uncached oracle must survive).
- `internal/permission` mode/race tests (`permission_test.go:86`
  `TestModeRace` — matters only under `-race`).
- `internal/herdr` nil/init guards (`client_test.go:121` `TestNilClientSafe`).
- cmd child-process tests (including `TestDetachStderr` — harden, don't drop).
- `TestEvents_NConsumers`.
- `synctest`-based request-guard tests (`internal/agent/request_guard_test.go`,
  `internal/csync` synctest tests).

## 4. Technical Design

### 4.1 `TestCommandBlocking` rewrite (U1)

- Keep the table-test shape and the blocked cases (`:17-72`) **unchanged** —
  they never execute the binary because `blockHandler` rejects first
  (`run.go:415-421`), and they are the only coverage that `Options.BlockFuncs`
  are wired into the interpreter and that the error surfaces from `Exec`
  with the `"is a dangerous command"` string. **They must stay on the
  `Exec` path** (see below).
- Convert the two non-echo *allow* cases from "execute for real" to static
  assertions via `IsCommandBlocked(command, funcs)` (already exported and
  covered pattern-wise by `TestIsCommandBlocked` at `:447`), **plus keep
  exactly one exec-based allow case using a harmless command**
  (`echo hello`, already present at `:28-36`) so the Exec wiring for the
  allow path stays end-to-end tested. (There are 3 allow cases total —
  echo stays on `Exec`; brew-list and npm-local become static.)
  - `allow different subcommand` (`brew list`, `:47-56`) → static assertion.
  - `allow npm local install` (`npm install typescript`, `:73-81`) → static
    assertion of `IsCommandBlocked(...) == false`; its blocker semantics are
    additionally already asserted in `TestArgumentsBlocker`
    (`:166-171`, `allow without required flag`).
- **Precisely one `shell.Exec` call *site* remains** (inside the table
  loop, branched on a `staticOnly` flag or split into a second static
  table). That single call site *executes multiple times* — once for each
  of the 4 blocked cases and once for the `echo hello` allow case — which
  is intended: the blocked cases executing through `Exec` is the only proof
  that `BlockFuncs` reach the interpreter and that the security error
  surfaces from `Exec` itself (not from a static helper). The static cases
  (`brew list`, `npm install typescript`) no longer reach that call site.
- Add a hard bound for the `Exec` call site:
  `ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)` — a future
  regression fails in 10s instead of hanging the package for 10 minutes.

### 4.2 clientserverrace: build once, skip when the sandbox cannot build (U2)

**File ownership after the refactor (avoids duplicate symbols):**

- New file `internal/cmd/clientserverrace/main_test.go`
  (`package clientserverrace_test`) **owns** everything build-related:
  `TestMain`, the bin dir, `repoRoot`, `buildCrushBinary`, the memoization
  wrapper, and the memoization unit test. `race_test.go` and
  `sandbox_test.go` must not define any of these names.
- `race_test.go` **loses** its `repoRootFromTest` (`race_test.go:261-281`)
  and `buildCrushBinary` (`race_test.go:283-318`) — delete both; they move
  (reshaped) into `main_test.go`.
- `sandbox_test.go` keeps `crushBinary(t)` as the single test-facing entry
  point.

**Signatures in `main_test.go`:**

```go
// TestMain creates the one bin dir for the whole package run and
// removes it after m.Run(). No *testing.T is available here: on
// failure print to os.Stderr and os.Exit(1).
func TestMain(m *testing.M)

// repoRoot walks up from the working directory to the go.mod. It
// replaces race_test.go's repoRootFromTest(t) and takes no *testing.T.
func repoRoot() (string, error)

// buildCrushBinary runs "go build -o binPath ." with CGO_ENABLED=0.
// It takes no *testing.T, creates no temp dir, registers no cleanup
// (TestMain owns the bin dir), and returns an error instead of
// t.Fatalf.
func buildCrushBinary(ctx context.Context, repoRoot, binPath string) error

// runBuildOnce memoizes a build function; cachedCrushBinary is the
// single memoized instance used by crushBinary(t).
func runBuildOnce(build func() (string, error)) func() (string, error)
var cachedCrushBinary = runBuildOnce(func() (string, error) { /* TestMain binDir + repoRoot + buildCrushBinary */ })
```

- `TestMain` (`defer`-style: `code := m.Run(); os.RemoveAll(binDir);
  os.Exit(code)`) creates one temp bin dir; `cachedCrushBinary` fails with
  a clear error if `TestMain` never set `binDir`.
- **Fixed build cap — no `t.Deadline()`.** `buildCrushBinary` derives its
  context as `context.WithTimeout(context.Background(), 5*time.Minute)`.
  Rationale (must be documented in a comment): the build runs behind
  `sync.Once`, so a deadline taken from the *first* caller's `t.Deadline()`
  would silently govern every later caller for the whole run
  (first-caller-wins); a fixed cap is deterministic and bounded. Delete the
  `deadline.Add(-30*time.Second)` logic at `race_test.go:301-305` entirely.
- **Memoization proof (invocation counting).** `main_test.go` declares a
  package-level `var buildCount atomic.Int32`, incremented **inside the
  real build closure** passed to `runBuildOnce` (so it counts real
  `go build` attempts only, never stub calls); `crushBinary` logs it via
  `t.Logf("crush binary build count: %d", buildCount.Load())` as a shared
  runtime marker. `main_test.go` also includes `TestRunBuildOnceMemoizes`:
  its own `runBuildOnce` instance wrapping a counting stub `build` func
  returning distinct values/errors on each call; call the wrapper twice;
  assert the stub ran **exactly once** and both calls returned the
  identical path *and* the identical error (memoizes errors too). This is a
  fast unit test — it never invokes `go build`. Static checks alone (one
  `exec.CommandContext(... "go", "build" ...)`) are necessary but not
  sufficient; the stub-count assertion plus `buildCount` prove the
  `sync.Once` path is actually taken at runtime.
- `crushBinary(t)` (`sandbox_test.go:15`) becomes the single entry point:
  existing skips (`-short`, Windows, no `go`) → `cachedCrushBinary()` → on
  error **`t.Skipf("skipping: crush binary unavailable: %v", err)`**.
  Rationale for skip-not-fail: CI already runs `go build -race ./...`
  (`build.yml:29`) before `go test`, so a real compile error fails CI one
  step earlier; in this sandbox the toolchain cannot link at all, so failing
  here would only burn the deadline again.
- `race_test.go:44-58`: drop its inline skip block and the
  `repoRootFromTest(t)`/`buildCrushBinary(t, repoRoot)` pair (`:57-58`)
  and call `crushBinary(t)` (the helper already contains the same skips).
- `crash_log_test.go:18` and `run_signal_test.go:25` keep calling
  `crushBinary(t)` — now cheap and cache-backed.

### 4.3 Frame sweep trimming (U3)

- In `framecache_oracle_test.go`, make the step count explicit:

  ```go
  func frameSweepSteps() int {
      if testing.Short() { return 30 }
      return 200
  }
  ```

  and use it in `runFrameSweep` (`:117`). Deterministic seeds (`1/2/3`) mean
  the `-short` run is a strict prefix of the full sweep, so no flakiness is
  introduced.
- **Decision (default chosen):** keep 200 for full runs (zero CI coverage
  loss — CI does not pass `-short`) and rely on `task test:short` (U5) for
  the local loop. If the parent wants the full-run package time down too,
  lower the non-short value to 120 in the same unit — flag this as an
  explicit choice in the PR description.

### 4.4 Backend `-short` gating (U7)

- Add one helper in `internal/backend/backend_test.go` next to
  `newTestBackend`:

  ```go
  // requireFullWorkspace skips tests that boot a real workspace in -short
  // mode: CreateWorkspace runs config.Init, db.Connect, skills discovery
  // and app.New for every call.
  func requireFullWorkspace(t *testing.T) {
      t.Helper()
      if testing.Short() {
          t.Skip("skipping full-workspace integration test in -short mode")
      }
  }
  ```

- **Cost boundary:** gate every test that reaches `CreateWorkspace(`;
  `newTestBackend`/`insertTestWorkspace`/`InsertWorkspaceForTest` tests are
  cheap and must stay ungated. **Verified inventory** (mechanically derived
  by mapping every `CreateWorkspace(` call line in
  `internal/backend/*_test.go` to its enclosing `func` — 48 call sites in
  **exactly 10 files**):

  | File | Call sites | Gated tests (insert `requireFullWorkspace(t)` at top of each) |
  | --- | --- | --- |
  | `backend_test.go` | 31 | **20 tests**: `TestPathDedupe_FullCreate` (:395), `TestPathDedupe_DifferentPaths_DifferentWorkspaces` (:429), `TestPathDedupe_FirstWinsKeepsOriginalEnv` (:455), `TestPathDedupe_Symlink` (:500), `TestPathDedupe_NonExistentPath` (:527), `TestCreateWorkspace_IdempotentSameClient` (:549), `TestPathDedupe_ParallelCreates` (:576), `TestPathDedupe_CaseVariant` (:626), `TestCreateWorkspace_RejectsBadClientID` (:647), `TestFirstWinsMismatch_LogsOnFlagDifferences` (:728), `TestFirstWinsMismatch_NoLogWhenIdentical` (:791), `TestChannelOptInBoundary_DuplicateCreate` (:822), `TestCreateWorkspace_PendingBalancedOnSuccess` (:1407), `TestCreateWorkspace_PendingBalancedAndReapsOnFailure` (:1434), `TestServer_CreateCancelsPendingIdleShutdown` (:1469), `TestRetireClient_RefusesLaterCreates` (:1766), `TestRetireClient_DuringPendingCreate` (:1788), `TestShutdownIfIdle_GrantedAndFinal` (:1866), `TestIdleShutdown_RefusesLaterCreates` (:1894), `TestShutdownWorkspaces_TearsDownEachOnceInParallel` (:1915) |
  | `config_test.go` | 2 | gate **inside** `newPublishingWorkspace` (:47, call at :59) → skips its **10 consumers**: `TestSetConfigField_PublishesConfigChanged` (:67), `TestRemoveConfigField_PublishesConfigChanged` (:74), `TestUpdatePreferredModel_PublishesConfigChanged` (:86), `TestSetCompactMode_PublishesConfigChanged` (:105), `TestSetProviderAPIKey_PublishesConfigChanged` (:112), `TestSetProviderAPIKey_WakesReauthWait` (:122), `TestMarkProjectInitialized_PublishesConfigChanged` (:136), `TestImportCopilot_PublishesConfigChanged` (:146), `TestRefreshOAuthToken_NoEventOnError` (:176), `TestDisableDockerMCP_PublishesConfigChanged` (:196). Plus a direct gate in `TestGlobalToggles_KeepRepositoryMCPOverrides` (:212, call at :222). **Blast radius of the helper gate: all 10 consumers skip in `-short` — that is intended** (each boots a real workspace via `CreateWorkspace`), but it must be stated in the commit message because any *future* cheap caller of `newPublishingWorkspace` would be skipped too. |
  | `backend_skills_test.go` | 2 | `TestBackend_WorkspaceSkillsIsolation` (:26) |
  | `initagent_test.go` | 1 | `TestInitAgent_JoiningClientsShareCoordinator` (:18) |
  | `mcp_teardown_test.go` | 5 | `TestTeardown_KeepsOtherWorkspacesMCP` (:23) |
  | `permission_test.go` | 1 | `TestSetPermissionMode_ReportedInWorkspaceProto` (:20) |
  | `projects_test.go` | 1 | `TestCreateWorkspace_RegistersProject` (:15) |
  | `prompt_overrides_test.go` | 3 | `TestBackend_CreateWorkspacePromptOverrides` (:28), `TestBackend_CreateWorkspacePromptMismatch` (:57), `TestBackend_CreateWorkspaceRejectsUnknownPrompt` (:99) |
  | `prompts_test.go` | 1 | `TestCreateWorkspace_PermissionPromptsWaitPerTopLevelSession` (:285, call at :290) — gate the test directly. **Do NOT gate `newPromptsTestBackend` (:23): it does not reach `CreateWorkspace`** (it uses `InsertWorkspaceForTest` at :30); gating it would wrongly skip its 6 consumers — `TestClientCurrentSession` (prompts:56), `TestSetCurrentSession_RepublishesPendingPermission` (prompts:178), `TestSetCurrentSession_RepublishesPendingQuestion` (prompts:241), `TestAnswerQuestion_RoutesByBatchRequestID` (question_test.go:17), `TestSetHostTheme` (theme_test.go:32), `TestSetHostTheme_Errors` (theme_test.go:69) — none of which boot a workspace. |
  | `teardown_shells_test.go` | 1 | `TestTeardown_LeavesOtherWorkspacesShellsRunning` (:16) |

  **Totals: 48 call sites, 10 files, 32 gate insertions (20 + 2 + 10)
  covering exactly 41 distinct test functions** (20 + 11 + 10).
- **Explicitly NOT gated** (verified cheap — they use
  `newTestBackend`/`insertTestWorkspace`/`InsertWorkspaceForTest`, never
  `CreateWorkspace`): `accepted_run_integration_test.go`,
  `reload_test.go`, `shell_command_test.go`, `settle_on_read_test.go`,
  `unwatched_run_test.go`, `agent_test.go`, `agent_runcomplete_test.go`,
  `channels_test.go`, `question_test.go`, `theme_test.go`, and — correcting
  an earlier draft of this plan — `TestRaceTwoClientsAttachOneDetaches`
  (:898), `TestExplicitDeleteThenAttach` (:943),
  `TestAttachClient_RacesWithTeardown` (:1009), the
  `TestSetCurrentSession_*` variants (:1093-1225), and
  `TestTeardown_DefersShutdownWhileCreatePending` (:1365): all of these use
  `newTestBackend`/`insertTestWorkspace` and must **stay ungated**.
- **Blast radius of shared-helper gating:** gating inside a helper skips
  *all* of its consumers. Only one helper qualifies:
  `newPublishingWorkspace` (10 consumers, listed above — all genuinely
  full-workspace). `newPromptsTestBackend` must not be gated (see table).
- Do **not** change any `SetCreateGrace`/`SetDetachGrace` durations: several
  tests deliberately set `time.Hour` to *prevent* timers firing
  (`backend_test.go:949,1016,1175,1278`) and others assert real expiry
  (`:1508-1523`). Timing semantics stay untouched; only *which tests run in
  -short mode* changes.

### 4.5 Taskfile split (U5)

Current `Taskfile.yaml:83-93`:

```yaml
test:
  cmds: [go test -race -failfast ./... {{.CLI_ARGS}}]
```

Target:

```yaml
test:        # local default loop — no race
  cmds: [go test -failfast ./... {{.CLI_ARGS}}]
test:race:
  desc: Run tests with the race detector (CI parity)
  cmds: [go test -race -failfast ./... {{.CLI_ARGS}}]
test:short:
  desc: Fast local loop — skips -short-gated integration tests
  cmds: [go test -short -failfast ./... {{.CLI_ARGS}}]
```

- CI is untouched: verified `Taskfile.yaml:83-86` is
  `go test -race -failfast ./...` and `.github/workflows/build.yml:29-30`
  runs `go build -race ./...` then `go test -race -failfast ./...`
  directly — `grep -rn "task test" .github/` returns nothing (no workflow
  invokes `task test`).
- `test:record` (`:88-93`) stays exactly as-is.
- **`test:race` must be documented prominently in `AGENTS.md`** (first-class
  bullet in "Build/Test/Lint Commands", not a footnote): dropping `-race`
  from the default `task test` means local runs no longer exercise
  race-only tests — notably `TestModeRace`
  (`internal/permission/permission_test.go:86`), which is a §3.4 Section D
  test that **only matters under `-race`**. The AGENTS.md text must state:
  `task test` = fast local loop (no race), `task test:race` = CI parity and
  mandatory before landing concurrency-sensitive changes,
  `task test:short` = fast local loop with `-short` gating.

### 4.6 VCR cassettes: re-record or gate (U8)

Diagnosis first (cheap, no full suite):

1. Read the first interaction body of
   `internal/agent/testdata/TestCoderAgent/prism-flash/simple_test.yaml`
   (it contains the exact request JSON) and compare the embedded system
   prompt / tool schema against the current sources:
   `internal/agent/templates/coder.md.tpl`, `internal/agent/templates/title.md`,
   `internal/agent/tools/*.md`, `internal/agent/hyper/provider.json`.
2. If ambiguous, run the **single** failing test
   (`go test -run 'TestCoderAgent/prism-flash/simple_test' ./internal/agent`)
   — `vcr.printDiff` logs a `cmp.Diff` of cassette vs request
   (`matcher.go:printDiff`), which names the drift precisely.

Then choose exactly one path:

- **Path A (preferred, needs `CRUSH_HYPER_API_KEY` + network):**
  `task test:record`, inspect `git diff --stat internal/agent/testdata`,
  commit the refreshed cassettes. No code change.
- **Path B (fallback when no key/network, e.g. this sandbox):** gate in
  `TestCoderAgent` before the loop:

  ```go
  if os.Getenv("CRUSH_VCR_TESTS") == "" {
      t.Skip("skipping VCR-backed TestCoderAgent; set CRUSH_VCR_TESTS=1 to run against recorded cassettes")
  }
  ```

  Document the new variable in `AGENTS.md`. **Intentionally NOT gated:**
  `internal/agent/request_guard_test.go:306` also uses VCR
  (`vcr.NewRecorder(t)` feeding `TestRequestTimeoutRunFinishMessage.yaml`)
  — that test is a Section D "synctest-based request-guard" test (§3.4) and
  must keep replaying its cassette regardless of the `CRUSH_VCR_TESTS`
  decision; the gate goes only at the top of `TestCoderAgent`.
  **Open question for the parent:**
  whether CI should start setting `CRUSH_VCR_TESTS=1` immediately (would
  re-expose the 9 failures until Path A lands) or only after cassettes are
  re-recorded. Default recommendation: land Path B + a follow-up issue for
  Path A; do not enable the var in CI until cassettes are fresh.

### 4.7 `TestDetachStderr` hardening (U6)

Diagnosis first: run only this one test
(`go test -run TestDetachStderr ./internal/cmd`) and record the actual
failure line. Then, without changing what the test *proves*:

1. Guard the environment assumptions:
   ```go
   if os.Stderr.Fd() != 2 { t.Skip("environment does not expose stderr as fd 2") }
   ```
   (checked before the first `unix.Dup(2)`), and skip if `Dup(2)` fails.
2. Replace the exact whole-buffer equality (`:52`) with **ordered unique
   markers**: write `detach-stderr:raw`, `detach-stderr:go`,
   `detach-stderr:child`, `detach-stderr:restored`, then assert all of:
   - `require.NotContains(got, "detach-stderr:raw")` (the whole point of
     `detachStderr`: raw fd-2 writes while detached are discarded to
     /dev/null — `stderr_other.go:27`),
   - `require.Equal(t, 1, strings.Count(got, "detach-stderr:go"))`,
     `1, strings.Count(got, "detach-stderr:child")` and
     `1, strings.Count(got, "detach-stderr:restored")` — exactly once each,
     so a duplicated write (e.g. a retried restore) also fails,
   - **ordering**: index of `detach-stderr:go` < index of
     `detach-stderr:child` < index of `detach-stderr:restored`
     (e.g. `strings.Index` comparisons), i.e. raw-absent, then
     go < child < restored.
   Foreign interleaved lines from background goroutines no longer fail the
   test, while every real guarantee remains asserted.
3. Keep the `os.Stderr.Fd() == 2` post-restore assertion (guarded by step 1).

### 4.8 Golden capture (U4)

Diagnosis first: run the single case
(`go test -run 'TestUIGoldenCaptures/session-idle-140' ./internal/ui/model`).

- If the diff shows a **legitimate** UI change: regenerate with
  `go test ./internal/ui/model -run TestUIGoldenCaptures -update-ui-goldens`,
  review `git diff docs/tui-comparison/goldens/` line by line (it is a
  baseline artifact — every changed line must be explainable by a recent UI
  commit), then commit.
- If the diff is **environment noise** (e.g., a field not covered by
  `golden.Normalize`/`golden.Strip`, `internal/ui/golden/golden.go:42-53`):
  fix the normalizer or the fixture instead of blindly overwriting, and
  re-run the single case to confirm.
- Never delete a golden file to make the test pass.

## 5. Interfaces & Dependencies

- **Test helpers touched:** `crushBinary`/`buildCrushBinary`/`repoRoot`
  (`clientserverrace` — all build helpers move into `main_test.go`;
  `race_test.go` deletes its copies), `runFrameSweep`/`viewChecked`
  (`ui/model`), `TestCommandBlocking` table (`shell`), `TestCoderAgent`
  entry (`agent`), `TestDetachStderr` (`cmd`), new `requireFullWorkspace`
  (`backend`).
- **New identifiers:** `TestMain` + `repoRoot` + `buildCrushBinary(ctx,
  repoRoot, binPath) error` + `runBuildOnce`/`cachedCrushBinary` +
  `buildCount` + `TestRunBuildOnceMemoizes` (all in clientserverrace
  `main_test.go`), `requireFullWorkspace` (backend), `frameSweepSteps`
  (ui/model), env var `CRUSH_VCR_TESTS` (agent, Path B only).
- **Existing knobs reused (do not reinvent):** `testing.Short()`,
  `-update-ui-goldens` flag, `task test:record`, `SetCreateGrace`,
  `t.Skipf`.
- **Cross-unit dependencies:** U7 (backend gating) is most useful together
  with U5's `test:short` target (soft dependency — can land in either order,
  but U5 first is cleaner; **if U5 slips, U7 is still independently
  verifiable with `go test -short ./internal/backend`**, see §8). U13
  (docs) depends on U5 and on U8's final Path-A/B decision. Everything else
  is independent.
- **Explicitly unchanged:** `.github/workflows/build.yml`, production code in
  `internal/shell`, `internal/backend`, `internal/cmd`, `charm.land/x/vcr`.

## 6. Implementation Tasks

Legend: **[P]** = can run in parallel with other wave members; **[S]** =
sequential after its noted dependency. Each unit = one semantic commit.

### Wave 1 — Section B/C critical fixes (all independent, run in parallel)

---

**U1 [P] — Rewrite `TestCommandBlocking` so it never executes package managers**
- Commit: `test(shell): stop running real package managers in TestCommandBlocking`
- Files: `internal/shell/command_block_test.go`
- Do:
  1. Add `ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)`
     around the single remaining `shell.Exec` call (imports: `context`,
     `time`).
  2. Convert `allow different subcommand` and `allow npm local install`
     cases to static `IsCommandBlocked(tt.command, tt.blockFuncs)` assertions
     (add a `staticOnly bool` field to the table, or split into a small
     second table) — no `Exec`, no process spawn.
  3. Keep blocked cases and the `echo hello` allow case on the `Exec` path.
- Behavior: package runs with zero network access; blocked-path coverage and
  the `"is a dangerous command"` assertion are unchanged (blocked cases
  still flow through `shell.Exec` — the only proof `BlockFuncs` reach the
  interpreter); npm/brew allow semantics stay covered by
  `TestArgumentsBlocker`.
- Depends on: nothing.
- Verify without slow runs: read the final file — grep that
  `npm install`/`brew install` no longer appear as `command:` values on any
  exec-path case; confirm **exactly one `shell.Exec` call *site*** remains
  (grep count of `.Exec(` == 1) and it is wrapped in a 10s timeout, and that
  the call site is still reached by the 4 blocked cases + the `echo hello`
  case (static read of the loop branch); `gofumpt -l internal/shell` prints
  nothing.

---

**U2 [P] — Build the crush binary once in `clientserverrace`, skip when the build fails**
- Commit: `test(cmd): build crush binary once in clientserverrace`
- Files: new `internal/cmd/clientserverrace/main_test.go`; edit
  `sandbox_test.go`, `race_test.go` (helpers only; test bodies unchanged).
- Do: implement §4.2 — with the exact signatures:
  `TestMain(m *testing.M)` (owns bin dir + cleanup),
  `repoRoot() (string, error)` (**moved into `main_test.go`**; delete
  `race_test.go:261-281` `repoRootFromTest`),
  `buildCrushBinary(ctx context.Context, repoRoot, binPath string) error`
  (**moved into `main_test.go`**, no internal `MkdirTemp`/`t.Cleanup`/
  `t.Fatalf` — delete `race_test.go:283-318`),
  `runBuildOnce`/`cachedCrushBinary` memoization with `buildCount`,
  `TestRunBuildOnceMemoizes` (invocation-count proof, no real build),
  fixed **5-minute** `context.WithTimeout` (no `t.Deadline()` — with
  `sync.Once`, a first-caller deadline would govern the whole run),
  `t.Skipf` on build failure, `race_test.go:44-58` switched to
  `crushBinary(t)`.
- Behavior: at most one `go build` per package run; a sandbox that cannot
  build (OOM, broken toolchain) skips all three tests in seconds instead of
  burning 575s. Fixes Section C item 3 (clientserverrace x3) in the same unit.
- Depends on: nothing.
- Verify: read the three call sites (`race_test.go:58`,
  `crash_log_test.go:18`, `run_signal_test.go:25`) and confirm all resolve to
  `crushBinary(t)`; confirm `grep -rn "repoRootFromTest\|buildCrushBinary"
  internal/cmd/clientserverrace` shows each name defined exactly once (in
  `main_test.go`) and `repoRootFromTest` gone entirely; confirm only one
  `exec.CommandContext(... "go", "build" ...)` exists in the package;
  confirm no `t.Deadline()` remains in the build path; confirm `TestMain`
  removes its temp dir; static read of `TestRunBuildOnceMemoizes` asserting
  stub-invocation count == 1; `gofumpt -l internal/cmd/clientserverrace`.
  (Optional targeted run: `go test -run 'TestRunBuildOnceMemoizes' ./internal/cmd/clientserverrace`
  — fast, never invokes `go build`.)

---

**U3 [P] — Trim frame-sweep iterations under `-short`**
- Commit: `test(ui): trim frame sweep iterations in -short mode`
- Files: `internal/ui/model/framecache_oracle_test.go`
- Do: §4.3 — `frameSweepSteps()` (30 in `-short`, 200 otherwise) used by
  `runFrameSweep`. Keep `viewChecked`, seeds, and the `putSkips` log line.
- Behavior: `-short` package time drops from ~76s to a few seconds; full-run
  coverage unchanged (unless the parent opts into the 120-step default).
- Depends on: nothing (pairs with U5 for effect).
- Verify: read the file — no literal `range 200` remains in the loop, the
  helper is the single source of step counts, all three `TestFrameSweep_*`
  still call `runFrameSweep`; `gofumpt -l internal/ui/model`.

---

**U4 [P] — Resolve `TestUIGoldenCaptures/session-idle-140`**
- Commit (regeneration path): `test(ui): refresh session-idle golden capture`
  (alternative if fixture-side fix: `test(ui): normalize session golden captures`)
- Files: `docs/tui-comparison/goldens/session-idle-140.txt` (and only other
  goldens proven to differ), possibly `internal/ui/golden/golden.go`.
- Do: diagnosis per §4.8, then regenerate + review the diff, or fix the
  fixture/normalizer. Never delete goldens; never weaken `golden.Assert`.
- Depends on: diagnosis run (single test only).
- Verify: `git diff --stat docs/tui-comparison/` shows only intended files;
  every changed line in the golden is attributable to a known UI commit
  (`git log --oneline -- internal/ui/`); the single test passes on re-run.

---

**U5 [P] — Split `-race` (and add `-short`) in the Taskfile**
- Commit: `chore(task): split race and short test targets`
- Files: `Taskfile.yaml`, `AGENTS.md` (test command section — U5 owns this
  section; no other unit may rewrite it).
- Do: §4.5 — `test` drops `-race`; new `test:race` and `test:short`;
  document all three in `AGENTS.md`, with **`task test:race` as a
  prominent first-class entry**: `TestModeRace`
  (`internal/permission/permission_test.go:86`) is a Section D test that
  only runs meaningfully under `-race`, so the default `task test` no
  longer exercises it — AGENTS.md must say `test:race` is CI parity and
  required before landing concurrency-sensitive changes.
- Behavior: local loop is ~2x faster without `-race`; CI unchanged
  (still `go test -race -failfast ./...` via `build.yml:30`).
- Depends on: nothing.
- Verify: read `Taskfile.yaml:83-100` and `AGENTS.md` test section;
  `grep -rn "task test" .github/` returns nothing (CI does not depend on
  the task); `test:record` byte-identical to before; `AGENTS.md` names all
  three tasks and calls out `test:race`/`TestModeRace`.

---

**U6 [P] — Harden `TestDetachStderr`**
- Commit: `test(cmd): make TestDetachStderr robust to environment stderr`
- Files: `internal/cmd/stderr_other_test.go`
- Do: diagnosis run of this single test, then §4.7 (fd-2 guard + ordered
  marker assertions + `NotContains` raw marker + per-marker
  `strings.Count(marker) == 1` + go<child<restored index ordering). Keep
  the build tag, the no-parallel constraint comment, and every behavioral
  guarantee.
- Behavior: passes when foreign lines reach stderr during the capture
  window; still fails if `detachStderr` stops discarding raw fd-2 writes,
  duplicates a write, breaks ordering, or breaks restore.
- Depends on: diagnosis run.
- Verify: read the final test and confirm the four markers cover the same
  four writes as today, that each is asserted with `strings.Count == 1`,
  raw is `NotContains`, and index order go<child<restored is asserted;
  confirm `stderr_other.go` production code untouched;
  `gofumpt -l internal/cmd`.

---

### Wave 2 — after Wave 1 (heavier / dependent)

---

**U7 [S after U5 (soft)] — Gate backend full-workspace tests behind `-short`**
- Commit: `test(backend): skip full-workspace tests in -short mode`
- Files: `internal/backend/*_test.go` — the **10 files with `CreateWorkspace`
  call sites** (`backend_test.go`, `config_test.go`,
  `backend_skills_test.go`, `initagent_test.go`, `mcp_teardown_test.go`,
  `permission_test.go`, `projects_test.go`, `prompt_overrides_test.go`,
  `prompts_test.go`, `teardown_shells_test.go`), nothing else.
- Do: §4.4 — add `requireFullWorkspace(t)` and insert it per the verified
  test→gate table: **32 insertions covering exactly 41 test functions**
  (20 in `backend_test.go`; 1 in `config_test.go`'s
  `newPublishingWorkspace` helper covering its 10 consumers + 1 direct in
  `TestGlobalToggles_KeepRepositoryMCPOverrides`; 10 across the other 8
  files). Gate inside `newPublishingWorkspace` — **do NOT gate
  `newPromptsTestBackend`** (no `CreateWorkspace`; 6 cheap consumers, see
  §4.4). Leave `newTestBackend`/`insertTestWorkspace` tests untouched,
  including the five `newTestBackend` files (`accepted_run_integration`,
  `reload`, `shell_command`, `settle_on_read`, `unwatched_run`) and the
  tests named in §4.4's "explicitly NOT gated" list. No timing constants
  changed.
- Behavior: `task test:short` skips the ~124s of workspace boots; full runs
  (CI) execute every test exactly as before (every gate body is only
  `if testing.Short() { t.Skip(...) }`, so a full run never triggers it).
  Section D requires these tests to remain in the full run.
- Depends on: U5 for the `test:short` entry point (**soft — if U5 slips,
  U7 is still fully verifiable with
  `go test -short ./internal/backend`**; see §8).
- Verify (static): re-run the call-line→enclosing-func mapping (the script
  used to build the §4.4 table) and confirm every mapped test has a gate;
  `grep -rn "requireFullWorkspace" internal/backend` → **33 lines**
  (1 helper definition + 32 call sites); `grep -rn "CreateWorkspace("
  internal/backend/*_test.go | wc -l` still 48 (no call sites removed);
  confirm no production file changed (`git status` shows only `_test.go`);
  `gofumpt -l internal/backend`.
- Verify (dynamic — controls; single package, bounded):
  1. **Positive control:** `go test -short -v ./internal/backend` — every
     one of the 41 table tests reports `--- SKIP` with the exact
     `requireFullWorkspace` message; count of that message == 41
     (catches under-gating).
  2. **Negative control:** the same run shows known-cheap tests *running*
     (not gate-skipped) — e.g. `TestAttachClient_WithoutPriorCreate`,
     `TestSendMessage_WorkspaceNotFound`,
     `TestReloadConfig_ReloadsEachWorkspace`, `TestClientCurrentSession` —
     proving the gate is not over-broad (catches a mis-placed helper gate).
  3. **Skipped-vs-total:** the run's executed+skipped test total equals the
     pre-change static total (120 top-level `func Test` in
     `internal/backend/*_test.go`); skipped-with-gate-message == 41 and no
     other test is skipped by our message. If the local `go` toolchain is
     broken (risk 6), these controls fall back to the static checks above
     plus CI (CI runs without `-short`, so the gate message must appear
     **zero** times in CI logs — see §8 flake watch).

---

**U8 [S] — Re-record or gate `TestCoderAgent` cassettes**
- Commit (Path A): `test(agent): re-record TestCoderAgent cassettes`
  — Path B: `test(agent): gate VCR coder agent tests behind CRUSH_VCR_TESTS`
- Files: `internal/agent/testdata/TestCoderAgent/**/*.yaml` (Path A) or
  `internal/agent/agent_test.go` + `AGENTS.md` (Path B).
- Do: diagnosis per §4.6, then exactly one path. Record the decision and the
  open CI question in the commit body (Path B).
- Behavior: `internal/agent` stops failing 9×; `task test:record` remains
  the re-record workflow either way.
- Depends on: diagnosis; Path A additionally needs key+network availability.
- Verify: Path A — `git diff --stat internal/agent/testdata` shows only
  cassette YAML, and `grep -c "interactions:"` still ≥1 per file. Path B —
  read `agent_test.go`: gate sits at the top of `TestCoderAgent` only (the
  8 subtests and all other agent tests untouched), `os` already imported.

---

### Wave 3 — Section A cleanups (after B/C; all independent, parallel)

---

**U9 [P] — `internal/csync`: drop `TestValue_ZeroValue`**
- Commit: `test(csync): drop TestValue_ZeroValue covered by GetSet`
- Files: `internal/csync/value_test.go:20-28`
- Verify: `grep -c "func Test" internal/csync/value_test.go` drops by 1;
  `require` still used; `gofumpt -l internal/csync`.

---

**U10 [P] — `internal/csync`: move Map interface compliance to package scope**
- Commit: `test(csync): assert Map JSON interfaces at package scope`
- Files: `internal/csync/maps_test.go:682-687`
- Do: replace the test function with package-level
  `var (_ json.Marshaler = (*Map[string, any])(nil); _ json.Unmarshaler = (*Map[string, any])(nil))`
  placed near the bottom of the file (note: current code uses
  `&Map[string, any]{}` — either form is fine; keep it compiling by using
  the same addressable form).
- Verify: no `func TestMap_InterfaceCompliance` remains; `encoding/json`
  still referenced elsewhere in the file; `gofumpt -l internal/csync`.

---

**U11 [P] — `internal/event`: collapse `TestError` subtests**
- Commit: `test(event): collapse TestError nil-client subtests`
- Files: `internal/event/event_test.go:69-120`
- Do: one subtest, `client = nil`, calls all three shapes from today's
  subtests, with a single `t.Cleanup` restore. Keep the explanatory comment
  (trimmed to one paragraph).
- Verify: `grep -n "t.Run" internal/event/event_test.go` shows one fewer
  subtest under `TestError`; `newDefaultTestError` still referenced;
  `gofumpt -l internal/event`.

---

**U12 [P] — `internal/agent/tools`: drop whitespace duplicate case**
- Commit: `test(tools): drop duplicate question params whitespace case`
- Files: `internal/agent/tools/question_test.go:33-42`
- Verify: `TestQuestionParamsUnmarshalJSON_StringEncodedArray` (`:21`) and
  `_InvalidString` (`:44`) remain; `gofumpt -l internal/agent/tools`.

---

### Wave 4 — documentation

---

**U13 [S after U5, U8] — Update docs to match reality**
- Commit: `docs: update test commands and test-suite status`
- Files: a short "Status (post-plan)" appendix at the end of
  `docs/plans/TESTS_IMPROVEMENTS.md` recording which units landed and the
  U8 Path-A/B decision.
- Do: **append only** — never rewrite the original analysis, and do **not**
  re-edit the `AGENTS.md` test-command section: U5 owns that section (U8
  Path B, if chosen, already owns its `CRUSH_VCR_TESTS` line in
  `AGENTS.md`). U13 makes no `AGENTS.md` edits.
- Verify: read both docs; every command mentioned exists in `Taskfile.yaml`;
  `git diff docs/plans/TESTS_IMPROVEMENTS.md` shows pure additions (no
  changed/deleted original lines); `git diff AGENTS.md` shows only U5's
  (and possibly U8's) hunks, none from U13.

---

### Dependency / parallelism summary

```
Wave 1 (parallel):  U1  U2  U3  U4  U5  U6
Wave 2 (after W1):  U7 (soft: U5)   U8 (needs its own diagnosis)
Wave 3 (parallel):  U9  U10  U11  U12        (independent of W1/W2; ordered after B/C per brief)
Wave 4:             U13 (after U5, U8)
```

No unit in Wave 1 conflicts with another (disjoint packages/files).
U2 alone fixes Section B.2 + Section C.3; U8 alone fixes Section B.3 +
Section C.1.

## 7. Acceptance Criteria

1. `grep -n "npm install\|brew install" internal/shell/command_block_test.go`
   shows those strings only as non-executed static-assertion inputs; the
   package has **exactly one `shell.Exec` call site** (executed by the 4
   blocked cases + the `echo hello` allow case), bounded by a 10s timeout;
   blocked cases still reach it through `Exec`.
2. `internal/cmd/clientserverrace` contains exactly one `go build` invocation
   (one `exec.CommandContext` site inside `buildCrushBinary`), reached
   through the `runBuildOnce`/`sync.Once` memoization — proven by
   `TestRunBuildOnceMemoizes` (stub invocation count == 1 across two calls)
   and the shared `buildCount` marker; `repoRoot`/`buildCrushBinary` are
   defined once, in `main_test.go`; the build uses a fixed 5-minute cap (no
   `t.Deadline()`); all three tests route through `crushBinary(t)`; a failed
   build produces `t.Skip`, not `t.Fatalf`.
3. `internal/ui/model` frame sweeps read their step count from one helper;
   `-short` runs use ≤30 steps; `framecache_oracle_test.go` still performs
   cached-vs-uncached equality checks.
4. Backend gating is checkable against the explicit test→gate table in
   §4.4: all **48** `CreateWorkspace(` call sites in the **10** listed
   files are covered by **32** `requireFullWorkspace` insertions gating
   exactly the **41** table tests; `grep -rn "requireFullWorkspace"
   internal/backend` yields 33 lines (1 def + 32 uses); the dynamic
   controls hold (`go test -short -v ./internal/backend`: gate-message
   skip count == 41, negative-control cheap tests run, executed+skipped
   total == 120 top-level tests); none of the §4.4 "explicitly NOT gated"
   tests is gated; no test deleted; no production `.go` file modified.
5. `task test` runs without `-race`; `task test:race` runs with it and is
   documented prominently in `AGENTS.md` (with the `TestModeRace`
   rationale); `task test:short` runs with `-short`; `task test:record`
   unchanged; `.github/workflows/build.yml` unchanged.
6. `TestCoderAgent` either replays fresh cassettes (Path A) or skips with an
   explicit env-var message (Path B); `AGENTS.md` documents the variable.
7. `TestDetachStderr` still asserts discard-while-detached
   (`NotContains` raw marker), uniqueness (`strings.Count == 1` per
   marker), ordering (raw absent; go < child < restored), and restore, but
   tolerates foreign stderr lines and non-fd-2 setups.
8. `TestUIGoldenCaptures/session-idle-140` passes; all 8 goldens remain
   tracked; no golden deleted.
9. Section A: the four identified tests/consolidations are gone or moved;
   no other test removed.
10. Section D list (§3.4) untouched — verified by reading each named file
    before/after (`git diff` shows no removal of those tests).
11. `gofumpt -l` prints nothing for every touched directory; all new log/skip
    messages start with a capital letter (repo lint rule).

## 8. Testing Strategy

- **Primary verification is static** (per-unit "Verify" steps): reading the
  final code, `grep` inventories (call-site ↔ gate pairing, single-build
  proof, no-orphan-import checks), `git diff` review, and `gofumpt -l`.
- **Allowed targeted runs** (single test, single package — bounded and fast):
  - diagnosis runs for U4 (`TestUIGoldenCaptures/session-idle-140`),
    U6 (`TestDetachStderr`), U8 (`TestCoderAgent` one subtest);
  - post-fix confirmation runs of those same single tests;
  - U7's controls: `go test -short -v ./internal/backend` (with gates in
    place this runs only cheap tests; **independent of U5** — works even
    if the Taskfile unit has not landed, by passing `-short` directly);
  - U2's memoization unit test:
    `go test -run 'TestRunBuildOnceMemoizes' ./internal/cmd/clientserverrace`
    (never invokes `go build`).
- **Not to be run during this work:** `go test ./...`, `task test`,
  `go build ./...`, `task test:record` (unless Path A is approved and a key
  is available — that run is explicitly scheduled, ~1h budget, not part of
  the local loop).
- **Regression safety:** CI (`build.yml`) continues to run the full suite
  with `-race` on three OSes and `go build -race ./...` first, so any
  compile break introduced here fails CI before tests run — this is why
  skip-on-build-failure in U2 is safe.
- **Flake watch:** after landing, check the next CI run for new skips
  (`-short` should never be used in CI, so the `requireFullWorkspace`
  skip message must appear **zero** times in CI logs — that is the
  full-suite control for U7; `CRUSH_VCR_TESTS` should be unset
  until Path A lands).

## 9. Risks & Open Questions

1. **U8 Path B reduces CI coverage** until cassettes are re-recorded.
   Requires a parent decision (default: Path B now + follow-up for Path A;
   do not set `CRUSH_VCR_TESTS=1` in CI yet).
2. **Root cause of `TestDetachStderr` is not provable by reading.** If the
   single-test run shows a failure mode other than foreign-line pollution
   (e.g., `Dup(2)` unsupported), adjust the guard accordingly — the marker
   assertions are still the right hardening.
3. **Golden drift cause unknown until U4's diagnosis.** If the drift is a
   normalizer gap, regenerating would silently bake environment quirks into
   the baseline — inspect `git diff` before committing.
4. **Frame-sweep step count** — keeping 200 for full runs preserves CI
   coverage but leaves full local runs at ~76s for that package; lowering to
   ~120 is a one-line follow-up decision for the parent.
5. **Backend gating breadth** — 41 tests gated per the verified §4.4
   table (20 + 11 + 10); the only shared-helper gate is
   `newPublishingWorkspace` (10 consumers, all full-workspace). If the
   parent wants a smaller blast radius, gate only the tests that dominate
   the 124s (measure with one `go test -run <Test> -json ./internal/backend`
   per candidate before choosing) — but any reduction must update the §4.4
   table and acceptance criterion 4 together. Do not gate
   `newTestBackend`-based state-machine tests or `newPromptsTestBackend`
   consumers.
6. **`go` toolchain is broken in this sandbox** (link error in `go` itself),
   which is precisely why U2 must skip rather than fail — but it also means
   nothing in this plan can be compile-verified here; rely on CI.
7. **Section D protection** — any diff that removes one of the §3.4 tests is
   a plan violation, even if a unit's acceptance criteria appear to allow it.

## 10. Handoff Instructions (for the implementation agent)

1. Work wave by wave: Wave 1 units are independent — implement and commit
   them one at a time (small, focused commits; semantic prefixes
   `test:`, `chore:`, `docs:`), but they may be authored in any order.
2. For each unit: read the referenced files **first**, apply the edit, then
   run the unit's static verification (`grep`, `git diff`, `gofumpt -l`).
   Do not run `go test ./...`, `go build ./...`, or `task test`.
3. Diagnosis/targeted single-test runs are permitted only for U4, U6, U8,
   U7 (`go test -short -v ./internal/backend`) and U2
   (`go test -run TestRunBuildOnceMemoizes ./internal/cmd/clientserverrace`)
   — see §8; capture the output and fold the finding into the unit's
   decision. In particular U7's controls run even if U5 has not landed.
4. U8: attempt Path A only if `CRUSH_HYPER_API_KEY` and network are actually
   available; otherwise Path B and record the open question in the commit
   body. Never fabricate cassette content by hand.
5. Formatting: run `gofumpt -w` on every touched directory (or `task fmt`).
   Comments on their own lines start capitalized and end with a period.
   Skip/log messages start with a capital letter (enforced by
   `scripts/check_log_capitalization.sh` via `task lint:log`).
6. Keep `git status` clean between units; never stage unrelated files; do
   not touch `.github/workflows/`, production `.go` files, or Section D tests.
7. Finish with U13 (docs) — append-only; never re-edit the AGENTS.md
   test-command section (U5 owns it) — then report: units landed, commit
   hashes, the U8 path chosen, the U4 diagnosis outcome, and any acceptance
   criterion that could not be statically verified here (it must then be
   verified by CI).
