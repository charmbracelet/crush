# Build Size and Compile Time

> Status: **Step 0, Tier 1, Tier 2, and Tier 3 implemented.** Step 0
> standardized the build flags; Tier 1 added build tags (`nobedrock`,
> `nogoogle`, `nojs`, `noturtle`, `notelemetry`, `noq`) and replaced go-git in
> `internal/fsext`; Tier 2 added the opt-in `liteprovider` tag (the in-repo
> HTTP+SSE provider stack, including the Google/Gemini/Vertex port) and its
> size/build-time numbers are measured (see the Tier 2 section); Tier 3 added
> an opt-in UPX workflow. Tier 4 remains analysis. **AWS Bedrock is not ported**
> and stays on its SDK under plain `liteprovider`; it is disabled under the pure
> combo `liteprovider,nobedrock,nogoogle`.
>
> Original investigation (commit `2da0a05e`): read-only, no build run. The
> implementation numbers below were measured later on `GOOS=android
> GOARCH=arm64` (Go 1.27.4); sizes are per-platform.

## Headline

- The observed binary is **151 MiB** because it was built with
  `CGO_ENABLED=1`, **no `-s -w`**, and **no `-trimpath`** (confirmed by
  `go version -m`). It is not a release-style build.
- Stripping a copy of that exact binary drops it to **108 MiB** (29% smaller)
  with no code changes.
- The real ceiling is dependency bloat: the generated OpenAI and Anthropic
  SDKs are **~12 MB of code**, roughly **22% of the entire binary**.
- Removing optional provider stacks, telemetry, the JS sandbox, and Turtle
  gets to **~98 MiB** with all six tags on this machine (measured; see the
  corrected Tier 1 section). The original ~86-88 MiB estimate assumed AWS,
  gRPC, and protobuf would fall out with `nobedrock`/`nogoogle`; they do not,
  because `fantasy/providers/anthropic` imports the SDK's Bedrock and Vertex
  clients unconditionally.
- Replacing the generated OpenAI and Google SDKs with focused HTTP/SSE clients
  behind the opt-in `liteprovider` tag removes the openai-go and genai stacks
  (**~12.8 MB file** for OpenAI alone, measured). `anthropics/anthropic-sdk-go`
  remains linked under plain `liteprovider` (via the SDK Bedrock path) and drops
  under any `nobedrock` combo, including `liteprovider,nobedrock,nogoogle`. The
  historical **~63-65 MiB** "true halving" figure is reached only by the pure
  combo; it still requires dropping the Anthropic SDK, which a later Bedrock
  port would enable.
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

## Tier 1: make optional features build-tag optional (implemented)

The codebase already had a strong build-tag culture (`internal/db/connect_*.go`,
platform files). Tier 1 extends it. Tags are opt-in: the default build keeps
every feature.

### Correction: dependency attribution

The original table misattributed several transitive dependencies. Verified with
`go mod why`:

- **AWS** (`aws-sdk-go-v2/config`), **gRPC** (`google.golang.org/api/transport/grpc`),
  and **protobuf** arrive via `fantasy/providers/anthropic` →
  `anthropic-sdk-go/{bedrock,vertex}`, not via `providers/bedrock` or
  `providers/google`.
- `fantasy/providers/bedrock` is a thin wrapper over `anthropic-sdk-go/option`;
  `fantasy/providers/{openrouter,vercel}` import `providers/google`
  unconditionally.

So `nobedrock` and `nogoogle` are **feature gates**, not dependency cuts. They
do not remove AWS/gRPC/protobuf/genai packages from the module graph. However,
removing Crush's own calls still lets the linker prune unreachable provider
code: `nogoogle` measured ~3.4 MiB smaller despite zero packages leaving the
graph, while `nobedrock` measured identical to the default.

### Measured results (android/arm64, Go 1.27.4)

Baseline: `CGO_ENABLED=0 GOEXPERIMENT=greenteagc go build -trimpath
-buildvcs=false -ldflags="-s -w -buildid="`. Default = **114.0 MiB**, 1197
dependencies.

