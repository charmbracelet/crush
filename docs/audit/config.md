# Audit: config and providers

Scope: `internal/config`, `internal/cmd` (provider/login/model/schema flow),
`docs/config`, `docs/crushrc`, and `schema.json`.

Baseline: `env -u LD_PRELOAD go build ./...` is clean. `go vet` was not
before B1.

| ID | Severity | Location | Issue | Evidence | Fix | Status |
| --- | --- | --- | --- | --- | --- | --- |
| B1 | high | `internal/config/config.go:360` | `reduce_motion` struct tag is malformed, so `go vet` fails and reflection-based tag consumers can misread it. | `go vet ./internal/config/...` reports `bad syntax for struct tag value`; the tag uses `\,` while neighbouring tags use `\\,`. | Escape the comma consistently. | fixed |
| B2 | medium | `internal/config/config.go:409-410` | Completion-limit schema text says "the ls tool", but these fields configure file-completion depth/items, not a tool (the `ls` tool was removed). | `Completions.MaxDepth`/`MaxItems` are read by `load.go` for completions; no `ls` tool exists. | Reword descriptions and regenerate `schema.json`. | fixed |
| B3 | low | `schema.json` | Generated schema drifts from struct tags after B1/B2. | `task schema` output differs from the committed file. | Regenerate. | fixed |
| B4 | low | `docs/config/README.md` | Permission examples use removed tools (`view`, `ls`, `bash`). | Same tool inventory as the docs audit. | Update to `read`, `glob`, `shell`. | fixed |
| B5 | low | provider add flow | Documented flags (`--tool-alias`, `--tool-param-alias`) are covered by tests; no change needed. | `internal/shellconfig/provider_test.go` and alias tests exercise the flags. | None. | verified |
| B6 | high | `internal/config/config.go:resolvePlanTools` | Plan mode dropped the `subagent` tool even though the plan prompt, `readOnlyParent(AgentPlan)`, and `TestResolveSubAgentAccess` all state plan mode may delegate read-only work. | `resolvePlanTools` listed only glob/grep/question/read; `internal/agent/delegation_mode_test.go` expects plan to delegate reads. Its comment also claimed LSP and both delegation styles were present. | Add `subagent`, fix the comment, and update plan tool expectations in `internal/config/load_test.go` and `internal/agent/plan_prompt_test.go`. | fixed |
