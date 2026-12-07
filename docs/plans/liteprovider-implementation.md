# Implementation Plan: Tier 2 — `liteprovider` opt-in lite HTTP+SSE provider stack

Status: **implemented** (C1–C9) on branch `provider-lite`, plus the
**Google (Gemini/Vertex) lite port**. Companion
doc: `docs/plans/build-size-and-time.md` (Tier 2 section; updated in C9).

## Remaining work (not done)

- **AWS Bedrock is NOT ported.** It still runs on the generated SDK
  (`fantasy/providers/bedrock`) and is **disabled** under the pure combo
  `liteprovider,nobedrock,nogoogle`. Porting it onto the in-repo stack requires
  AWS SigV4 + eventstream signing. Until then, build with plain `liteprovider`
  (or the default build) to keep Bedrock available.
- **Google (Gemini/Vertex) IS ported** to `internal/agent/liteprovider/google`,
  including Vertex ADC token exchange and Vertex-hosted Claude delegation to the
  lite anthropic client. Plain `liteprovider` and all `nobedrock` combos drop
  `fantasy/providers/google` and `google.golang.org/genai`; only the pure combo
  still disables Google via `nogoogle`.
- **C8 golden parity harness is complete.** Per-protocol SSE fixtures,
  error-body fixtures, request-shape assertions, and JSON wrapper round-trip
  tests are landed. The cross-tag SDK-vs-lite capture/compare harness covers the
  streaming `StreamPart` path, non-streaming `Generate`, HTTP error-body
  mapping, and `GenerateObject`/`StreamObject` structured output for OpenAI Chat
  Completions, OpenAI Responses, and Anthropic Messages
  (`internal/agent/parity`). Registration/decode-type parity runs across all
  four tag combos in `internal/agent/liteprovider/anthropic`.

## 1. Objective

Replace Crush's dependency on the generated OpenAI SDK (`github.com/charmbracelet/openai-go`) with an in-repo, hand-written HTTP+SSE provider stack, behind a new opt-in build tag `liteprovider`. Under `-tags liteprovider`, Crush must:

- speak all three wire protocols Crush actually uses — **OpenAI Responses**, **OpenAI Chat Completions**, **Anthropic Messages** — plus the compat provider personalities (openai-compat, openrouter, vercel, azure) built on those cores;
- stop importing `charm.land/fantasy/providers/{openai,openaicompat,openrouter,vercel,azure}` and `github.com/charmbracelet/openai-go` entirely (verified: all five SDK provider packages transitively import openai-go);
- preserve option/metadata **JSON session compatibility** (same global type IDs, byte-identical wrapper encoding) without importing the SDK packages;
- leave the default (untagged) build behaviorally unchanged and its dependency graph untouched.

`anthropics/anthropic-sdk-go` **stays linked** under plain `liteprovider` because of the SDK Bedrock path (`internal/agent/provider_bedrock.go` → `fantasy/providers/bedrock` → `fantasy/providers/anthropic`); it drops out in every `nobedrock` combo, including the pure combo `liteprovider,nobedrock,nogoogle`. Google no longer links any SDK provider: `internal/agent/provider_google.go` → `internal/agent/liteprovider/google` and `internal/message/content_google.go` talk to the REST API directly. The honest size claim for this tier is the **OpenAI + Google SDK stacks only (~12.8 MB file)** — do **not** claim the doc's historical "~23 MB / 63–65 MiB" figure.

## 2. Scope

### In scope

- New package tree `internal/agent/liteprovider/` (shared SSE + HTTP transport; openai chat; openai responses; anthropic messages; openaicompat; openrouter; vercel; azure), all carrying `//go:build liteprovider`.
- Paired `//go:build liteprovider` / `//go:build !liteprovider` wiring in:
  - `internal/agent/coordinator.go` (serving dispatch, option parsing, builders),
  - `internal/agent/agent.go` (reasoning metadata, cache control, prism/openrouter cost extraction),
  - `internal/message/content.go` (replay + `ResponsesData` field typing),
  - `internal/agent/hyper` (`HeaderFunc`).
- Same-API-surface mirroring of the SDK packages (identical `Name` constants, `ParseOptions`/`ParseResponsesOptions`, `With*` options, `New`) so paired files differ only in import paths.
- Registered type IDs (must all be re-declared with identical JSON tags + wrapper methods):
  - `openai.options`, `openai.file_options`, `openai.metadata`,
  - `openai.responses.options`, `openai.responses.metadata`, `openai.responses.reasoning_metadata`, `openai.responses.web_search_call_metadata`,
  - `anthropic.options`, `anthropic.reasoning_metadata`, `anthropic.cache_control_options`, `anthropic.web_search_result_metadata`,
  - `openai-compat.options`, `openai-compat.content_extra_fields`,
  - `openrouter.options`, `openrouter.metadata`,
  - `vercel.options`, `vercel.metadata`.
  - (`azure` registers nothing; it stores openai-typed values under key `"azure"` — mirrored.)
- Tests: `httptest` fakes, checked-in SSE fixtures, unit + golden parity tests, run under default and `-tags liteprovider`.
- `scripts/check-build-tags.sh` matrix extension; docs updates.

### Out of scope / excluded

- **Bedrock SigV4 + eventstream authentication** stays on its SDK this phase.
  Rationale: `providers/bedrock` is a thin wrapper over the SDK anthropic
  client; replacing it means porting AWS SigV4 signing for **zero additional
  size win**, since anthropic-sdk-go is already linked whenever Bedrock is.
  (Google Vertex/ADC was subsequently ported in `internal/agent/liteprovider/google`.)
- Any change to the default (non-`liteprovider`) behavior of
  `provider_bedrock.go`/`provider_google.go`/`content_google.go` or their
  existing `nobedrock`/`nogoogle` stub pairs.
- Server-side `web_search` tool *request* support in lite anthropic/responses (register the metadata types for **decode compatibility only**; Crush config never configures these tools — verify during C2/C4 and drop the request-side code paths).
- The fantasy-upstream-fork option — this implementation lives entirely in Crush (`internal/agent/liteprovider`), per the assigned layout.
- Default-build refactors beyond the minimal paired-file extraction.

## 3. Existing Architecture

fantasy core is SDK-free; only `fantasy/providers/*` subpackages pull the generated SDKs.

| Area | Facts (verified) |
|---|---|
| Provider contract | `fantasy.Provider` (`charm.land/fantasy@v0.48.3/provider.go:8-11`), `LanguageModel` (`model.go:267-277`), `StreamPart`/`StreamPartType`, `Call`, `Response`, `Usage`, `FinishReason`, `ProviderError` |
| Streaming contract | `fantasy@v0.48.3/agent.go:1383-1768`: text/reasoning/tool_input sequences; tool-call buffering until finish; **single** `finish` part carrying Usage+FinishReason; tool dispatch **gated on `FinishReasonToolCalls`** (`agent.go:638`, `1701-1705`, `1763`); `error` parts abort; final `ProviderMetadata` on `reasoning_end` is persisted (`agent.go:1501-1527`) |
| Registry | `fantasy@v0.48.3/provider_registry.go`: `RegisterProviderType` = `sync.Map.Store`, silent overwrite on collision; `MarshalProviderType`/`UnmarshalProviderType` produce/consume `{"type":"<id>","data":{...}}` wrappers; `fantasy.ParseOptions` = mapstructure with `json` tags (`fantasy@v0.48.3/util.go:13`) |
| Crush coupling (non-test SDK importers) | `internal/agent/coordinator.go:53-59` (anthropic/azure/openai/openaicompat/openrouter/vercel + `openai-go/option`), `internal/agent/agent.go:31-34`, `internal/agent/hyper/provider.go:19`, `internal/message/content.go:16-17` (+ `provider_bedrock.go:10` — stays SDK; `provider_google.go:9`/`content_google.go:7` moved to lite under `liteprovider`) |
| Key Crush symbols | `servingProvider` `coordinator.go:80-108`; `getProviderOptions` `:583-884`; builders `:1326-1514`; `isAnthropicThinking` `:1516`; `buildProvider` `:1524-1608`; `injectOpenrouterSessionID` `:888`; agent reasoning callbacks `:1145-1166` (main) and `:1663-1671` (summarize); `getCacheControlOptions` `:1766-1781`; `openrouterCost` `:2178`, `extractPrismModel` `:2194`, `extractPrismSavings` `:2259`, `extraFieldFloat` `:2271`, `modelForStepCost` `:2224` (untagged, calls `extractPrismModel`), `hyperStepsCost` `:2244`; content `ResponsesData` field `content.go:62`, `SetReasoningResponsesData` `:478`, replay `:722-735`; hyper `HeaderFunc`/`copyHeaderField` `hyper/provider.go:92-97`/`:99-108`, consumed at `coordinator.go:1466` |
| Cache-control interop | `getCacheControlOptions` returns SDK `*anthropic.ProviderCacheControlOptions` under keys `anthropic`/`bedrock`/`vercel`; SDK `anthropic.GetCacheControl` (`fantasy/providers/anthropic/anthropic.go:502-509`) type-asserts `providerOptions["anthropic"].(*ProviderCacheControlOptions)` **only** (no thinking assertion — thinking travels inside `*ProviderOptions`, asserted separately by `prepareParams` `anthropic.go:368`, type assertion at `:378`); vercel/openrouter SDK hooks call it too (`providers/vercel/language_model_hooks.go:627,648,663,665,820,837,839`; `providers/openrouter/language_model_hooks.go:584,606,624,626,797,813,815`) |
| Session persistence | `marshalParts`/`unmarshalParts` `internal/message/message.go:645,689`; `ReasoningContent` JSON tags incl. `responses_data` (`content.go:56-65`); `ResponsesReasoningMetadata` marshals as `{"type":"openai.responses.reasoning_metadata","data":{...}}` (verified round-trip) |
| Existing tag pairs to mirror | `internal/agent/provider_bedrock.go` (`!nobedrock`) / `provider_bedrock_off.go` (`nobedrock`); `provider_google.go` (`!nogoogle && !liteprovider`) / `provider_google_lite.go` (`liteprovider && !nogoogle`) / `provider_google_off.go` (`nogoogle`); `internal/message/content_google.go` (`!nogoogle && !liteprovider`) / `content_google_lite.go` (`liteprovider && !nogoogle`) / `content_google_off.go` (`nogoogle`) |
| SDK-importing tests | exactly four test files import `charm.land/fantasy/providers`: `coordinator_test.go:12-13` (anthropic + openaicompat), `context_replay_test.go:13` (openaicompat), `common_test.go:13` (openaicompat), `prism_model_test.go:17` (openai); no test file imports `charmbracelet/openai-go` directly. Treatment is **surgical extraction** (§4.8 test pairing; C6/C7) — only `prism_model_test.go` is tagged wholesale (self-contained) |
| Size ground truth | default links both SDKs; `providers/{openaicompat,openrouter,vercel,azure}` → `providers/openai` → openai-go; `providers/{bedrock,google}` → `providers/anthropic` → anthropic-sdk-go/{bedrock,vertex} + aws config + oauth2/google |
| SDK reference sizes | `providers/openai/responses_language_model.go` 1690 LOC, `language_model.go` 1179 LOC, `providers/anthropic/anthropic.go` 1822 LOC |