| Tag | Feature removed | Binary (MiB) | Δ vs default | Deps removed |
| --- | --- | ---: | ---: | ---: |
| — | default (all features) | 114.0 | — | 0 |
| `noq` | `jq` builtin (`internal/shell/jq.go`) | 113.2 | −0.8 | 2 |
| `notelemetry` | PostHog (`internal/event/event.go`) | 111.2 | −2.8 | 27 |
| `noturtle` | Turtle coreutils (`internal/shell/coreutils.go`) | 111.1 | −2.9 | 136 |
| `nojs` | JS `execute` sandbox (`internal/codemode/runtime.go`) | 108.4 | −5.6 | 14 |
| `nogoogle` | Gemini/Vertex provider wiring | 110.6 | −3.4 | 0 |
| `nobedrock` | Bedrock provider wiring | 114.0 | 0.0 | 1 |
| all six | all of the above | **98.4** | **−15.6** | 180 |

The default size differs by platform (the doc's original 108 MiB was an
amd64/CGO build). Re-measure on the target platform; the deltas above are what
matter. go-git was removed separately in `internal/fsext` (no tag), pruning
go-git/gcfg/go-billy/sha1cd and taking the default dependency count from 1224
to 1197.

`CoreutilsOff` already exists at runtime, so `noturtle` is its build-time
counterpart. Under `noq`, `jq` falls through to the system binary on `PATH`.
Under `nojs`, the `execute` tool is not offered to the model. Under
`nogoogle`/`nobedrock`, selecting those providers fails fast with a
"disabled at build time" error. Under `notelemetry`, telemetry calls are
no-ops.

Run `./scripts/check-build-tags.sh` to build and test every tag, including the
four `liteprovider` combos and the lite dependency assertions. Full build-tag
matrix is the release gate; see §8 of the implementation plan.

## Tier 2: replace the generated provider SDKs (implemented, opt-in `liteprovider`)

Status: **implemented behind the opt-in `liteprovider` build tag.** The tag
selects the in-repo HTTP+SSE stack under `internal/agent/liteprovider`; default
builds still link all generated provider SDKs.

Measured on `GOOS=android GOARCH=arm64` (Go 1.27.4), stripped
(`-trimpath -buildvcs=false -ldflags="-s -w -buildid="`):

| Build | File | Δ vs default |
|---|---:|---:|
| default | 114.0 MiB | — |
| `liteprovider` | 90.5 MiB | −23.5 MiB (−20.6%) |
| `liteprovider,nobedrock,nogoogle` | 61.2 MiB | −52.8 MiB (−46.3%) |

Cold-build wall time on the same device (android/arm64, 8 cores, Go 1.27.4),
each build with a fresh `GOCACHE` so the standard library and every dependency
rebuild:

| Build | Cold build | Δ vs default | Deps |
|---|---:|---:|---:|
| default | ~346s (5m46s) | — | 1197 |
| `liteprovider` | ~272s (4m32s) | −74s (−21%) | 1167 |
| `liteprovider,nobedrock,nogoogle` | ~177s (2m56s) | −170s (−49%) | 767 |

Single-device cold numbers; one pure run was a 599s thermal/GC outlier and is
excluded (clean re-runs: 182s, 171s). Warm incremental builds are much faster
for all three and less differentiated.

The tag removes the **OpenAI and Google** SDK stacks: under plain
`liteprovider`, `github.com/charmbracelet/openai-go`, `google.golang.org/genai`,
and the `fantasy/providers/{openai,openaicompat,openrouter,vercel,azure,google}`
packages are gone. The measured **23.5 MiB** delta was captured before the
Google port, so removing genai too makes the current delta somewhat larger; it
already exceeded the ~12.8 MB file estimate because removing those providers
also prunes their transitive dependencies.

`anthropics/anthropic-sdk-go` **remains linked under plain `liteprovider`**:
`internal/agent/provider_bedrock.go` routes through `fantasy/providers/bedrock`,
which imports `fantasy/providers/anthropic`. It drops under any `nobedrock`
combo, including the pure combo `liteprovider,nobedrock,nogoogle`.

That pure combo measures **61.2 MiB**, reaching the historical **~63-65 MiB**
target this section previously rejected for the plain-lite case. The rejection
still applies to plain `liteprovider` (90.5 MiB): a true halving there remains
contingent on a later Bedrock phase that ports SigV4 signing (Google
Vertex/ADC is now ported onto the lite stack).

Dependency assertions (run by `scripts/check-build-tags.sh`):

- plain `liteprovider`: `go list -deps -tags liteprovider ./...` excludes
  `charmbracelet/openai-go`, `google.golang.org/genai`, and every
  `fantasy/providers/{openai,openaicompat,openrouter,vercel,azure,google}`
  package;
- `liteprovider,nobedrock`: the same command additionally excludes
  `fantasy/providers/anthropic` and `anthropics/anthropic-sdk-go`;
