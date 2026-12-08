---
title: Widgets
summary: A widget is text a plugin draws above the prompt, from a single line to an ASCII-art animation or a command's output.
description: Write a Crush widget plugin in Bash to draw text, animations, and live command output above the prompt, with frames, colors, alignment, and refresh intervals.
tags: plugins, widgets, animation, tui, shell
---

A widget is a bit of text a plugin draws in Crush itself: a status line, a
clock, the branch you're on, or a little animated mascot. It can sit still,
animate through frames, or show whatever a command prints.

Widgets go in a _slot_, a place on the screen set aside for them. For now
there's one, `above-prompt`, the strip between the chat and the prompt editor,
and it's the default. Widgets show on the landing screen and in a chat.

This page covers the common cases. Every flag is listed in the [Widget,
Schedule & Palette Reference](/plugins/widget-schedule-palette-reference).

## A first widget

```bash
# ~/.config/crush/plugins/hello.sh
widget frame hello --text "Hello from a plugin"
```

Restart Crush and the line sits right above the prompt.

`widget frame` gives a widget a frame of text, creating the widget if it
doesn't exist yet. `widget add` sets everything else about it, like how it's
aligned and what color it is:

```bash
# ~/.config/crush/plugins/hello.sh
widget add hello --align center --color Dolly
widget frame hello --text "Hello from a plugin"
```

## Animations

Give a widget more than one frame and it animates. Each frame shows for its
`--duration`, a second unless you say otherwise, then the next one takes over,
and after the last one it starts again.

Here's Crush's mascot. Its heart beats twice, rests, and now and then it
blinks:

```bash
# ~/.config/crush/plugins/heartbit.sh
# Older Crush versions don't know `widget`: skip this file there.
widget remove heartbit 2>/dev/null || exit 0

open='    ▄▄▄▄▄▄▄▄    ▄▄▄▄▄▄▄▄
  ███████████  ███████████
████████████████████████████
████████████████████████████
██████████▀██████▀██████████
██████████ ██████ ██████████
▀▀██████▄████▄▄████▄██████▀▀
  ████████████████████████
    ████████████████████
       ▀▀██████████▀▀
           ▀▀▀▀▀▀'

blink='    ▄▄▄▄▄▄▄▄    ▄▄▄▄▄▄▄▄
  ███████████  ███████████
████████████████████████████
████████████████████████████
████████████████████████████
██████████▄██████▄██████████
▀▀██████▄████▄▄████▄██████▀▀
  ████████████████████████
    ████████████████████
       ▀▀██████████▀▀
           ▀▀▀▀▀▀'

widget add heartbit --align center --color Dolly

widget frame heartbit --duration 1.8s --text "$open"
widget frame heartbit --duration 120ms --color Blush --text "$open"
widget frame heartbit --duration 120ms --text "$open"
widget frame heartbit --duration 120ms --color Blush --text "$open"
widget frame heartbit --duration 1.6s --text "$open"
widget frame heartbit --duration 150ms --text "$blink"
```

A few things make this work:

- The art lives in shell variables, so every frame can reuse it. A plugin is
  just Bash.
- A frame's `--color` wins over the widget's. Two quick flashes of `Blush`
  read as a heartbeat.
- A widget is as tall as its tallest frame, and shorter frames are padded to
  match, so an animation never makes the prompt jump around.

Durations take a unit: `150ms`, `1.8s`, `2m`. A frame shows for at least
50ms, the pace of Crush's own animations, even if you ask for less. Animations
pause while your terminal reports that its window isn't focused, so Crush
doesn't keep redrawing a window you're not looking at.

### ASCII art from a here-document

Typing art into `--text "..."` gets awkward fast. Leave `--text` off and
`widget frame` reads the frame from stdin instead, so you can paste the art
into a here-document as it is:

```bash
# ~/.config/crush/plugins/cat.sh
widget frame cat <<'EOF'
 /\_/\
( o.o )
 > ^ <
EOF
```

Quote the delimiter (`'EOF'`) so nothing inside gets expanded. Leading spaces
are kept, and the newline that ends the here-document is dropped.

## Alignment and color

`--align` places the widget in the width of its slot: `left` (the default),
`center`, or `right`. The whole block moves together, so centered ASCII art
keeps its shape instead of having each line centered on its own. Lines wider
than the slot are cut off with `…` rather than wrapped.

