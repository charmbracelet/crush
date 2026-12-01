# TUI capture / validation harness

Small utilities used to produce the screenshots in `docs/tui-comparison/`.
They live in their own Go module so they do not affect `go test ./...` of the
main Crush module.

## Pipeline

`freeze` renders ANSI as a **linear** stream: it honours SGR colour codes but
ignores cursor movement and clear-screen sequences. Interactive TUIs redraw by
moving the cursor, so a raw capture must be replayed into a final-screen grid
before freezing.

```
TUI --(xpty capture)--> raw.ansi --(grid replay)--> linear.ansi --(freeze)--> png
```

## Usage

```sh
cd scripts/tui-capture

# 1. Capture a running TUI for 6 seconds at 110x34.
go run . -out crush.ansi -secs 6 -w 110 -h 34 -- /path/to/crush

# 1b. Or send keys after startup to capture a specific screen. The tool waits
# -settle (2s by default) for the first frame, then 500ms after each key,
# before finishing the remainder of -secs. Use a longer settle when terminal
# capability probes delay the first frame.
go run . -out models.ansi -secs 20 -settle 16s -w 110 -h 34 -keys 'ctrl+l' -- /path/to/crush

# 2. Replay into the final screen as linear SGR-styled lines.
go run ./render -in crush.ansi -out crush.linear.ansi -w 110 -h 34

# 3. Render to an image. Let freeze size it from the content: -W/-H are
# pixel dimensions, not terminal cells, in current freeze versions.
freeze crush.linear.ansi -o crush.png
```

`-keys` takes a comma-separated list. Recognised names are `ctrl+l`,
`ctrl+p`, `ctrl+c`, `enter`/`return`, `esc`/`escape`, `tab`, `up`, `down`;
anything else is written verbatim, so a bare letter types itself. For
example, `-keys 'ctrl+l,/'` opens the model picker and then its filter field.
`-settle` takes a Go duration (`16s`, `500ms`, …); keep `-secs` longer than
`settle` plus 500ms per key.

On Windows the capture tool sets the console output code page to UTF-8 so
Unicode glyphs survive ConPTY. On Linux/macOS a normal PTY is used.

Then apply the semantic judge from the `tui-validation-testing` skill to the
PNG, using criteria such as: brand visible, composer visible, cwd/model/version
visible, key hints discoverable, clear hierarchy, no broken characters.

## Limitations

- The grid replay implements a pragmatic subset of VT (SGR, `H/f`, `J`, `K`,
  `X` (ECH), cursor moves, CRLF, tabs). Complex DCS/OSC payloads are ignored.
- A few non-ASCII glyphs may still be mangled by ConPTY; treat screenshots as
  layout evidence, not pixel-perfect reproductions.
- Kill-after-timeout means the final frame may be partial. Capture longer than
  needed and let the app settle.