- pure `liteprovider,nobedrock,nogoogle`: additionally excludes the remaining
  Anthropic/Google SDK providers and packages (see the script for the exact
  grep patterns).

The implementation lives in Crush (`internal/agent/liteprovider`), not a
fantasy fork, so the full SDKs remain available in the default build. UPX
composition still applies:
`TINY_TAGS=liteprovider,... ./scripts/build-tiny.sh` composes the lite tag
with the existing tiny artifact.

## Tier 3: on-disk compression (UPX) (implemented, opt-in)

Implemented as an opt-in artifact: `scripts/build-tiny.sh` builds with the
Step 0 flags (optionally `TINY_TAGS=...`) and runs `upx --best --lzma`; the
`.github/workflows/tiny.yml` workflow is `workflow_dispatch`-only and uploads
Linux/Windows amd64+arm64 artifacts. It is deliberately **not** wired into
goreleaser, signing, notarization, or the release matrix. The script hard-fails
if `upx` is missing.

A stripped Go binary typically compresses to **~40-55%** of its size with
`upx --best --lzma`. Caveats:

- Windows/macOS AV and Gatekeeper false positives.
- Startup decompression cost (tens to hundreds of ms).
- Breaks easy debugging/profiling and can obscure `go version -m`.
- Incompatible with code signing/notarization workflows.
- Many distribution packagers ban it.

Use only for a dedicated Linux/Windows "tiny" artifact, not the default macOS
release. The implementation is `scripts/build-tiny.sh` plus
`.github/workflows/tiny.yml`.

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
  Anthropic, OpenRouter, OpenCode) plus optional
  `crush-provider-bedrock`/`crush-provider-vertex` helpers downloaded on
  demand. Total install may grow, but the default download shrinks.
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
2. **Cut the dependency graph** (Tier 1). The implemented tags remove 180
   packages all-tags (Turtle is the largest chunk at 136), including some slow
   compilers. AWS/gRPC/protobuf remain via `fantasy/providers/anthropic`.
3. **Replace the generated OpenAI and Google SDKs** (Tier 2, opt-in
   `liteprovider`). Removes the openai-go and genai stacks under the tag; the
   Anthropic SDK and its generated files remain unless `nobedrock` is also set.
4. **Warm/shared cache**: CI already caches `~/.cache/go-build` and
   `~/go/pkg/mod` (`snapshot.yml`). Locally, do not clear `GOCACHE`; consider
   `GOCACHEPROG` for a shared/remote cache. The first cold build is always the
   slow one.
5. **Don't over-build in CI**: `.goreleaser.yml` builds up to **24 target
   combinations** (7 OS x 4 arches, minus ignores). Cross-OS builds recompile
   the entire graph per target. Cutting to Linux/macOS/Windows amd64+arm64
   reduces the matrix from 24 to **6 builds**, a ~75% CI reduction.
6. **Fix goreleaser `before.hooks`** (done). `.goreleaser.yml` now builds
   `crush-gr` once and invokes it four times, instead of four `go run .` links.
7. **Avoid `-gcflags=all=-l`**: it speeds compilation but grows the binary and
   slows runtime.
8. **Consider `-gcflags=all=-dwarf=false`** alongside `-w`: slightly less
   compile/link work.

## Recommended sequence

1. **Done**: the `-s -w -trimpath -buildvcs=false -buildid=` build.
2. **Done**: build tags for Bedrock, Google, telemetry, goja, Turtle, gojq,
   plus the internal gitignore parser replacing go-git. Measured all-tags
   result: **98.4 MiB** on android/arm64 (−15.6 MiB), 180 fewer packages.
   (The original ~86-88 MiB estimate was too optimistic; see the corrected
   Tier 1 attribution.)
3. **Done, opt-in**: the `liteprovider` tag replaces the OpenAI and Google
   generated SDKs with minimal HTTP/SSE clients. It removes the openai-go and
   genai stacks; `anthropics/anthropic-sdk-go` stays linked under plain
   `liteprovider` (SDK Bedrock) and drops under any `nobedrock` combo, including
   `liteprovider,nobedrock,nogoogle`. The old **~63-65 MiB** projection is
   reached by the pure combo only; a later Bedrock port would close the gap.
4. **Done**: opt-in UPX Linux/Windows artifact (`scripts/build-tiny.sh`,
   `.github/workflows/tiny.yml`).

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
