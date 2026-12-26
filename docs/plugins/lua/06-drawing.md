---
title: Drawing
summary: Build what your plugin shows from text, rows, boxes, tables, charts, Markdown and pictures.
description: Reference for the elements of crush.ui that Lua plugins draw with, their options for color, size, alignment, borders and wrapping, and how views are updated.
tags: Lua plugins, crush.ui, views, tables, charts, markdown, layout
---

![A page of the gallery plugin with tables, lists and key hints](/img/crush/lua-gallery.png)

Panels, programs, cards and everything else that a plugin shows is a view: a
function that returns what to show. You say what is there, and Crush places it,
wraps it and gives it the colors of the theme.

```lua
local ui = crush.ui

local function view(w, h)
  return {
    ui.row { ui.badge("api", { bg = "success" }), ui.spacer(), "3 deploys" },
    ui.table({
      { "build", "done", "3s" },
      { "deploy", "running", "41s" },
    }, { columns = { "Step", "Status", { "Time", align = "end" } } }),
    ui.progress(0.65, { label = "65%" }),
  }
end
```

A view returns an element, a string, a number, or a list of those, which go
below each other. `nil` and `false` show nothing, so
`failed and ui.text("Failed")` works. It gets the width and height that it has.
The height is 0 where there is no limit, as in a panel without a `height`.

Crush calls your view again whenever code of your plugin has run. Keep what it
shows in variables, and change those from events and timers.

A view can't wait, so it can't call anything that does. That's commands, files,
HTTP, models and questions, but also `crush.session`, `crush.agent`,
`crush.editor.text()` and `crush.emit`. It can read `crush.config`,
`crush.settings`, `crush.store()` and `crush.theme.color()`. The same goes for
`when`, and for the functions that you give to `crush.ui.draw`,
`crush.ui.rewrite` and `crush.chat.card`.

## Elements

Each takes its content and a table of options. They can share a table, too:
`ui.row { "a", "b", gap = 1 }`.

| Element | |
| --- | --- |
| `text(content)` | Text that wraps. A list of strings and other texts flows as one paragraph. `ansi = true` is for the output of a program, with its colors |
| `row(items)`, `col(items)` | Things next to each other, or below each other. `gap` is the space between them, also in a `box`, `list` or `table`. `justify` is `"start"`, `"center"`, `"end"` or `"between"`. A row with `wrap = true` goes on in a new line |
| `box(items)` | A column with a border. `title`, `title_align` and `footer` go into the border |
| `spacer()` | Takes the space that is left, and pushes the rest to the side |
| `rule(title)` | A line across, maybe with a title in it |
| `markdown(text)` | Markdown, looking like the model's replies |
| `code(text)` | Source code in color. `lang` is a language or the name of a file, and `line` the number of the first line, if you want numbers |
| `diff(text)` | A diff as `git` prints it. Or give both versions: `ui.diff { old = a, new = b, path = "main.go" }`. `layout = "split"` puts them side by side |
| `table(rows)` | Rows of cells. `columns` has the titles, or tables with a title and `width`, `grow` or `align`. `selected` is the number of a row |
| `list(items)` | A list with bullets. `bullet = "1."` numbers it, and `""` leaves them out. With `selected`, it scrolls to that item |
| `progress(value)` | A bar for a value from 0 to 1. `label` goes next to it, and `gradient` is `true` or a list of colors |
| `sparkline(values)` | A small chart. `min` and `max` set its range |
| `spinner(label)` | Turns by itself. `size = 15` is the animation that Crush has while it's thinking |
| `badge(text)` | A short text on a color |
| `keys(pairs)` | Key hints: `ui.keys { { "enter", "open" }, { "esc", "close" } }` |
| `gradient(text)` | Text that goes from one color to another, `from` and `to` |
| `pixels(rows)` | A picture from rows of colors. Two pixels fit into a cell, one above the other. `false` lets the background through |
| `image(path)` | A picture from a file, whose path is relative to the project. Without a size, it gets at most 20 lines |

## Options for all of them

| Option | |
| --- | --- |
| `fg`, `bg` | A [color](#colors) |
| `bold`, `italic`, `underline`, `strike`, `faint`, `reverse` | `true` or `false` |
| `link` | An address to open with a click |
| `width`, `height` | In cells, or like `"50%"` |
| `grow` | How much of the space that is left it takes. `true` is 1, and `grow = 2` gets twice as much |
| `align`, `valign` | `"start"`, `"center"` or `"end"`. `"left"`, `"right"`, `"top"` and `"bottom"` work, too |
| `pad`, `margin` | Space inside and outside: a number for all sides, or a list such as `{ 0, 2 }` for vertical and horizontal, or `{ 1, 2, 0, 2 }` for top, right, bottom and left |
| `border`, `border_fg` | `"rounded"`, `"normal"`, `"thick"`, `"double"`, `"block"`, `"hidden"` or `"none"`, and its color |
| `wrap` | `false` cuts text that is too long instead of wrapping it. `"start"` and `"middle"` say where to cut. `table`, `code`, `diff` and `badge` cut unless you say `true` |

Colors and text styles also hold for everything inside of an element.

## Colors

A color can be a hex color such as `"#ff8800"`, a number from 0 to 255, or a
name of [Charmtone](https://github.com/charmbracelet/x/tree/main/exp/charmtone)
such as `"charple"`. The best choice is one of the names below. They stand for
the colors of the user's [theme](/configuration/themes), so your plugin always
fits in:

| For | Names |
| --- | --- |
| Accents | `primary`, `secondary`, `accent`, `keyword`, and `on_primary` for text on the first |
| Text | `fg_base`, `fg_subtle`, `fg_more_subtle`, `fg_most_subtle` |
| Backgrounds, lines | `bg_base`, `bg_least_visible`, `bg_less_visible`, `bg_most_visible`, `separator` |
| Good and bad news | `success`, `success_more_subtle`, `success_most_subtle`, `info`, `info_more_subtle`, `info_most_subtle`, `warning`, `warning_subtle`, `error`, `destructive`, `destructive_subtle`, `attention`, `busy` |
| Modes and buttons | `plan`, `plan_more_subtle`, `yolo`, `button`, `button_subtle`, `button_inactive`, `button_hovered` |
| Diffs | `diff_insert_fg`, `diff_insert_code_bg`, `diff_insert_gutter_bg`, and the same with `diff_delete_` |
| The terminal's own | `ansi_black`, `ansi_red`, `ansi_green`, `ansi_yellow`, `ansi_blue`, `ansi_magenta`, `ansi_cyan`, `ansi_white`, and the same with `ansi_bright_` |

The [gallery](/plugins/lua/examples) is a plugin that shows every element.
