# Build Size and Compile Time

> Status: analysis only. Nothing here is implemented.
>
> Motivated by a 151 MiB local binary and long build times. The investigation
> was read-only: no build was run. All measurements come from the existing
> `crush` binary (commit `2da0a05e`, dirty tree) plus `go list`/`go tool nm`.

## Headline

- The observed binary is **151 MiB** because it was built with
  `CGO_ENABLED=1`, **no `-s -w`**, and **no `-trimpath`** (confirmed by
  `go version -m`). It is not a release-style build.
- Stripping a copy of that exact binary drops it to **108 MiB** (29% smaller)
  with no code changes.
- The real ceiling is dependency bloat: the generated OpenAI and Anthropic
  SDKs are **~12 MB of code**, roughly **22% of the entire binary**.
- Removing optional provider stacks, telemetry, the JS sandbox, and Turtle
  gets to **~86-88 MiB** and removes ~400 of 1,229 packages (the slowest ones).
- Replacing the generated SDKs with a focused HTTP/SSE client gets to
  **~63-65 MiB**, a true halving, and is the largest build-time win.
- This machine reports **2 CPUs**, which is the dominant local build-time
  constraint. No compiler flag fixes that; reducing the dependency graph does.

## Method

- Read `go.mod`, `Taskfile.yaml`, `.goreleaser.yml`, the CI workflows, and the
  existing binary's build metadata.
- Measured ELF sections with `readelf -SW`.
- Aggregated symbol sizes with `go tool nm -size`.
- Counted dependency packages with `go list -deps`.
- Measured the effect of stripping on a **copy** in `/tmp`; the repo binary was
  not modified and no build was performed.

## Anatomy of the 151 MiB binary

| Section | Size |
| --- | ---: |
| `.text` (code) | 45.2 MB |
| `.gopclntab` (runtime func/line table) | 44.6 MB |
| `.rodata` | 5.3 MB |
| `.noptrdata` | 4.4 MB |
| `.data` | 0.4 MB |
| `.debug_*` (DWARF) | 28.7 MB |
| `.symtab` + `.strtab` | 17.1 MB |
| `.bss` + `.noptrbss` (not on disk) | 36.1 MB |

Two consequences drive everything below:

1. **DWARF plus symbols are ~46 MB of removable weight.** `-ldflags="-s -w"`
   eliminates it.
2. **Code removal has ~2x leverage.** `.gopclntab` is almost as large as
   `.text` (44.6 vs 45.2 MB), so every 1 MB of code removed saves roughly
   2 MB of file. Getting from 108 MiB stripped to ~76 MiB requires deleting
   ~16-17 MB of code.

The 36 MB `.bss` is almost entirely
`crypto/internal/fips140/drbg.memory` (a 32 MiB entropy scratch buffer). It
does **not** affect file size and is only paged in if FIPS mode is used.
`GOFIPS140=off` is already set.

## Why the observed binary is fat

`go version -m crush` shows:

```
build	CGO_ENABLED=1
build	-buildmode=exe
build	GOARCH=amd64
build	GOOS=linux
build	GOAMD64=v1
```

No `-ldflags`, no `-trimpath`. The `Taskfile.yaml` build task already uses
`-s -w -trimpath` (`Taskfile.yaml:48`), and the release config uses
`-s -w` plus `-trimpath` (`.goreleaser.yml:80-83`). So the 151 MiB figure is a
local plain `go build`, not the shipped artifact.

Step zero:

```bash
CGO_ENABLED=0 GOEXPERIMENT=greenteagc \
  go build -trimpath -buildvcs=false \
  -ldflags="-s -w -buildid=" .
```

Measured effect: **151 MiB -> ~108 MiB**.

Avoid the AUR recipe's `-buildmode=pie -linkmode=external`
(`.goreleaser.yml:126-127`); it links slower and produces a larger binary.

## Code size by dependency

Text-only sizes from `go tool nm -size` (decimal MB). The "file impact" column
applies the ~2x code-to-file ratio.

| Dependency | Code | ~File impact |
| --- | ---: | ---: |
| `github.com/charmbracelet/openai-go` | 6.4 MB | ~12.8 MB |
| `github.com/anthropics/anthropic-sdk-go` | 5.5 MB | ~11.0 MB |
| `modernc.org/sqlite` | 2.1 MB | ~4.2 MB |
| `github.com/dop251/goja` (JS sandbox) | 1.9 MB | ~3.8 MB |
| `github.com/aws/aws-sdk-go-v2` + smithy | 1.5 MB | ~3.0 MB |
| `google.golang.org/genai` | 1.5 MB | ~3.0 MB |
| `charm.land/turtle/coreutils` | 1.4 MB | ~2.8 MB + 1.5 MB data |
| `google.golang.org/protobuf` | 0.8 MB | ~1.6 MB |
| `google.golang.org/grpc` | 0.6 MB | ~1.2 MB |
| `github.com/molecule-man/go-brrr` | 0.5 MB | ~1.0 MB + dict data |
| `github.com/itchyny/gojq` | 0.5 MB | ~1.0 MB |
| `github.com/goccy/go-json` (via PostHog) | 0.5 MB | ~1.0 MB |
| `github.com/alecthomas/chroma/v2` | 0.5 MB | ~1.0 MB |
| `go.opentelemetry.io/otel` | 0.3 MB | ~0.6 MB |
| `charm.land/catwalk` embedded model data | data | ~1.0 MB |
| `golang.org/x/text/collate` tables | data | ~1.0 MB |
| `github.com/mattn/go-runewidth` width LUT | bss | memory only |