## 4. Technical Design

### 4.1 Tag axis and composition

One new tag `liteprovider`. Every new file in `internal/agent/liteprovider/**` carries `//go:build liteprovider`, so `go build ./...` (default) never even compiles them and no default file can accidentally import them. Composes with `nobedrock`, `nogoogle`, `nojs`, `noturtle`, `notelemetry`, `noq`; the existing stub pairs keep working unchanged.

### 4.2 Package layout

Deviation from a separate `responses` subpackage, deliberate: Crush references `openai.ResponsesReasoningMetadata` etc. as members of the *openai* package in paired files — keeping chat+responses in one package `liteprovider/openai` preserves import-selector parity and type identity with the SDK package boundary.

```
internal/agent/liteprovider/
  sse/            // SSE reader: arbitrary chunk splitting, CRLF, multi-line data,
                  // event/id/retry fields, comment lines, EOF handling
  transport/      // POST JSON (stream + non-stream), header assembly, debug-logger
                  // hook (log.NewHTTPClient parity), HTTP-status → fantasy.ProviderError
                  // (Code/Message/RequestID/Status), body-close/drain discipline,
                  // request-body post-processors (extra-body merge, gzip/brotli)
  openai/         // package openai — Chat Completions LM + Responses LM + Provider
                  // facade (WithUseResponsesAPI/WithResponsesAPIFunc mirroring SDK),
                  // option/metadata types + init() registration (openai.*, openai.responses.*)
  anthropic/      // package anthropic — Messages LM, thinking/signature/cache_control,
                  // types + registration (see 4.3 alias bridge)
  openaicompat/   // chat core + hooks: extra_body, reasoning_content extraction,
                  // header func, request compression, ToPrompt tweaks
  openrouter/     // openai-compat base + session_id ExtraBody + usage.cost metadata
  vercel/         // openai-compat base + reasoning opts + cache-control passthrough
  azure/          // URL normalization, Api-Key header, api-version, responses heuristic
```

### 4.3 Anthropic type ownership — alias bridge (the central design decision)

**Concrete choice: full alias of the option/metadata family** — *not* the narrowed cache-control-only alternative. Rationale: under bridge mode, SDK code that actually runs asserts more than `GetCacheControl`:

- SDK bedrock wraps the SDK anthropic LM (`providers/bedrock/bedrock.go:29-34` → `anthropic.New`). That LM's `prepareParams` (`anthropic/anthropic.go:368`, type assertion at `:378`) type-asserts `call.ProviderOptions["anthropic"].(*ProviderOptions)`; Crush stores `anthropic.ParseOptions` results under `anthropic.Name` **even for bedrock requests** (`coordinator.go:683`, `:713-715`).
- The same LM's replay path calls `GetReasoningMetadata` (`anthropic.go:512`, invoked at `anthropic.go:1114`), which asserts `*ReasoningOptionMetadata` on the reasoning part Crush builds (`content.go:725`).
- `GetCacheControl` (`anthropic.go:502-504`) asserts **only** `*ProviderCacheControlOptions` — it does **not** assert thinking types; thinking travels *inside* `*ProviderOptions.Thinking`, so aliasing `ProviderOptions` transitively covers thinking. (The SDK vercel/openrouter hooks that also call `GetCacheControl` do not run under lite — this assertion is defense-in-depth, not the primary protection.)

A narrowed bridge (cache-control types only) would leave `*ProviderOptions` and `*ReasoningOptionMetadata` native in bridge mode: JSON decode would still work, but the runtime assertions above would fail and bedrock thinking/signature replay would break silently. Full alias costs **zero bytes** (the SDK is already linked whenever bridge mode is active) and makes bridge mode assertion-proof by construction. Native-but-decodable types are needed only in pure mode, where the SDK is not linked at all.

**Bridge mode** — `internal/agent/liteprovider/anthropic/types_bridge.go` (`//go:build liteprovider && !nobedrock`). Exhaustive symbol-by-symbol list — **types and constants are aliased; the six helper functions are NOT aliased** (they live in the shared `helpers.go` below) — derived from Crush usage sites + lite wire-client needs + the SDK assertions above (`sdkanthropic` = `charm.land/fantasy/providers/anthropic`):

| Symbol | SDK source | Needed because |
|---|---|---|
| `const Name` | anthropic package | ProviderOptions map key (`content.go:725`, `agent.go:1155`, `coordinator.go:683`) |
| `TypeProviderOptions`, `TypeReasoningOptionMetadata`, `TypeProviderCacheControl`, `TypeWebSearchResultMetadata` | `provider_options.go:40-43` | wrapper IDs used by marshal helpers/tests |
| `ProviderOptions` | `provider_options.go:79-85` | `prepareParams` assertion (`anthropic.go:378`, func `:368`); container for Thinking/Effort/ThinkingDisplay |
| `ThinkingProviderOption` (field `BudgetTokens int64`) | `:109-111` | field type of `ProviderOptions`; wire client builds `thinking:{budget_tokens}` |
| `Effort` | `:13` | field type of `ProviderOptions` |
| `ThinkingDisplay`, `ThinkingDisplaySummarized`, `ThinkingDisplayOmitted` | `:29-35` | field type + constants |
| `SendReasoning`, `DisableParallelToolUse`, `ExtraBody` fields | via `ProviderOptions` | arrive transitively with the struct alias |
| `ReasoningOptionMetadata` (`Signature`, `RedactedData`) | `:114-117` | `GetReasoningMetadata` assertion (`anthropic.go:512`); Crush `content.go:725`, `agent.go:1156`, `:1666` |
| `ProviderCacheControlOptions` | `:140-148` | `GetCacheControl` assertion (`anthropic.go:504`); Crush `getCacheControlOptions` `agent.go:1771-1778` |
| `CacheControl` (+ `CacheType()` method) | `:205-217` | field of the above; Crush constructs `CacheControl{Type:"ephemeral"}` |
| `WebSearchResultMetadata`, `WebSearchResultItem` | `:165-203` | registered-ID decode identity (Appendix B) |
| `GetCacheControl` | `anthropic.go:502-509` | asserted helper; vercel/openrouter/compat cache passthrough — implemented in shared `helpers.go` |
| `GetReasoningMetadata` | `anthropic.go:512-519` | asserted helper; replay paths — implemented in shared `helpers.go` |
| `ToolResultCacheType` | `provider_options.go:220-229` | cache-placement heuristic used by the lite wire client — implemented in shared `helpers.go` |
| `NewProviderOptions` | `:232-236` | constructor used by option-assembly code — implemented in shared `helpers.go` |
| `NewProviderCacheControlOptions` | `:239-243` | constructor used by cache-control assembly — implemented in shared `helpers.go` |
| `ParseOptions` | `:246-252` | implemented once in shared `helpers.go` (same source compiles against aliased and native types ⇒ no between-mode drift) |

**Not aliased** (lite-native implementations in *both* modes): `New`, every `With*` option func, and all HTTP/SSE machinery — these must construct *lite* providers, never SDK providers. The lite wire client's six-helper surface (`ParseOptions`, `GetCacheControl`, `GetReasoningMetadata`, `ToolResultCacheType`, `NewProviderOptions`, `NewProviderCacheControlOptions`) comes from the shared `helpers.go` below — one source compiled in both modes, so no between-mode re-implementation exists to drift.

**Compile-time guards** — every alias gets a `var _` guard in `types_bridge.go` so an upstream SDK rename/refactor breaks the bridge build immediately. For the six helpers (which are *not* aliased — see `helpers.go` below) the guards take **signature-identity** form; because the local types are aliases, a guard like `var _ func(map[string]any) (*ProviderOptions, error) = sdkanthropic.ParseOptions` compiles only if the SDK signature still equals the local `helpers.go` signature:

```go
var _ func(map[string]any) (*ProviderOptions, error) = sdkanthropic.ParseOptions
var _ func(fantasy.ProviderOptions) *CacheControl = sdkanthropic.GetCacheControl
var _ func(fantasy.ProviderOptions) *ReasoningOptionMetadata = sdkanthropic.GetReasoningMetadata
var _ func(fantasy.Message, int) string = sdkanthropic.ToolResultCacheType
var _ func(*ProviderOptions) fantasy.ProviderOptions = sdkanthropic.NewProviderOptions
var _ func(*ProviderCacheControlOptions) fantasy.ProviderOptions = sdkanthropic.NewProviderCacheControlOptions
var _ = sdkanthropic.Name
var _ *ProviderOptions = (*sdkanthropic.ProviderOptions)(nil)
var _ *ThinkingProviderOption = (*sdkanthropic.ThinkingProviderOption)(nil)
var _ *Effort = (*sdkanthropic.Effort)(nil)
var _ *ThinkingDisplay = (*sdkanthropic.ThinkingDisplay)(nil)
var _ *ReasoningOptionMetadata = (*sdkanthropic.ReasoningOptionMetadata)(nil)
var _ *ProviderCacheControlOptions = (*sdkanthropic.ProviderCacheControlOptions)(nil)
var _ *CacheControl = (*sdkanthropic.CacheControl)(nil)
var _ *WebSearchResultMetadata = (*sdkanthropic.WebSearchResultMetadata)(nil)
```

