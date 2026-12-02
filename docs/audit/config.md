# Audit: config and providers

Scope: `internal/config`, `internal/cmd` (provider/login/model/schema flow),
`docs/config`, `docs/crushrc`, and `schema.json`.

Baseline: `env -u LD_PRELOAD go build ./...` is clean. `go vet` is not.

| ID | Severity | Location | Issue | Evidence | Fix | Status |
| --- | --- | --- | --- | --- | --- | --- |
| B1 | high | `internal/config/config.go:360` | `reduce_motion` struct tag is malformed, so `go vet` fails and reflection-based tag consumers can misread it. | `go vet ./internal/config/...` reports `bad syntax for struct tag value`; the tag uses `\,` while neighbouring tags use `\\,`. | Escape the comma consistently. | fixed |
| B2 | medium | `internal/config/config.go:409-410` | Completion-limit schema text says "the ls tool", but these fields configure file-completion depth/items, not a tool (the `ls` tool was removed). | `Completions.MaxDepth`/`MaxItems` are read by `load.go` for completions; no `ls` tool exists. | Reword descriptions and regenerate `schema.json`. | fixed |
| B3 | low | `schema.json` | Generated schema drifts from struct tags after B1/B2. | `task schema` output differs from the committed file. | Regenerate. | fixed |
| B4 | low | `docs/config/README.md` | Permission examples use removed tools (`view`, `ls`, `bash`). | Same tool inventory as the docs audit. | Update to `read`, `glob`, `shell`. | fixed |
| B5 | low | provider add flow | Documented flags (`--tool-alias`, `--tool-param-alias`) are covered by tests; no change needed. | `internal/shellconfig/provider_test.go` and alias tests exercise the flags. | None. | verified |