`--color` takes a hex code like `#ff6ac1`, an ANSI color number from 0 to
255, or a Charmtone name like `Dolly`, `Guac`, or `Malibu`. Set it on the
widget, on a frame, or both. A color Crush doesn't recognize is ignored, and
the text keeps your terminal's default color.

## Text from a command

A widget can show a command's output instead of fixed frames:

```bash
# ~/.config/crush/plugins/clock.sh
widget add clock --align right --color Squid \
  --command 'date +%H:%M' --every 30s
```

The command runs as soon as Crush opens, and its output becomes the widget's
text. With `--every`, it runs again on that interval, which can't be shorter
than a second. Without it, it runs once.

- The command runs in the project folder, like every [plugin
  job](/plugins/jobs), with the same environment variables.
- Trailing newlines are trimmed, and only the first 20 lines are kept.
- Empty output hides the widget until the command prints something again.
- A run gets 10 seconds. Change that with `--timeout`.
- If a run fails or times out, the widget keeps its last text and Crush logs a
  warning, rather than flashing an error at you on every refresh.
- A widget's command can't send the agent prompts, since it may refresh every
  second. [`crush prompt`](/plugins/jobs#crush-prompt) is ignored there, and
  Crush logs that it was. Prompts come from [schedules](/plugins/schedules)
  and [palette commands](/plugins/palette-commands).

Frames and a command work together: the frames show until the command's first
output arrives, which makes them a handy placeholder:

```bash
# ~/.config/crush/plugins/weather.sh
widget add weather --every 30m \
  --command 'curl -fsS "https://wttr.in/?format=3"'
widget frame weather --text "Checking the weather…"
```

## Setting the text from a job

Schedules and palette commands can change a widget's text too, with
[`crush widget`](/plugins/jobs#crush-widget). That's handy when a job learns
something worth showing:

```bash
# ~/.config/crush/plugins/build.sh
widget frame build --text "build: not checked yet"

schedule add build --every 10m --timeout 300 --command '
  if go build ./... 2>/dev/null; then
    crush widget build "build: ok"
  else
    crush widget build "build: failing"
  fi'
```

Text set this way replaces the widget's frames until
`crush widget build --clear` hands them back. A widget with a command of its
own shows the command's output again after its next run.

## How widgets share the screen

Widgets in the same slot stack top to bottom, in order of their names. Each
one is as tall as its tallest frame, or as its text when a command or a job
set it.

Widgets never crowd out the conversation. One that would leave the pane above
it fewer than five rows is left out until there's room, while smaller ones
still show. All of them step aside while something else needs the prompt
area, like the agent asking you a question or a finished plan waiting for your
go-ahead.

## Overriding a plugin's widget

You can restyle a plugin's widget from your own config, global or project,
without copying it. Only the settings you name change:

<code-group>

```bash title="crushrc"
widget add heartbit --align right --color Guac
```

```json title="crush.json"
{ "widgets": { "heartbit": { "align": "right", "color": "Guac" } } }
```

</code-group>

To switch one off:

<code-group>

```bash title="crushrc"
widget add heartbit --disabled true
```

```json title="crush.json"
{ "widgets": { "heartbit": { "disabled": true } } }
```

</code-group>

Frames add up across files: a frame in your config is added after the
plugin's, not in place of them. To replace a plugin's frames, switch its
widget off and declare your own under another name.

Settings for a widget nothing declares, say after you remove its plugin, are
ignored with a warning.

## Rules and gotchas

- Widget names start with a letter or digit, then use letters, digits, `_`,
  `.`, and `-`, up to 64 characters.
- `--every` needs a `--command` to run.
- `widget remove` only removes a widget declared earlier in the same file. To
  turn off one from another file, use `--disabled true`.
- A mistake in a widget stops Crush from starting and names the widget, so you
  find out right away rather than staring at an empty strip.
- A Crush from before widgets doesn't know the `widget` command, and a plugin
  using it can stop that Crush from starting. Begin the plugin with
  `widget remove NAME 2>/dev/null || exit 0`, as heartbit does: an older Crush
  skips the rest of the file, and a newer one has nothing to remove yet and
  carries on.