(alias declarations take the form `type X = sdkanthropic.X` / `const Name = sdkanthropic.Name`; types and constants only.)

**Shared helpers (`helpers.go`) — auditor round-2 fix for the six wire-client helpers:** `internal/agent/liteprovider/anthropic/helpers.go` carries `//go:build liteprovider` (compiles in **both** bridge and pure modes) and implements the six functions — `ParseOptions`, `GetCacheControl`, `GetReasoningMetadata`, `ToolResultCacheType`, `NewProviderOptions`, `NewProviderCacheControlOptions` — as verbatim ports of the SDK bodies (`anthropic.go:502-509`, `:512-519`; `provider_options.go:220-229`, `:232-236`, `:239-243`, `:246-252`), referencing only package-local names (`ProviderOptions`, `ProviderCacheControlOptions`, `CacheControl`, `ReasoningOptionMetadata`, `Name`). Consequences:

- bridge mode: the names are aliases ⇒ the identical source operates on SDK types; pure mode: the names are native structs ⇒ same source, no `//go:build` branches inside any helper body. The internal call graph is preserved (`ToolResultCacheType` calls the local `GetCacheControl`, exactly as the SDK does).
- `types_bridge.go` therefore aliases **types and constants only** — it must not alias the six functions (that would collide with `helpers.go`); `types_native.go` defines only structs/constants/wrapper methods/registration — the six helpers come from `helpers.go` in pure mode too, never from `types_native.go`.
- SDK code that asserts on Crush-produced values (bedrock `prepareParams`/`GetReasoningMetadata`/`GetCacheControl`) is unaffected: it runs the SDK's own functions against SDK-identical (aliased) types.
- tests: `helpers_test.go` (`//go:build liteprovider`, runs in all four combos of the §6 matrix) covers `ParseOptions` round-trip + malformed input, keyed lookup and type-mismatch→`nil` for `GetCacheControl`/`GetReasoningMetadata`, `ToolResultCacheType` last-part fallback, and the `New*` constructors (value stored under `Name`). A bridge-only test (`liteprovider && !nobedrock`) additionally calls the local helper and the `sdkanthropic.*` function on identical inputs and asserts equal outputs — possible precisely because the types are aliases.

**Registration:** bridge mode **skips** `RegisterProviderType` for the four anthropic IDs — the SDK's `init()` (`provider_options.go:48-72`) already registered them; alias ⇒ same type ⇒ no collision, assertions succeed, session decode produces a type both sides accept. Registry semantics: `RegisterProviderType` is a silent `sync.Map.Store` (`provider_registry.go:25-27`) — last write wins and no error is reported, which is why the registration-mode test in §8 asserts *decode concrete types* rather than store counts.

**Native mode** — `types_native.go` (`//go:build liteprovider && nobedrock`): real structs with JSON tags, `Options()` markers, and value-receiver `MarshalJSON` / pointer `UnmarshalJSON` wrapper methods copied verbatim from the SDK (identical wrapper encoding), plus `RegisterProviderType` for the four anthropic IDs. Constants (`Name`, `Type*`, thinking/display constants) copied with identical values. The six helpers are **not** defined here — they come from the shared `helpers.go`, which compiles against these native structs.

**Wire-client rule:** the anthropic wire client (C2 — request build, SSE event loop, finish/usage/signature mapping) is written **once** and references only package-local names (`ProviderOptions`, `ThinkingProviderOption`, `ToolResultCacheType`, `GetCacheControl`, `ParseOptions`, … — the six helpers defined once in `helpers.go`, the rest in `types_bridge.go`/`types_native.go`). `types_bridge.go` binds type/constant names to SDK identities; `types_native.go` defines them natively; `helpers.go` is shared by both modes. No `//go:build` branches inside the wire client or the helpers themselves.

### 4.4 openai-stack type ownership

Always native under the tag (the SDK openai packages *cannot* be linked — they import openai-go). Lite structs must replicate: field names, `json` tags, value-receiver `MarshalJSON`/pointer `UnmarshalJSON` via `fantasy.MarshalProviderType`/`UnmarshalProviderType`, `Options()` markers, and every `Name`/`Type*` constant value (`"openai"`, `"openai.options"`, …). `azure` mirrors the SDK's "no own types, openai-typed values keyed `azure`" behavior (`providers/azure/azure.go:41` — `azure.New` wraps `openai.New` with `WithName("azure")`; no `RegisterProviderType` in the azure package).

### 4.5 API mirroring rule

Each lite package exposes the same surface Crush calls today: `Name`, `New(...Option)`, `WithAPIKey/WithBaseURL/WithHeaders/WithHTTPClient/WithUseResponsesAPI/WithResponsesAPIFunc/WithLanguageModelHeaderFunc`, `ParseOptions`, `ParseResponsesOptions`, `IsResponsesModel`, `IsResponsesReasoningModel`, `IncludeType`/`IncludeReasoningEncryptedContent`, struct literals used in `getProviderOptions`. Consequence: paired Crush files are near-verbatim copies differing only in import paths — minimal behavioral drift between default and lite.

### 4.6 extra-body mechanism

`internal/agent/coordinator.go:1487` uses `openaicompat.WithSDKOptions(openaisdk.WithJSONSet(k,v))` (from `github.com/charmbracelet/openai-go/option`). Lite replaces it with `openaicompat.WithExtraBody(map[string]any)` merged into the JSON document by `transport` before send (and the same merge hook available on the chat core for `hyper`/custom providers).

### 4.7 Wire protocol cores

Behavioral spec = the SDK implementations in the module cache `$(go env GOMODCACHE)/charm.land/fantasy@v0.48.3/providers/*`.

#### 4.7.1 Anthropic Messages (`providers/anthropic/anthropic.go`, 1822 LOC)

- **Request build**: system/tools/messages content blocks; `thinking:{type:enabled,budget_tokens}` from `ProviderOptions.Thinking` (`provider_options.go:109-111`, field at `:81`); `cache_control` placement rules incl. `ToolResultCacheType` heuristics (`provider_options.go:220-230`) and the per-part application sites (`anthropic.go:732,915-917,939-941,1005-1007,1083`); interleaved-thinking beta header already handled in Crush (`coordinator.go:1530-1537`).
- **SSE events**: `message_start` (usage.input_tokens + cache tokens), `content_block_start` (`text`/`thinking`/`redacted_thinking`/`tool_use`/`server_tool_use`), `content_block_delta` (`text_delta`, `thinking_delta`, `signature_delta`, `input_json_delta`, `citations_delta`), `content_block_stop`, `message_delta` (`stop_reason`, `usage.output_tokens`), `message_stop`, `ping`, `error`.
- **Reasoning**: `signature_delta` accumulates per block → `reasoning_end` metadata `{signature}`; `redacted_thinking` start → `RedactedData` (`provider_options.go:114-117`).
- **Finish mapping** (`anthropic.go:1303-1317`): `end_turn→stop`, `max_tokens→length`, `tool_use→tool_calls`, `refusal→content_filter`, else `unknown`.
- **Usage split**: input + `cache_creation_input_tokens`/`cache_read_input_tokens` from `message_start`; output from `message_delta`.
- **Non-streaming**: `Generate` path mirrors `anthropic.go:1453` (same mapping).

#### 4.7.2 OpenAI Chat Completions (`providers/openai/language_model.go`, 1179 LOC)

- Delta accumulation by `choices[].index` and `tool_calls[].index`; `reasoning_content` field → reasoning deltas (openaicompat hook parity).
- **Finish mapping + edge rules** (`language_model.go:400-410, 636-768`):
  - `stop→stop`, `length→length`, `tool_calls|function_call→tool_calls`, `content_filter→content_filter`, default via `DefaultMapFinishReasonFunc`;
  - **missing finish with tool calls present → `tool_calls`** (`:652,665-668`);
  - **length/content_filter/error suppress tool dispatch** even when tool calls exist (`:670-673`) + `CallWarning`s;
  - stream closed without `finish_reason`: warn and assume tool-call turn if args complete, else length (`:736-768`).
- **Usage**: final chunk with `stream_options.include_usage`; map `prompt_tokens_details.cached_tokens` → `CacheReadTokens`, `completion_tokens_details.reasoning_tokens` → `ReasoningTokens`.
- **Messages**: tool results, images as `image_url` parts, `tool_result` media handling (`tool_messages.go`), object-mode tool fallback (compat providers default `ObjectModeTool`).
- **ProviderMetadata**: `logprobs`, `accepted/rejected_prediction_tokens`, `ExtraFields` map + `ExtraField(key, target)` (`provider_options.go:65-85`) — consumed by hyper Prism extraction.

#### 4.7.3 OpenAI Responses (`providers/openai/responses_language_model.go`, 1690 LOC)

- **Full event taxonomy** (`:967-1224`):
  - `response.created`,
  - `response.output_item.added` / `.done` for `message`, `reasoning`, `function_call`, `web_search_call`,
  - `response.function_call_arguments.delta` (accumulate per item),
  - `response.output_text.delta`,
  - `response.output_text.annotation.added` (`url_citation`, `file_citation`),
  - `response.reasoning_summary_part.added`, `response.reasoning_summary_text.delta`,
  - `response.completed` / `response.incomplete` / `response.failed`,
  - `error`.
