# Crush: read the route's own facts for custom-provider model config

- Upstream: `charmbracelet/crush` (29k stars), provider configuration per
  https://crush.charm.land/providers (custom providers declare base URL and
  per-model settings including context length in crushrc).
- Deliverables: `client/check.ts` (reference client, bun/node, no dependencies)
  and `server/` (a listing item whose `describedby` carries a model-layer
  facts document inline, contract H4 — the spec repo's OpenAI example listing
  reused as the fixture).
- Integration point: custom-provider model registration — facts
  `limit.context`/`limit.output` would populate the same per-model fields
  crushrc declares by hand today, under explicit user configuration (C4).
- Behavior: decode `describedby` data, verify size and sha256 over the exact
  bytes, read limits type-checked; any failure is a warning and behavior is
  unchanged (C1-C5).
- Verification: `bun client/check.ts server/listing.json gpt-6.1-sol` prints
  `{"model":"gpt-6.1-sol","layer":"model","context":1050000,"output":128000}`
  with digest and size verified. Not wired into a Crush checkout; the checker
  is the contract logic the provider-config path would call.
