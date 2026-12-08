# Chat rendering performance

How the chat transcript stays cheap to redraw while messages stream in.
This note documents the caching layers that exist in the code today; the
F-numbered items below are the sections other files cite.

## Why it matters

The chat view re-renders on every animation tick (spinners), every
streaming delta, and every scroll or resize. A naive implementation would
re-run glamour over the whole assistant message and re-parse the full
transcript's ANSI on each frame, which starves the terminal emulator
during long reasoning traces. The layers below each cut a different kind
of repeated work.

## Layers

### Per-item render caches (`cachedMessageItem`)

`internal/ui/chat/messages.go` defines `cachedMessageItem`, embedded by
every message item (assistant, tool, user, compaction, subagent, group).
It stores the last rendered body keyed by width, plus a small set of
prefixed variants (blurred, focused, compact) keyed by width and a
variant key. Items invalidate with `clearCache` when their data changes
and must not rely on the cache while animating or while a highlight
range is active, since those frames depend on state the key does not
capture. Tool items bump the list version on animation frames so the
list-level cache below re-renders them instead of serving a frozen
spinner.

### Streaming markdown stable-prefix cache (F8)

`internal/ui/chat/streaming_markdown.go` caches a "stable prefix"
glamour render. During streaming, the trailing partial of a document
changes on every delta, but everything before the last safe boundary is
fixed. The cache keeps the raw render of that stable prefix and only
re-renders the trailing piece, concatenating the two.

`findSafeMarkdownBoundary` picks the cut: a position immediately after a
blank line where no markdown construct is open (fenced code block, list,
table, block quote, setext header). At such a boundary glamour's
block-by-block render of the prefix followed by the render of the rest
is byte-identical to rendering the whole, with one exception: the first
block of a piece drops its leading separator, so later pieces render
behind a sentinel block that renders to nothing.

Invariants: `stablePrefix` is always a literal byte prefix of the latest
content (otherwise the cache is dropped), `stablePrefixRender` is that
prefix's render as it appears in the whole document, and a width change
drops the cache. The same mechanism is applied independently to the
thinking section and the plan card, since they render through different
renderers and their cached prefixes are not interchangeable.

### Draw cache (F9)

`internal/ui/model/chat.go` memoizes the decoded form of the last
`list.Render` output. `uv.StyledString.Draw` re-parses ANSI into cells on
every call; when consecutive frames are byte-identical the cached
`uv.Buffer` is copied instead. The cache is keyed by the rendered string
and the screen's width method (graphemes vs wcwidth pick different
decoders, so a buffer is only valid for the method it was decoded with).
It is independent of the draw area, so resize and scroll changes that
produce the same string still hit. It holds a single entry, invalidated
implicitly by string inequality on the next draw.

## References

- `internal/ui/chat/messages.go` - `cachedMessageItem`
- `internal/ui/chat/streaming_markdown.go` - F8 stable-prefix cache
- `internal/ui/model/chat.go` - F9 draw cache