- **Finish mapping** `mapResponsesFinishReason(reason, hasFunctionCall)` (`:886-907`): `""→tool_calls if hasFunctionCall else stop`; `max_tokens|max_output_tokens→length`; `content_filter→content_filter`; abnormal-finish-with-function-call handling (`:861-862, 911-916, 1257`).
- **Reasoning round-trip**: coordinator sets `include=["reasoning.encrypted_content"]` + `reasoning_summary=auto` for reasoning models (`coordinator.go:645-646` openai branch, `:669-670` azure branch); item `id` + `encrypted_content` + `summary` → `ResponsesReasoningMetadata{ItemID,EncryptedContent,Summary}` (`responses_options.go:98-103`), persisted via `SetReasoningResponsesData` (`content.go:478`) and replayed in `ProviderOptions["openai"]` (`content.go:729-731`).
- **System-message mode** per model: `system` / `developer` / `remove` (`responses_options.go:88-95`); `store` gating (`responses_language_model.go:103-160`).
- **Usage**: `input_tokens`, `output_tokens`, `input_tokens_details.cached_tokens→CacheReadTokens`, `output_tokens_details.reasoning_tokens→ReasoningTokens` (`responsesUsage` `:326-348`).
- **Metadata**: `ResponsesProviderMetadata{ResponseID, ExtraFields}` + `ExtraField` (`responses_options.go:55-78`).

#### 4.7.4 Compat personalities

- **openaicompat** (`providers/openaicompat/`): chat core + hooks `PrepareCallFunc`/`StreamExtraFunc`/`ExtraContentFunc`/`ToPromptFunc` (`language_model_hooks.go:21,72-73,78,106,244,410,465`): `reasoning_content` extraction, `extra_body` omission rules, deepseek/zai/minimax/fireworks/baseten/alibaba/io-net thinking variants (the coordinator `extraBody` zoo, `coordinator.go:741-831`), `TypeContentExtraFields` registration, request compression (gzip always; **brotli only if a brotli writer already exists in go.mod — verify in C5; else gzip-only under lite, documented**).
- **openrouter** (`providers/openrouter/`): openai-compat base + sticky `session_id` in ExtraBody (`coordinator.go:888` `injectOpenrouterSessionID`), `Usage.Cost`/`CostDetails`/`UsageAccounting` metadata (`provider_options.go:49-84`), `openrouter.options`/`openrouter.metadata` registration (`:36-46`).
- **vercel** (`providers/vercel/`): openai-compat base + `ReasoningOptions{Enabled,MaxTokens,Effort}` (`provider_options.go:44-55`) + anthropic cache-control passthrough via `GetCacheControl`; `vercel.options`/`vercel.metadata` registration (`:12-28`).
- **azure** (`providers/azure/azure.go`): URL regex normalization (`azureURLPattern` `:34`), `Api-Key` header (delete `Authorization`), `api-version` query, responses-vs-chat heuristic (`IsResponsesModel`), no own type registration; options stored openai-typed under key `"azure"` (`coordinator.go:659-679`).

### 4.8 Crush paired-file wiring

Extraction strategy: move SDK-touching functions *whole* into paired files; keep shared pure logic untagged; `extraFieldFloat` becomes interface-based (`{ ExtraField(string, any) bool }`) so it stays untagged.

| Original | Paired files | Contents |
|---|---|---|
| `internal/agent/coordinator.go` | `coordinator_options_sdk.go` (`!liteprovider`) / `coordinator_options_lite.go` (`liteprovider`) | `servingProvider` (`:80-108`), `getProviderOptions` (`:583-884`), `injectOpenrouterSessionID` (`:888`), `isAnthropicThinking` (`:1516`) |
| `internal/agent/coordinator.go` | `coordinator_build_sdk.go` (`!liteprovider`) / `coordinator_build_lite.go` (`liteprovider`) | `buildProvider` (`:1524-1608`) + `buildAnthropicProvider` (`:1326`), `buildOpenaiProvider` (`:1358`), `buildOpenrouterProvider` (`:1396`), `buildVercelProvider` (`:1419`), `buildOpenaiCompatProvider` (`:1433`, incl. the `hyper.HeaderFunc` wiring at `:1466` and the `WithJSONSet`→`WithExtraBody` swap at `:1487`), `buildAzureProvider` (`:1493`) |
| `internal/agent/agent.go` | `agent_metadata_sdk.go` (`!liteprovider`) / `agent_metadata_lite.go` (`liteprovider`) | `applyReasoningMetadata` (extracted OnReasoningEnd body, both call sites `:1145-1166` and `:1663-1671`), `getCacheControlOptions` (`:1766-1781`), `openrouterCost` (`:2178`), `extractPrismModel` (`:2194`), `extractPrismSavings` (`:2259`) |
| `internal/message/content.go` | `content_types_sdk.go` (`!liteprovider`) / `content_types_lite.go` (`liteprovider`) | **package-local aliases only** — see the content pairing rules below |
| `internal/agent/hyper/provider.go` | `hyper/header_sdk.go` (`!liteprovider`) / `hyper/header_lite.go` (`liteprovider`) | `HeaderFunc` (`:92-97`), `copyHeaderField` (`:99-108`) — rest of hyper stays untagged/SDK-free; executed in **C6** (see below) |

**Content pairing rules (auditor point 2 — `ReasoningContent.ResponsesData` and `SetReasoningResponsesData`):** an alias declared in a paired file cannot retype a field of a struct that lives in an untagged file, and the struct must not be duplicated. The pairing works the other way around — the *untagged* code references package-local alias names that the paired files define:

1. `ReasoningContent` (content.go:57-65) stays **once**, untagged. Only the field's type reference changes: `ResponsesData *responsesReasoningData` (was `*openai.ResponsesReasoningMetadata`, content.go:62). The JSON tag `responses_data` is untouched.
2. `content_types_sdk.go` declares `type responsesReasoningData = sdkopenai.ResponsesReasoningMetadata` (plus `type anthropicReasoningData = sdkanthropic.ReasoningOptionMetadata`, `const openaiName = sdkopenai.Name`, `const anthropicName = sdkanthropic.Name`); `content_types_lite.go` declares the same four names against the lite packages. In the default build the alias *is* the SDK type, so the field type, method set, and `MarshalJSON` wrapper encoding are byte-identical to today.
3. `SetReasoningResponsesData(data *responsesReasoningData)` (content.go:478) **stays in untagged content.go** — body unchanged; its signature is identical to today's in the default build. Callers (agent OnReasoningEnd, `agent.go:1161-1164`) pass the mode-correct type, which matches the alias by construction.
4. The replay block (`content.go:722-735`) **stays inside untagged `ToAIMessage`**, rewritten to package-local names only: `reasoningPart.ProviderOptions[anthropicName] = &anthropicReasoningData{Signature: reasoning.Signature}` and `reasoningPart.ProviderOptions[openaiName] = reasoning.ResponsesData`. No function is moved into the paired files except the alias declarations themselves.
5. `content.go` drops its `providers/anthropic` and `providers/openai` imports entirely (`content_google.go` moves to `content_google_lite.go` under `liteprovider`, keeping the `nogoogle` stub pair).

**Hyper HeaderFunc pairing (auditor point 3):** `hyper.HeaderFunc` is consumed at `coordinator.go:1466` inside `buildOpenaiCompatProvider` (`:1433`), and `prism_model_test.go` calls it at `:26, :75, :210, :251, :278, :337` with `*openai.ProviderMetadata` literals (SDK openai imported at `:17`).

- `hyper/header_sdk.go` (`!liteprovider`) keeps the **exact SDK signature** `func HeaderFunc(header http.Header, metadata *sdkopenai.ProviderMetadata)` with a byte-identical body to today's `hyper/provider.go:92-108` — `coordinator.go:1466` and `prism_model_test.go` are untouched in the default build.
- `hyper/header_lite.go` (`liteprovider`) has the same shape `func HeaderFunc(header http.Header, metadata *liteopenai.ProviderMetadata)`, same body — type-correct against the lite `WithLanguageModelHeaderFunc` that `coordinator_build_lite.go` passes at the extracted `:1466`.
- **C5→C6 coupling, resolved by construction:** the split is deliberately executed in **C6 together with the coordinator builder extraction**, not in C5. If `header_lite.go` landed while `coordinator.go` still used the SDK `openai.WithLanguageModelHeaderFunc`, `-tags liteprovider` would fail to compile (SDK callback type vs lite `HeaderFunc`) between C5 and C6, breaking green-per-commit. C6 therefore performs hyper split + coordinator extraction + `prism_model_test.go` tagging atomically, and adds a lite twin test for `header_lite.go`.
- **Tagging placement:** `prism_model_test.go` gets `//go:build !liteprovider` in **C6** (not C7), because its `hyper.HeaderFunc` references only become invalid at the moment the split lands.

**extractPrism signature identity (auditor non-blocking note):** `extractPrismModel` (`agent.go:2194`), `extractPrismSavings` (`:2259`) assert `*openai.ProviderMetadata` directly, and `extraFieldFloat` (`:2271`) takes `*openai.ProviderMetadata` — while `modelForStepCost` (`:2224`) and `hyperStepsCost` (`:2244`) are **untagged** and call them. Pairing rules that keep untagged callers compiling in both modes:

- `extractPrismModel` is paired, but both variants declare the **identical signature** `func extractPrismModel(fantasy.ProviderMetadata) (modelID, modelName string)` — pure fantasy types; the `openai.Name` / `*openai.ProviderMetadata` assertion lives only in the body. Untagged `modelForStepCost` therefore needs no changes.
- `extractPrismSavings` likewise keeps `func(fantasy.ProviderMetadata) (hypercredits, dollars *float64)` in both variants.
- `extraFieldFloat` becomes interface-based (`func(pm interface{ ExtraField(string, any) bool }, key string) *float64`) and stays **untagged** — `*sdkopenai.ProviderMetadata` and `*liteopenai.ProviderMetadata` both satisfy the interface, so both `extractPrismSavings` variants call the same untagged function.