Notable internal sizes: `internal/ui` is ~1.8 MB of text, `internal/agent`
~0.23 MB, and `internal/server` has a single 121 KB generated endpoint
function.

The two provider SDKs alone are ~12 MB of code and ~24 MB of file. They are
generated clients whose generic marshalling code is enormous:
`param.MarshalWithExtras` is 437 KB in the OpenAI fork and 260 KB in the
Anthropic SDK.

## Tier 1: make optional features build-tag optional (~20 MiB)

The codebase already has a strong build-tag culture (`internal/db/connect_*.go`,
platform files). Extend it. The provider imports are already isolated in
`internal/agent/coordinator.go:53-60` and `internal/agent/agent.go:31-36`.

| Feature | Tag | Code | ~File | Who loses it |
| --- | --- | ---: | ---: | --- |
| Bedrock/AWS | `nobedrock` | ~1.5 MB | ~3 MB | Bedrock users |
| Google/Vertex | `nogoogle` | ~1.5 MB | ~3 MB | Gemini/Vertex users |
| gRPC/protobuf/otel | falls out with Google | ~1.7 MB | ~3.4 MB | none directly |
| JS `execute` tool (`internal/codemode/runtime.go:14`) | `nojs` | ~1.9 MB | ~3.8 MB | JS sandbox users |
| Turtle coreutils (`internal/shell/coreutils.go:4`) | `noturtle` | ~1.4 MB | ~4.3 MB | embedded coreutils users |
| PostHog telemetry (`internal/event/event.go:15`) | `notelemetry` | ~0.8 MB | ~1.6 MB | telemetry only |
| `gojq` builtin (`internal/shell/jq.go:11`) | `noq` | ~0.5 MB | ~1.0 MB | `jq` builtin users |
| go-git (`internal/fsext/ls.go:16`) | tiny gitignore parser | ~0.06 MB | ~0.12 MB | none |

This is roughly **10-11 MB of code -> ~20 MiB of file** and ~400 packages.
Result: **~86-88 MiB**. It also removes the slowest-to-compile dependencies.

`CoreutilsOff` already exists at runtime, so `noturtle` is a natural build-time
counterpart.

## Tier 2: replace the generated provider SDKs (~22 MiB)

This is the only path to a true half of the original size.

- `github.com/charmbracelet/openai-go` is used by `openaicompat`,
  `openrouter`, `vercel`, and `azure`.
- `anthropics/anthropic-sdk-go` is used by `anthropic` and `bedrock`.

A focused hand-written client for chat completions plus streaming (HTTP + SSE
+ JSON) is maybe 3-5k LOC and covers the actual API surface Crush uses.

Payoff:

- ~11.9 MB of code removed -> **~23 MB of file**.
- ~410 generated source files removed -> large build-time cut.
- Result: **~63-65 MiB**, 57-59% smaller than today.

This can live in a fantasy fork or be upstreamed as a "lite" provider backend
behind a build tag, so the full SDKs remain available when wanted. It is the
highest-effort, highest-payoff option.

## Tier 3: on-disk compression (UPX)

A stripped 108 MiB Go binary typically compresses to **~40-55 MiB** with
`upx --best --lzma`. That literally halves or better. Caveats:

- Windows/macOS AV and Gatekeeper false positives.
- Startup decompression cost (tens to hundreds of ms).
- Breaks easy debugging/profiling and can obscure `go version -m`.
- Incompatible with code signing/notarization workflows.
- Many distribution packagers ban it.

Use only for a dedicated Linux/Windows "tiny" artifact, not the default macOS
release.

## Tier 4: smaller wins

- **Compress embedded assets**: catwalk model JSON is ~1.0 MB and Turtle data
  ~1.5 MB. Embed gzipped and decode lazily. Saves ~1.5-2 MB.
- **Drop `x/text/collate`** if only used for locale sorting: ~1 MB of data.
- **Consolidate YAML/JSON libraries**: the binary carries `gopkg.in/yaml.v2`,
  `yaml.v3`, `go.yaml.in/yaml/v3`, `v4`, and `goccy/go-yaml` (~0.5 MB). Pick
  one.
- **`go-runewidth` LUT** is 2.2 MB of `.bss` (memory, not disk); the `uniseg`
  path may avoid it.
- **Chroma**: ship a reduced lexer set or lazy-load lexers (~1 MB).
- **`go-brrr`/brotli**: request compression costs ~1.5 MB of file. Gate it
  behind a tag or use gzip only.

## Wild but viable