**Test-file pairing (auditor round-2 fix 1 — never tag these three test files wholesale):** `common_test.go`, `coordinator_test.go`, and `context_replay_test.go` define helpers consumed by *untagged* test files, so a whole-file `//go:build !liteprovider` would make `go test -tags liteprovider ./internal/agent` fail to compile — contradicting acceptance criterion 3 and `check-build-tags.sh --all`. Exact split (line numbers verified against the tree):

| Stays untagged | Extracted to `…_sdk_test.go` (`!liteprovider`) / `…_lite_test.go` (`liteprovider`) pair |
|---|---|
| `common_test.go`: `fakeEnv` (`:32`), `builderFunc` (`:42`), `modelPair` (`:44`), `testEnv` (`:64`, used by ~28 test files — e.g. `agent_test.go`, `prism_model_test.go:214,254,281`), `testConfigStore` (`:104`), `testSessionAgent` (`:108`), `coderAgent` (`:134`), `fixedModels`/`noModels` (`:210`/`:215`) — i.e. everything except `hyperBuilder`; file drops its `openaicompat` import (`:13`) | `hyperBuilder` (`:50-58`, the file's sole SDK use) → `hyper_builder_sdk_test.go` (current body: SDK `openaicompat.New`) / `hyper_builder_lite_test.go` (identical body on lite `openaicompat.New`). Sole caller `agent_test.go:32` stays untagged and compiles against either variant (`builderFunc` return type is SDK-agnostic) |
| `coordinator_test.go`: helpers `mockSessionAgent` (`:21-53`), `newTestCoordinator` (`:55-66`), `newMockAgent` (`:68-81`), `agentResultWithText` (`:83-91`), `ptr` (`:816`); SDK-free tests `TestRunSubAgent` (`:93`), `TestUpdateParentSessionCost` (`:412`), `TestIsUnauthorized` (`:558`), `TestCoordinatorSetMainAgent` (`:818`); file drops the `anthropic`/`openaicompat` imports (`:12-13`) | the six SDK-touching tests → `coordinator_provideroptions_sdk_test.go` (verbatim) / `coordinator_provideroptions_lite_test.go` (same expectations, asserting lite types): `TestGetProviderOptionsReasoningEffort` (`:519`, anthropic type asserts `:548-553`), `TestGetProviderOptionsReasoningEffortCustomProvider` (`:584`), `TestGetProviderOptionsReasoningEffortFallback` (`:618`), `TestGetProviderOptionsTopKExtraBody` (`:650`), `TestGetProviderOptionsMalformedFallback` (`:747`), `TestCallTopK` (`:774`). These tests keep calling the untagged helpers/`callTopK` (`coordinator.go:1914`) — only their type assertions differ per mode |
| `context_replay_test.go`: its tests (`TestRun_ReplaysPersistedHistory…` `:227`, `TestRun_ReplaysLongOpenAIHistory…` `:302`) and the rest of the file; drops the `openaicompat` import (`:13`) | `openAICompatMessages` (`:189-200`, the file's sole SDK use — `openaicompat.ToPromptFunc` at `:192`) → `openaicompat_prompt_sdk_test.go` / `openaicompat_prompt_lite_test.go`. Callers `folded_prompt_test.go:131-132` and `context_replay_test.go:281-282`, `:347-348` stay untagged; the helper's return type `[]json.RawMessage` is SDK-agnostic |

**Wholesale tagging is allowed only for `prism_model_test.go`** (self-contained: its helpers are referenced only inside the file, and it consumes the untagged `testEnv`, which stays). It gets `//go:build !liteprovider` in C6; its lite twin (`prism_model_lite_test.go`, `liteprovider`) lands in C7.

All untagged Crush files then reference only local aliases/helpers — zero SDK imports remain in them under lite.

**Interpretation of "byte-identical default":** adding `//go:build` lines to existing files shifts line numbers, so *literal binary byte-identity is unachievable*; the bar is **behavioral identity** — default compiles the same functions with the same SDK types, `go list -deps` unchanged, all existing tests pass unmodified. (Flagged in §9; whole-file duplication is the fallback if the parent insists on strict binary equality.)

### 4.9 Pre-flight import audit

C6 must confirm `internal/oauth/openai` (openaioauth, imported `coordinator.go:51`) and `internal/oauth/copilot` do **not** import `charmbracelet/openai-go` (they are `net/http` OAuth transports; if either does, give it the same paired treatment).

## 5. Interfaces & Dependencies

- **Implements:** `fantasy.Provider`, `fantasy.LanguageModel`; emits `fantasy.StreamPart` sequences per `fantasy@v0.48.3/agent.go:1383-1768`; returns `fantasy.ProviderError{Code,Message,RequestID,Status,…}`; honors `fantasy.ObjectMode` (compat defaults to tool mode, matching SDK `openaicompat.New` `openaicompat.go:47`).
- **Registers (same IDs, same wrapper JSON):** the 17 IDs listed in §2 via `fantasy.RegisterProviderType` (native modes only for anthropic — bridge mode defers to SDK init).
- **Consumes:** `fantasy.ParseOptions`, `fantasy.MarshalProviderType`/`UnmarshalProviderType`; Crush's `config.ProviderConfig`/`Model`, `catwalk.Type` routing, `log.NewHTTPClient`, `openaioauth.Transport` (OAuth/Codex path `coordinator.go:1379`), `copilot.NewClient` (`:1451`), `hyper.HeaderFunc` (`:1466`), `event.GetID` (`:1592`).
- **Crush files rewired:** coordinator (options/builders/dispatch), agent (metadata/cache/cost), message/content (typing/replay), hyper (header func), and the SDK-touching tests via the §4.8 test pairing (only `prism_model_test.go` tagged wholesale).
- **Cross-section dependencies:** Tier 1 tags (`nobedrock`/`nogoogle` stubs — must keep compiling in combination); `scripts/check-build-tags.sh` (Tier 1 script, extended here); no other sections.
- **Module deps added:** none expected (stdlib `net/http` + existing `fantasy`; verify brotli availability for compression parity).

## 6. Implementation Tasks

Each task = one semantic commit; tree green (default **and** all four lite combos per the matrix below) after every commit. Commit style: `feat:`/`refactor:` semantic prefix, one line.

**Four-combo verification matrix (auditor point 7):** every milestone from C2 onward must build green under **all four** tag combos, because the bridge/native pair must compile in each:

| Combo | anthropic SDK linked? | anthropic type mode |
|---|---|---|
| `liteprovider` | yes (bedrock) | **bridge** |
| `liteprovider,nobedrock` | no (google is lite) | **native** |
| `liteprovider,nogoogle` | yes (bedrock) | **bridge** |
| `liteprovider,nobedrock,nogoogle` | no | **native/pure** |

Run `go build -tags <combo> ./...` for all four (plus default) at each milestone; full commands in Appendix A. The registration-mode tests (§8) run across the same four combos.

### C1 — SSE + transport core

- **Implement:** `internal/agent/liteprovider/sse` (reader: split across arbitrary chunk boundaries, `\r\n`/`\n`, multi-line `data:`, `event:`/`id:`/`retry:`, `:` comments, EOF flush, no `[DONE]` assumptions — callers decide) and `internal/agent/liteprovider/transport` (stream/non-stream POST, JSON encode, header merge, debug-logger hook, status→`ProviderError` mapping incl. OpenAI/Anthropic error-body shapes, response body drain+close, extra-body merge hook, gzip writer).
- **Files:** `internal/agent/liteprovider/sse/*.go`, `internal/agent/liteprovider/transport/*.go` + tests.
- **Expected behavior:** pure library; nothing imports it yet; compiles only under `-tags liteprovider`; unit tests feed byte-at-a-time vs single-shot and require identical event sequences.
- **Depends on:** nothing.

### C2 — Anthropic Messages lite

- **Implement:** `internal/agent/liteprovider/anthropic`: `types_bridge.go`/`types_native.go` pair + shared `helpers.go` (§4.3 — bridge aliases types/constants with per-alias `var _` signature guards; the six helpers `ParseOptions`/`GetCacheControl`/`GetReasoningMetadata`/`ToolResultCacheType`/`NewProviderOptions`/`NewProviderCacheControlOptions` come from `helpers.go` in **both** modes), wire client (request build incl. thinking + cache_control placement + system/tools/message blocks; SSE event loop per §4.7.1; finish/usage/signature/redacted-thinking mapping), `New`/`WithAPIKey`/`WithBaseURL`/`WithHeaders`/`WithHTTPClient` mirroring SDK, registration (native mode only), **and `GenerateObject`/`StreamObject`** mirroring the SDK anthropic impl (`anthropic.go:1805-1813` GenerateObject and `:1816-1822` StreamObject: `objectMode` switch Text → `object.GenerateWithText`, default → `object.GenerateWithTool`) — `fantasy.LanguageModel` (`model.go:267-277`) requires all four methods even though Crush currently only calls `Generate` (`request_guard.go:111`, `hyper_credits.go:46`).
- **Files:** `internal/agent/liteprovider/anthropic/*.go` (incl. `helpers.go` + `helpers_test.go`) + tests + SSE fixtures under `testdata/`.
- **Expected behavior:** satisfies streaming contract (reasoning deltas before content, `tool_calls` finish, `reasoning_end` metadata carrying signature/redacted data); bridge-mode test asserts SDK `GetCacheControl`/`GetReasoningMetadata` accept lite-produced options, and the helper parity test (§4.3) shows local vs `sdkanthropic.*` helpers agree; four-combo build matrix green (§6 preamble).
- **Depends on:** C1.

### C3 — OpenAI Chat Completions lite

- **Implement:** `internal/agent/liteprovider/openai` chat LM + Provider facade (`WithUseResponsesAPI`/`WithResponsesAPIFunc`), option/metadata types + registration (`openai.options`, `openai.file_options`, `openai.metadata`), delta/tool accumulation, finish mapping with missing-finish and suppression rules (§4.7.2), usage incl. cached/reasoning tokens, `ExtraField` on `ProviderMetadata` (Prism fields depend on it), `ParseOptions`, `IsResponsesModel`/`IsResponsesReasoningModel`/`IncludeType` constants used by coordinator, **and `GenerateObject`/`StreamObject`** mirroring the SDK chat impl (`language_model.go:897-920`: `objectMode` switch Text / Tool / default → `generateObjectWithJSONMode` at `:920`). Crush itself only calls `Generate` (`request_guard.go:111`, `hyper_credits.go:46`), but `fantasy.LanguageModel` (`model.go:270-275`) requires the object methods, and Crush's wrappers (`requestGuardModel`, `hyperCreditsModel`) embed the interface so the lite LM must satisfy it.
- **Files:** `internal/agent/liteprovider/openai/chat*.go`, `options*.go` + tests + fixtures.
- **Expected behavior:** object-mode parity tests per `ObjectMode` (Text/Tool/JSON) against SDK-captured goldens; four-combo build matrix green.
- **Depends on:** C1.

### C4 — OpenAI Responses lite

- **Implement:** responses LM in same package (`internal/agent/liteprovider/openai/responses*.go`): full event taxonomy (§4.7.3), `ResponsesProviderOptions`/`ResponsesProviderMetadata`/`ResponsesReasoningMetadata`/`WebSearchCallMetadata` + registration (`openai.responses.*`), `ParseResponsesOptions`, encrypted-content round-trip, system/developer/remove modes, `store` gating, usage mapping, **and `GenerateObject`/`StreamObject`** mirroring the SDK responses impl (`responses_language_model.go:1373-1385`: Text → `object.GenerateWithText`, default → `object.GenerateWithTool`).
- **Files:** `internal/agent/liteprovider/openai/responses*.go` + tests + fixtures.
- **Expected behavior:** object-mode parity tests (Text/Tool) against SDK-captured goldens; four-combo build matrix green.
- **Depends on:** C3 (shared types/facade).

### C5 — Compat personalities

- **Implement:**
  - `internal/agent/liteprovider/openaicompat` (hooks per §4.7.4, extra-body, header-func option typed on lite `*openai.ProviderMetadata`, compression, `TypeContentExtraFields`),
  - `internal/agent/liteprovider/openrouter` (session_id, cost metadata),
  - `internal/agent/liteprovider/vercel` (reasoning opts, cache-control passthrough via the package-local `GetCacheControl`),
  - `internal/agent/liteprovider/azure` (URL/header/api-version/heuristic).
- **Deferred from the original C5 scope — hyper HeaderFunc split moves to C6** (auditor point 3): `coordinator.go:1466` passes `hyper.HeaderFunc` to the SDK `openai.WithLanguageModelHeaderFunc` while coordinator is still unextracted; landing `header_lite.go` in C5 would type-mismatch under `-tags liteprovider` until C6, breaking green-per-commit. C6 performs hyper split + coordinator builder extraction + `prism_model_test.go` tagging atomically (see §4.8).
- **Files:** four new packages + tests.
- **Depends on:** C3 (all wrap the chat core), C2 (vercel/openrouter cache-control types).

### C6 — Coordinator wiring + hyper header split behind the tag

- **Implement:**
  - pre-flight import audit (§4.9);
  - extract §4.8 coordinator pairs; lite variants call lite packages (extra-body via `WithExtraBody` instead of `openaicompat.WithSDKOptions(openaisdk.WithJSONSet(...))` at `:1487`);
  - **split `internal/agent/hyper/provider.go`** → untagged core (drops the openai import) + `hyper/header_sdk.go` (`!liteprovider`, exact SDK signature `func(http.Header, *sdkopenai.ProviderMetadata)`, byte-identical body) + `hyper/header_lite.go` (`liteprovider`, same shape on lite `*openai.ProviderMetadata`), + a lite twin test for `header_lite.go` — executed here (not C5) so `coordinator.go:1466` and the hyper split land atomically (§4.8);
  - **tag `prism_model_test.go` `!liteprovider` in this commit** (not C7): it calls `hyper.HeaderFunc` at `:26, :75, :210, :251, :278, :337` with `*openai.ProviderMetadata` literals and imports SDK openai at `:17` — invalid the moment the split lands under lite;
  - **surgical test extraction (round-2 fix 1 — do NOT tag `coordinator_test.go`/`common_test.go` wholesale; their helpers back untagged tests):** move `hyperBuilder` (`common_test.go:50-58`) → `hyper_builder_{sdk,lite}_test.go`; move the six SDK-touching coordinator tests (`TestGetProviderOptionsReasoningEffort` `:519`, `…CustomProvider` `:584`, `…Fallback` `:618`, `…TopKExtraBody` `:650`, `…MalformedFallback` `:747`, `TestCallTopK` `:774`) → `coordinator_provideroptions_{sdk,lite}_test.go`; shared helpers (`mockSessionAgent`, `newTestCoordinator`, `newMockAgent`, `agentResultWithText`, `ptr`, `testEnv`, `builderFunc`, …) and SDK-free tests (`TestRunSubAgent`, `TestUpdateParentSessionCost`, `TestIsUnauthorized`, `TestCoordinatorSetMainAgent`) **stay untagged** — full table in §4.8;
  - ensure `buildProvider` routes identically (same switch arms, same header/URL munging, Copilot/OpenCode messages-trim `TrimSuffix` at `:1562`, ChatGPT OAuth Codex path `CodexBaseURL` at `:1571`, ZAI `tool_stream` `:1596-1600`).
- **Files:** `internal/agent/coordinator.go` → `coordinator_options_{sdk,lite}.go`, `coordinator_build_{sdk,lite}.go`; `internal/agent/hyper/provider.go` → `hyper/header_{sdk,lite}.go`; new test pairs `hyper_builder_{sdk,lite}_test.go`, `coordinator_provideroptions_{sdk,lite}_test.go`; `prism_model_test.go` tagged; `coordinator_test.go`/`common_test.go` imports trimmed but files stay untagged.
- **Expected behavior:** default path unchanged; `-tags liteprovider` compiles the coordinator with zero openai-stack imports in the coordinator files. **Do not run the repo-wide `openai-go`-empty assertion here** — `agent.go` and `content.go` still import the SDK until C7; the full `go list -deps -tags liteprovider ./...` empty assertion lands in C7/C9.
- **Depends on:** C2–C5.

### C7 — Agent + message + test wiring

- **Implement:** agent metadata pairs (§4.8 — incl. the extractPrism signature-identity rules: paired `extractPrismModel`/`extractPrismSavings` keep identical pure-fantasy signatures so untagged `modelForStepCost` (`:2224`)/`hyperStepsCost` (`:2244`) compile unchanged; `extraFieldFloat` becomes the untagged interface-based helper), message content alias pair + untagged field/setter/replay rewiring (§4.8 content rules — struct not duplicated), remaining **surgical** test extraction (`openAICompatMessages` `context_replay_test.go:189-200` → `openaicompat_prompt_{sdk,lite}_test.go`; `context_replay_test.go` itself stays untagged and drops its `openaicompat` import; `prism_model_test.go` was tagged wholesale in C6) + lite twins: `prism_model_lite_test.go` (HeaderFunc/prism paths on lite `*openai.ProviderMetadata`) and lite equivalents for option round-trip/cache-control; verify `getCacheControlOptions` values are accepted by both lite LM and (bridge mode) SDK bedrock.
- **Expected behavior:** `-tags liteprovider` compiles `internal/agent` and `internal/message` with zero SDK openai-stack imports; **repo-wide assertion now valid**: `go list -deps -tags liteprovider ./... | grep charmbracelet/openai-go` → empty (anthropic-sdk-go still present, documented); four-combo build matrix green.
- **Files:** `internal/agent/agent_metadata_{sdk,lite}.go`, `internal/message/content_types_{sdk,lite}.go`, new test pairs `openaicompat_prompt_{sdk,lite}_test.go`, `prism_model_lite_test.go`; import trim in `context_replay_test.go` (file stays untagged).
- **Depends on:** C6.

### C8 — Golden parity suite

- **Status:** implemented. Fixtures, request-shape assertions, JSON wrapper
  round-trip tests, and registration/decode-type tests are implemented. The
  cross-tag SDK-vs-lite golden capture/compare harness covers streaming,
  non-streaming, HTTP error-body, and structured-object paths for all three
  protocols (`internal/agent/parity`, goldens under per-protocol `testdata/`
  directories: `chat`, `chat_generate`, `chat_error`, `chat_object_generate`,
  `chat_object_stream`, `responses`, `responses_generate`, `responses_error`,
  `responses_object_generate`, `responses_object_stream`, `anthropic`,
  `anthropic_generate`, `anthropic_error`, `anthropic_object_generate`, and
  `anthropic_object_stream`). Registration/decode-type tests live in
  `internal/agent/liteprovider/anthropic` and run across all four tag combos.
  Regenerate all goldens with
  `CRUSH_UPDATE_GOLDEN=1 go test ./internal/agent/parity -run TestCapture`.
- **Implement:**
  - checked-in SSE fixtures per protocol (normal, tool-call, reasoning+signature, truncated, missing-finish-with-tools, error mid-stream, cache usage);
  - **checked-in error-body fixtures** (auditor point 8): `testdata/errors/openai_error.json` (`{"error":{"message":…,"type":…,"code":…}}`) and `testdata/errors/anthropic_error.json` (`{"type":"error","error":{"type":"rate_limit_error","message":…}}`), plus HTTP 400/401/429/500 variants — assert `ProviderError{Code,Message,RequestID,Status}` mapping per protocol (transport + each wire client);
  - `httptest` fakes asserting exact request JSON (cache_control placement, thinking, extra_body, `include=encrypted_content`);
  - **non-streaming `Generate` parity per protocol** (auditor point 8): fake server returns a full JSON completion/message body (no SSE); assert `*fantasy.Response` (output text, tool calls, usage, finish reason, provider metadata) equals SDK-captured goldens — covers the `Generate` path Crush uses at `request_guard.go:111` and `hyper_credits.go:46`, for **chat, responses, and anthropic**;
  - **golden comparison harness:** replay the same fixtures through the *SDK* provider (default build) capturing emitted `StreamPart` sequences + final `Usage`/`FinishReason`/`ProviderMetadata` into `testdata/*.golden`, and assert the lite provider emits identical sequences under `-tags liteprovider` (harness splits by tag: capture in `!liteprovider` test, compare in `liteprovider` test). **Golden policy (auditor point 8): goldens are pre-generated and checked in** via a documented manual regeneration command; CI and `task test` only **compare** — they never regenerate goldens. Regeneration is an explicit developer action when SDK reference behavior intentionally changes; regenerate everything with `CRUSH_UPDATE_GOLDEN=1 go test ./internal/agent/parity -run TestCapture`;
  - **registration-mode / decode-type tests** (auditor point 7): for each of the four anthropic IDs (`anthropic.options`, `anthropic.reasoning_metadata`, `anthropic.cache_control_options`, `anthropic.web_search_result_metadata`), unmarshal a checked-in wrapper fixture and assert the concrete type — bridge combos → `*sdkanthropic.X` (proves the SDK `init()` registration stands and lite did **not** re-register; since `RegisterProviderType` is a silent `sync.Map.Store` with last-write-wins, an erroneous second registration would surface as the wrong concrete type), pure combo → lite type (proves lite init ran). Run across **all four combos** of the §6 matrix — this is the registration-count proof the auditor asked for;
  - JSON wrapper round-trip tests for every registered ID incl. old-session fixtures (byte-compare against SDK output).
- **Files:** `internal/agent/parity/` (shared harness + `testdata/`), `internal/agent/liteprovider/**/testdata/`, golden files, `*_parity_test.go`.
- **Depends on:** C2–C7.

### C9 — Docs + tag matrix

- **Implement:**
  - extend `scripts/check-build-tags.sh`: `ALL_TAGS` += `liteprovider`; `pkgs_for_tag` → `./internal/agent ./internal/message ./internal/agent/hyper ./internal/agent/liteprovider/...`; note `--all` now exercises **pure mode** — lite+nobedrock+nogoogle — so that combo must be green;
  - update `AGENTS.md` tag list + build/test commands;
  - update `docs/plans/build-size-and-time.md` Tier 2 section (status header + honest numbers: openai-go and Google SDK removed under lite, anthropic-sdk-go remains unless nobedrock, ~12.8 MB file claim, UPX composition note);
  - **CI dependency assertions** (auditor points 5 and 6 — always use the package pattern `./...`; the bare `go list -deps -tags liteprovider` form only walks the *main* package):
    ```bash
    # (5) plain lite: openai + google SDK stacks fully gone
    ! go list -deps -tags liteprovider ./... | grep -E 'charmbracelet/openai-go|charm.land/fantasy/providers/(openai|openaicompat|openrouter|vercel|azure|google)|google.golang.org/genai'
    # anthropic-sdk-go still present under plain lite (documented: bedrock)
    go list -deps -tags liteprovider ./... | grep -q anthropics/anthropic-sdk-go

    # (6) nobedrock drops the anthropic SDK provider (google is already lite)
    ! go list -deps -tags liteprovider,nobedrock ./... | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|google.golang.org/genai'

    # (7) pure mode drops the anthropic AND google SDK providers too
    ! go list -deps -tags liteprovider,nobedrock,nogoogle ./... | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|charmbracelet/openai-go'
    ```
    Justification: `fantasy/providers/google` and `google.golang.org/genai` are no longer imported under `liteprovider` (Google lives in `internal/agent/liteprovider/google`). `fantasy/providers/anthropic` is imported under lite only by the SDK Bedrock path (`internal/agent/provider_bedrock.go` → `fantasy/providers/bedrock`) and by the bridge file `internal/agent/liteprovider/anthropic/types_bridge.go` (`//go:build liteprovider && !nobedrock`), so `nobedrock` alone drops the Anthropic SDK; the pure combo additionally drops the Google SDK via `nogoogle`.
- **Depends on:** C1–C8.

## 7. Acceptance Criteria

1. `unset LD_PRELOAD; CGO_ENABLED=0 GOEXPERIMENT=greenteagc go build ./...` — default build green; `go list -deps .` output identical to pre-change (no lite packages, no new modules); all pre-existing tests pass unmodified.
2. `go build -tags liteprovider ./...` green; `go list -deps -tags liteprovider ./... | grep -E 'charmbracelet/openai-go|charm.land/fantasy/providers/(openaicompat|openrouter|vercel|azure|google)|google.golang.org/genai'` → **empty** (note `./...` — bare `go list -deps` only checks the main package); `grep anthropic-sdk-go` → **present** (documented reason: SDK bedrock wiring, per §2).
3. `go test -tags liteprovider ./internal/agent/... ./internal/message/...` green; `task test`, `task lint`, `task fmt`, `task test:race` green; `./scripts/check-build-tags.sh --vet-only` and default mode green with `liteprovider` added; `--all` green (pure-mode combo).
4. **Four-combo matrix (§6 preamble):** `go build -tags <combo> ./...` green for all of `liteprovider`, `liteprovider,nobedrock`, `liteprovider,nogoogle`, `liteprovider,nobedrock,nogoogle` (plus default); the bridge/native pair compiles in every combo.
5. **Registration proof:** for each of the four anthropic IDs, a checked-in wrapper fixture unmarshals to `*sdkanthropic.X` in every bridge combo and to the lite type in the pure combo — exactly one registration effective per mode (silent `sync.Map.Store` last-write-wins means a stray second registration would flip the concrete type and fail the test).
6. **Pure-mode drop:** `go list -deps -tags liteprovider,nobedrock,nogoogle ./...` contains **neither** `fantasy/providers/anthropic` **nor** `fantasy/providers/google` (nor anthropic-sdk-go / openai-go).
7. Lite providers stream all three protocols with contract compliance: tools dispatch **only** on `FinishReasonToolCalls`; reasoning deltas precede content/tool deltas; `reasoning_end` metadata persists anthropic signature / responses encrypted content; usage includes cache + reasoning tokens; `error` parts abort.
8. Session compat: marshaling each registered type under lite produces byte-identical JSON to the SDK build (wrapper included); old session fixtures decode under both builds; `ReasoningContent.ResponsesData`/`Signature` round-trip.
9. Under `liteprovider` **without** `nobedrock`/`nogoogle`: the SDK bedrock path still compiles and its `prepareParams`/`GetReasoningMetadata`/`GetCacheControl` option assertions succeed (alias bridge) — proven by bridge-mode tests; Google is served by `internal/agent/liteprovider/google`.
10. Size: measured `crush` file size under `-tags liteprovider` vs default shows ≈ openai-go-stack reduction (~12.8 MB); docs claim exactly that and nothing larger.

## 8. Testing Strategy

- **Unit — sse:** byte-at-a-time feed vs single-shot feed produce identical event sequences; CRLF; multi-line data; comment/heartbeat lines; EOF mid-event.
- **Unit — accumulators:** chat tool-call index deltas; responses `function_call_arguments.delta` across items; anthropic `input_json_delta` per block; finish-reason matrix (all mappings + missing-finish-with-tools + length/content_filter suppression + truncated-stream warnings); usage math per protocol (input/output/cached/reasoning/cache-create/cache-read).
- **Unit — reasoning/signatures:** anthropic `signature_delta` concatenation → `reasoning_end` metadata; `redacted_thinking` → `RedactedData`; responses `encrypted_content` → `ResponsesReasoningMetadata` → `SetReasoningResponsesData` → replay `ProviderOptions` → JSON wrapper round-trip (byte-compare against captured SDK output).
- **Unit — cache_control:** request-JSON goldens for `getCacheControlOptions` placement (system/tools/last-message heuristics, `ToolResultCacheType`) in native mode; bridge-mode tests asserting SDK `GetCacheControl` **and** `GetReasoningMetadata` (and, via a bedrock-path test, `prepareParams`) accept lite-produced options.
- **Unit — error bodies:** checked-in fixtures `testdata/errors/openai_error.json` (`{"error":{...}}`) and `testdata/errors/anthropic_error.json` (`{"type":"error",...}`) fed through each wire client (streaming + non-streaming, HTTP 400/401/429/500) → assert `ProviderError.Code/Message/RequestID/Status` mapping; include a non-JSON error body case.
- **Integration — httptest fakes:** one server per protocol serving checked-in SSE fixtures; assert emitted `StreamPart` sequences.
- **Non-streaming `Generate` parity (per protocol):** fake server returns a full JSON body (chat completion / responses message / anthropic message, no SSE); assert `*fantasy.Response` fields equal SDK-captured goldens — this covers the `Generate` path Crush calls at `request_guard.go:111` and `hyper_credits.go:46`, for chat, responses, **and** anthropic (not just streaming).
- **Object-mode parity:** `GenerateObject`/`StreamObject` per protocol × `ObjectMode` (chat: Text/Tool/JSON per `language_model.go:897-920`; responses: Text/Tool per `:1373-1385`; anthropic: Text/Tool per `anthropic.go:1805-1813` GenerateObject / `:1816-1822` StreamObject) compared against SDK-captured goldens.
- **Unit — anthropic helpers (`helpers.go`, §4.3):** `ParseOptions` round-trip + malformed input; `GetCacheControl`/`GetReasoningMetadata` keyed lookup and type-mismatch → `nil`; `ToolResultCacheType` last-message fallback; `NewProviderOptions`/`NewProviderCacheControlOptions` store under `Name`; bridge-only parity: local helper vs `sdkanthropic.*` on identical inputs → equal outputs. Runs under **all four combos** of the §6 matrix.
- **Registration/decode-type tests:** for each of the four anthropic IDs, unmarshal a checked-in wrapper fixture and assert the concrete type per mode (bridge → SDK type, pure → lite type). Because `RegisterProviderType` is a silent `sync.Map.Store` (`provider_registry.go:25-27`, last write wins), this is the observable proof that each ID registers effectively exactly once per mode — a stray second registration flips the concrete type and fails. Run under **all four combos** of the §6 matrix.
- **Golden parity (C8):** **goldens are pre-generated and checked in** (captured once from the SDK default build via a documented manual command). CI and `task test` only **compare** lite output under `-tags liteprovider` against the checked-in files — they never regenerate goldens; regeneration is an explicit developer action when SDK reference behavior intentionally changes. Optionally fold in `CRUSH_VCR_TESTS=1` cassettes (`internal/agent/testdata`) as an end-to-end signal — cassettes are SDK-recorded HTTP, so they validate request-shape parity only if lite emits byte-comparable requests; treat as bonus, not gate.
- **Matrix:** every suite runs under default and `-tags liteprovider`; bridge/pure anthropic modes covered across **all four combos** (`liteprovider`; `+nobedrock`; `+nogoogle`; `+nobedrock,nogoogle`) per the §6 preamble, including the registration/decode-type tests; race detector on transport/SSE (concurrent stream reads) via `task test:race`.
- **Edge cases:** stream error mid-tool-call (no dispatch), empty content + tool calls, unknown SSE `event:` (skip with warning, do not crash), oversized SSE chunk, non-JSON error body, HTTP 429/401/400 mapping to `ProviderError.Code`.

## 9. Risks & Open Questions

1. **Responses event taxonomy** (biggest trap): missing/renamed event handling silently drops tool calls or reasoning; mitigation = C8 golden parity over the full fixture matrix, sourced from the SDK's switch statements (`responses_language_model.go:967-1224`).
2. **Reasoning/encrypted-content round-trip:** any divergence in `ResponsesReasoningMetadata` wrapper JSON breaks old sessions; mitigation = byte-compare goldens + fixture decode tests under both builds.
3. **Anthropic thinking signatures & redacted thinking:** lost signature = API errors on replay; the full alias bridge (§4.3) makes bridge-mode trivially safe (SDK-identical types through `prepareParams`/`GetReasoningMetadata`), native mode needs dedicated tests.
4. **cache_control placement:** subtle SDK heuristics; wrong placement = silent cache misses (cost only); golden request-JSON tests; bridge-mode assertion tests for bedrock interop (`GetCacheControl` + `GetReasoningMetadata` + `prepareParams`).
5. **Finish-reason → tool dispatch:** emitting anything but `tool_calls` on a tool turn = tools never run (`fantasy/agent.go:638`); the missing-finish/suppression rules are the highest-regression-risk logic — covered explicitly in C3/C8.
6. **Usage math:** cache/reasoning token fields differ per protocol; wrong mapping skews cost display (`usageCost` `agent.go:2284`) — parity goldens.
7. **Registry collision:** mitigated by tag mutual exclusion (openai stack) and the alias bridge (anthropic); because `RegisterProviderType` silently overwrites (`provider_registry.go:25-27`), the registration-mode decode-type tests (§8) are the only observable proof each ID registers once per mode; CI dep assertions added in C9.
8. **"Byte-identical default" impossibility:** build-constraint lines shift line numbers → binary differs in debug info; resolved as *behavioral* identity (§4.8). **Open question for parent:** confirm behavioral identity is acceptable, or authorize whole-file duplication (~4.7k LOC: coordinator ~1600 + agent ~2300 + content ~800) for strict binary equality.
9. **Brotli compression parity for hyper:** verify a brotli writer already exists in the module graph; if not, lite ships gzip-only (document; hyper accepts gzip).
10. **openaioauth/copilot openai-go imports:** assumed clean; C6 pre-flight must confirm (else same paired treatment).
11. **Scope of compat hooks:** coordinator's per-provider `extraBody` zoo (minimax/deepseek/zai/fireworks/baseten/alibaba/io-net) must be reproduced exactly — it lives in `getProviderOptions`, copied wholesale in C6; drift risk mitigated by keeping the two variants textually near-identical (API-mirroring rule §4.5).
12. **VCR cassettes:** SDK-recorded; lite may differ in incidental request headers — do not gate on them.

## 10. Handoff Instructions

1. **Environment:** every `go` invocation needs `unset LD_PRELOAD` first (libresolvefix.so dlsym failure otherwise); use `CGO_ENABLED=0 GOEXPERIMENT=greenteagc`; format with `task fmt` (gofumpt), lint with `task lint`, run `task test:race` before landing anything touching the SSE reader or transport.
2. **Read first:** `AGENTS.md`, `docs/plans/build-size-and-time.md` (Tier 2 section — update it in C9), then the behavioral specs: `$(go env GOMODCACHE)/charm.land/fantasy@v0.48.3/providers/{openai/language_model.go,openai/responses_language_model.go,openai/provider_options.go,openai/responses_options.go,anthropic/anthropic.go,anthropic/provider_options.go,openaicompat/*,openrouter/*,vercel/*,azure/azure.go}` and the streaming contract `fantasy@v0.48.3/agent.go:1383-1768`. Also study the existing tag pairs `internal/agent/provider_bedrock{,_off}.go` — that is the wiring pattern to copy.
3. **Design rules that are not negotiable:**
   - (a) lite packages mirror SDK APIs 1:1 (§4.5);
   - (b) JSON tags + wrapper methods copied verbatim (§4.4);
   - (c) anthropic alias bridge exactly as §4.3 — types + constants aliased with `var _` guards in bridge mode (incl. signature-identity guards for the six helpers), the six helpers implemented once in shared `helpers.go` (both modes), native structs + registration in pure mode; the wire client and helpers reference only package-local names in both modes; never emit lite-typed anthropic values in bridge mode;
   - (d) extra-body via `WithExtraBody`, never openai-go;
   - (e) every commit green under default **and** all four lite combos (§6 preamble);
   - (f) paired functions keep **identical signatures** across variants whenever untagged code calls them (`extractPrismModel`, `extractPrismSavings`, `SetReasoningResponsesData`, `HeaderFunc` per mode).
4. **Execute C1→C9 in order** (§6); do not start C6 until C2–C5 exist, since `coordinator_build_lite.go` imports them. After **C7** (when agent/content pairs land), immediately run `go list -deps -tags liteprovider ./... | grep openai-go` to catch stragglers early — it is not expected to be empty before C7, because `agent.go`/`content.go` still import the SDK until then. Verify all four tag combos (§6 preamble) after every milestone from C2 on.
5. **Do not touch:** the default (non-lite) behavior of `provider_bedrock*`, `provider_google*`, `content_google*` (existing pairs), fantasy module cache (read-only reference), and do not remove `anthropic-sdk-go` from `go.mod` — it stays for SDK bedrock and for bridge mode.
6. **Honest reporting:** size numbers in docs/commits = openai-go + Google SDK stacks only (~12.8 MB file); anthropic-sdk-go presence under plain lite is expected (SDK bedrock) and must be explained, not hidden; the 63–65 MiB figure belongs to a future bedrock phase, not this one.

## Appendix A: Verification commands (Termux)

```bash
unset LD_PRELOAD
export CGO_ENABLED=0 GOEXPERIMENT=greenteagc

# Default build + tests (must be unchanged/green)
go build ./...
go test ./...
go list -deps . | grep -c charmbracelet/openai-go   # same count as pre-change

# Lite build + tests
go build -tags liteprovider ./...
go test -tags liteprovider ./internal/agent/... ./internal/message/... ./internal/agent/hyper/...

# Dependency assertions (always with ./... — bare `go list -deps` only walks the main package)
go list -deps -tags liteprovider ./... | grep charmbracelet/openai-go   # must be EMPTY
go list -deps -tags liteprovider ./... | grep anthropics/anthropic-sdk-go  # present: SDK bedrock
go list -deps -tags liteprovider ./... | grep -E 'fantasy/providers/(openai|openaicompat|openrouter|vercel|azure|google)|google.golang.org/genai'  # must be EMPTY

# Four-combo matrix (bridge ×3 + pure): build + targeted tests per combo
for t in "liteprovider" "liteprovider,nobedrock" "liteprovider,nogoogle" "liteprovider,nobedrock,nogoogle"; do
  echo "== $t"
  go build -tags "$t" ./...
  go test -tags "$t" ./internal/agent/... ./internal/message/...
done

# nobedrock drops the Anthropic SDK (Google is already lite)
go list -deps -tags liteprovider,nobedrock ./... | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|google.golang.org/genai'  # must be EMPTY

# Pure-mode combo must drop anthropic + google (+ both SDKs)
go list -deps -tags liteprovider,nobedrock,nogoogle ./... | grep -E 'charm.land/fantasy/providers/(anthropic|google)|anthropics/anthropic-sdk-go|charmbracelet/openai-go'  # must be EMPTY
go build -tags liteprovider,nobedrock,nogoogle ./...
go test -tags liteprovider,nobedrock,nogoogle ./internal/agent/... ./internal/message/...

# Tag matrix + quality gates
./scripts/check-build-tags.sh --vet-only
./scripts/check-build-tags.sh
task fmt && task lint && task test && task test:race

# Optional VCR signal (bonus, not a gate)
CRUSH_VCR_TESTS=1 go test ./internal/agent
```

## Appendix B: Registered type IDs (exact strings)

```
openai.options
openai.file_options
openai.metadata
openai.responses.options
openai.responses.metadata
openai.responses.reasoning_metadata
openai.responses.web_search_call_metadata
anthropic.options
anthropic.reasoning_metadata
anthropic.cache_control_options
anthropic.web_search_result_metadata
openai-compat.options
openai-compat.content_extra_fields
openrouter.options
openrouter.metadata
vercel.options
vercel.metadata
```

Sources: `fantasy/providers/openai/provider_options.go:34-36`, `responses_options.go:15-18`, `anthropic/provider_options.go:40-43`, `openaicompat/provider_options.go:14-15`, `openrouter/provider_options.go:30-31`, `vercel/provider_options.go:12-13`. Azure registers none.