- **Split providers into separate binaries/plugins**: core `crush` (OpenAI,
  Anthropic, OpenRouter, OpenCode) at ~65 MiB, plus optional
  `crush-provider-bedrock`/`crush-provider-vertex` helpers downloaded on
  demand. Total install may grow, but the default download halves.
- **Build-time provider profiles**: ship `crush` (slim, default) and
  `crush-full` (all providers). Most users never touch Bedrock/Vertex.
- **Move the JS `execute` sandbox out of process**, or use a smaller
  interpreter (Starlark/Lua). Saves ~3.8 MB and removes goja from the graph.
- **`-linkshared`** against shared Go libs gives a tiny binary but requires
  shipping `libgo`; a distribution nightmare, listed only for completeness.

## Build time: diagnosis

- This machine reports **2 CPUs** (`nproc`). `go build` parallelism is capped
  at 2, so 1,229 packages compile two at a time. That is the dominant local
  cost.
- The binary was built with `CGO_ENABLED=1`, while `Taskfile.yaml:12` sets
  `CGO_ENABLED=0`. Alternating between `go build` and `task build` produces two
  different compile-cache universes and full rebuilds.
- `Taskfile.yaml:29-30` has a trap: `RACE` is set whenever `race.log` exists,
  and then `task build` silently adds `-race` (`Taskfile.yaml:48`). `-race`
  recompiles the entire graph with instrumentation and is 2-10x slower. No
  `race.log` exists right now, but a stale one would explain a slow build.
- `task test` runs `go test -race -failfast ./...` on every package. On 2
  cores this is the slowest possible default.
- `.github/workflows/build.yml:29-30` runs `go build -race ./...` and then
  `go test -race ./...`. The first step is redundant: the test step already
  compiles everything with race.

## Build time: levers, ranked

1. **Standardize the environment**: always `CGO_ENABLED=0`, never `-race` for
   local builds, `go build .` (not `./...`), `-buildvcs=false`, and keep
   `GOEXPERIMENT` consistent. Avoids cache thrash.
2. **Cut the dependency graph** (Tier 1). Removing AWS/Google/gRPC/protobuf/
   otel/Turtle removes ~400 packages, including the slowest compilers. Expect
   **40-55% less compile time**.
3. **Replace the generated SDKs** (Tier 2). Another ~410 files, mostly
   generated type-heavy code. Combined with step 2, build time can drop
   **60-70%**.
4. **Warm/shared cache**: CI already caches `~/.cache/go-build` and
   `~/go/pkg/mod` (`snapshot.yml`). Locally, do not clear `GOCACHE`; consider
   `GOCACHEPROG` for a shared/remote cache. The first cold build is always the
   slow one.
5. **Don't over-build in CI**: `.goreleaser.yml` builds up to **24 target
   combinations** (7 OS x 4 arches, minus ignores). Cross-OS builds recompile
   the entire graph per target. Cutting to Linux/macOS/Windows amd64+arm64
   reduces the matrix from 24 to **6 builds**, a ~75% CI reduction.
6. **Fix goreleaser `before.hooks`**: `.goreleaser.yml:37-43` invokes
   `go run .` four times (three completions plus the manpage). Each `go run`
   links the whole binary. Build once, then call `./crush completion ...` four
   times. Saves three full links per release.
7. **Avoid `-gcflags=all=-l`**: it speeds compilation but grows the binary and
   slows runtime.
8. **Consider `-gcflags=all=-dwarf=false`** alongside `-w`: slightly less
   compile/link work.

## Recommended sequence

1. **Now**: the `-s -w -trimpath` build -> **~108 MiB**.
2. **Small PR**: build tags for Bedrock, Google, telemetry, goja, Turtle,
   gojq, and go-git, wired into the coordinator provider registration.
   -> **~86-88 MiB** and **~45-55% faster builds**.
3. **Bigger PR (or fantasy fork)**: replace the OpenAI/Anthropic generated
   SDKs with a minimal HTTP/SSE client. -> **~63-65 MiB**, a true halving, and
   the largest build-time win.
4. **Distribution-only**: offer an optional UPX Linux/Windows artifact for
   users who want ~45 MiB, documented as slower-starting and AV-prone.

## Things not to do

- Do not use `-buildmode=pie` or `-linkmode=external` for release builds;
  both are slower and larger.
- Do not strip `.gopclntab`; it is required for stack traces and profiling.
- Do not rely on `-gcflags=all=-l` for size; it backfires.
- Do not ship UPX on macOS; signing and notarization will fight it.
- Do not delete `modernc.org/sqlite` casually; it is the selected desktop
  driver (`internal/db/connect_modernc.go:1`), and the alternative
  `ncruces` driver is only built on unsupported platforms
  (`internal/db/connect_ncruces.go:1`).

## Appendix: commands used

```bash
go version -m crush
readelf -SW crush
go tool nm -size crush | awk '...'
go list -deps -f '{{.Module.Path}}|{{len .GoFiles}}' . | awk '...'
cp crush /tmp/opencode/crush.strip && strip --strip-all /tmp/opencode/crush.strip
ls -l crush /tmp/opencode/crush.strip
```

No build was executed and the repository binary was not modified.
