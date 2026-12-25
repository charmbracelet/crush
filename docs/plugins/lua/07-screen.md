---
title: The screen
summary: Put panels around the chat, change how messages and tool calls look, extend the input, and add themes.
description: Reference for crush.ui.panel, hide, working and placeholder, for drawing tool calls and rewriting messages, for cards in the chat, for the input with keys and completions, and for themes in Lua.
tags: Lua plugins, crush.ui.panel, crush.ui.draw, crush.chat, crush.editor, crush.theme
---

![Crush with a dashboard plugin: test results and context in the sidebar, the branch and time in the status line](/img/crush/lua-dashboard.png)

What these functions show is a [view](/plugins/lua/drawing).

## Panels: `crush.ui.panel`

```lua
local panel = crush.ui.panel("sidebar", {
  title = "Deploys",
  view = function(w) return "● staging" end,
})
```

If the view is all you need, pass it instead of the table:
`crush.ui.panel("status", "ready")`. While a view returns `nil`, its panel takes no
space. The handle has `set(view)` and `remove()`.

| Region | |
| --- | --- |
| `"top"`, `"bottom"` | Above and below everything else |
| `"above_editor"`, `"below_editor"` | Around the input |
| `"sidebar"` | A section of the sidebar. `before` or `after` names the section it stands next to, such as `"lsp"`. Without them, it comes before `"files"` |
| `"status"` | A part of the status line. `align` is `"left"` or `"right"` |
| `"landing"` | The start screen, under the logo |
| `"overlay"` | Floats over the chat, `width` cells wide. `anchor` says where, such as `"center"` or `"top_right"`, the default. `x` and `y` move it from there, or from the top left if there is no `anchor` |

| Option | For | |
| --- | --- | --- |
| `order` | all | Panels with a lower number come first |
| `min_width`, `min_height` | all | The smallest terminal to show it in |
| `on_click` | all | `fn(x, y, button)`. Positions count from 1 where the view starts |
| `title`, `border` | all but `status` | A heading, and `true` for a frame |
| `height`, `max_height` | all but `status` | In rows. Without a height, the panel is as tall as what it shows |

Panels never push the chat away. When the terminal gets small, long ones shrink
first.

## Crush's own screen

| Function | |
| --- | --- |
| `crush.ui.hide(part)` | Takes a part off the screen, or a list of them |
| `crush.ui.show(part)` | Brings back what your plugin hid |
| `crush.ui.working(options)` | What moves while the model works |
| `crush.ui.placeholder { ready, working }` | The text in the empty input. Lists take turns. `crush.ui.placeholder()` gives Crush's own back |

These parts can be hidden:

- `logo`, which is every logo, `header` and `header.logo`
- `sidebar`, or only its `sidebar.logo`, `sidebar.session`, `sidebar.path`,
  `sidebar.model`, `sidebar.agents`, `sidebar.files`, `sidebar.lsp`,
  `sidebar.mcp`, `sidebar.skills` or `sidebar.channels`
- `landing`, or only its `landing.logo`, `landing.path`, `landing.model`,
  `landing.lsp`, `landing.mcp`, `landing.skills` or `landing.channels`
- `help`, or only its `help.keys` or `help.mode`
- `pills`, the to-dos and queued prompts
- `editor.icon`

```lua
crush.ui.working {
  frames = { "·", "•", "●", "•" },
  interval = 0.15,
  text = function(seconds) return "Thinking hard, " .. seconds .. "s" end,
}
```

Each frame shows for `interval` seconds, or 0.1 if you leave that out. `text`
can be a string, too. `crush.ui.working(false)` stops all movement, and
`crush.ui.working()` gives Crush's own animation back.

## Drawing tool calls: `crush.ui.draw`

```lua
crush.ui.draw("bash", function(call, w)
  local head = crush.ui.row { "$ " .. (call.input.command or ""), crush.ui.text(call.status, { fg = "info" }), gap = 2 }
  if call.expanded then return { head, call.output } end
  return head
end, { header = false })
```

Draws the calls of a tool in the chat, whoever the tool belongs to. The name can
have `*` in it. If the function returns `nil`, Crush draws the call itself, and it
does the same if your function fails.

Your drawing goes below Crush's line with the tool's name. `header = false`
leaves that line out. `call` has:

| Field | |
| --- | --- |
| `id`, `name`, `session` | |
| `input` | What the model passed. While it is still writing, some of it may be missing |
| `status` | `"pending"`, `"running"`, `"done"`, `"failed"` or `"canceled"` |
| `output` | The text of the result, or what the tool has printed so far |
| `data` | What the tool attached to its result, such as the `data` of a tool in Lua |
| `expanded` | Whether the user opened the call |
| `seconds` | How long it has been running, or ran |

`crush.ui.expand_tools(true)` opens all calls, and `false` closes them.

## Rewriting text: `crush.ui.rewrite`

```lua
crush.ui.rewrite("assistant", function(text)
  return (text:gsub("#(%d+)", "[#%1](https://github.com/me/app/issues/%1)"))
end)
```

Changes how messages look, not what is stored or sent. Return `nil` to leave the
text as it is. The roles are `"user"`, `"assistant"` and `"thinking"`. The text
is Markdown, with the code in it: this sample would also link a color such as
`#333`, which the example
[issues.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/issues.lua)
leaves alone.

The function also gets the message as `{ id, session, role, done }`, and `done` is
`false` while it is being written.

## Cards: `crush.chat`

A card is something of your plugin's in the chat. It is kept with the session.

```lua
crush.chat.card("deploy", function(data, w)
  return crush.ui.box(data.name .. " is " .. data.state)
end)

crush.command("deploy", function()
  local id, err = crush.chat.add("deploy", { name = "web", state = "starting" })
  if not id then return crush.notify(err, "warn") end
  crush.sleep(5)
  crush.chat.update(id, { name = "web", state = "live" })
end)
```

| Function | |
| --- | --- |
| `card(kind, fn)` | Says how a kind of card looks. The third argument is `{ id, session, expanded }` |
| `add(kind, data, { tell, session })` | Adds a card to the end of the chat and returns its ID. `data` is any table, text or number |
| `update(id, data)` | Changes a card |
| `remove(id)` | Takes it away |

The model never sees a card, only what you `tell` it, which goes along with the
next prompt. A card needs a session, the open one unless you give the ID of
another. If none is open, `add` returns `nil` and a message.

Without your plugin, a note is all that's left of its cards.

![Two examples at work: compact.lua shows each tool call in one line, and commit.lua adds a card with the commit it made](/img/crush/lua-commit.png)

## The input: `crush.editor`

| Function | |
| --- | --- |
| `text()`, `set(text)` | What the user has typed so far |
| `insert(text)` | Types at the cursor |
| `cursor()`, `set_cursor(line, column)` | `cursor()` returns `{ line, column }`. Both count from 1, and columns are bytes, as in Lua's string functions |
| `submit()` | Does what enter does |
| `attach(path)` | Attaches a file. Returns `true`, or `nil` and what is wrong with the file |
| `focus()`, `blur()` | Gives the keyboard to the input, or to the chat |
| `prompt(view)` | Shows a view in place of the `>` |
| `cursor_style(style)` | `"block"`, `"bar"` or `"underline"` |
| `highlight(words, style)` | Draws words in a style while the user types, such as `{ fg = "primary", bold = true }`. With a list of colors as `fg`, each letter gets the next one. `set(style)` on what it returns changes the look |

### Keys: `on_key`

```lua
crush.editor.on_key(function(key, text)
  if key == "ctrl+t" then
    crush.editor.insert(os.date("%H:%M"))
    return true
  end
end)
```

The function sees every key before the input does, except those that an open
popup or the attachments take. Return `true` if you handled it. This is enough
for a [vim mode](/plugins/lua/examples). `text` is what the key types, or `""`.

Be quick here. After a quarter of a second the key goes to the input as usual, so
a slow plugin can't hold up typing. If that happens three times in a row, the
function gets no more keys until the plugin is loaded again. Waiting for the user
is fine, as in a dialog. `ctrl+c` and the key of the palette never get this far, and
while the agent works, `esc` stops it whatever you return.

### Completion: `complete`

```lua
crush.editor.complete("#", function(query)
  return {
    { label = "#12", detail = "Fix the parser", attach = "docs/12.md" },
    { label = "#13", detail = "Faster startup", insert = "issue 13" },
  }
end)
```

Opens a popup like the one for `@` when the user types `#` at the start of a
word. Items are strings, or tables with a `label`, a `detail` and a file to
`attach`. What the user picks takes the place of the `#` and what they typed
after it. That's `insert` if you give one, or else the label, with a `#` in
front if it has none.

Crush filters the items by what is typed. If you search yourself, pass
`{ items = fn, filter = false }` instead of the function.

![A popup with open issues after typing a # in the input](/img/crush/lua-issues.png)

## Themes: `crush.theme`

```lua
crush.theme.add("harbor", {
  base = "charmtone-panther",
  primary = "#5fa8d3",
  bg_base = "#0f1a24",
})
```

The theme shows up next to the others. You can set every
[color](/plugins/lua/drawing#colors) that has a name. What you leave out comes
from `base`, another theme.

| Function | |
| --- | --- |
| `add(name, theme)` | Adds a theme. `replace = true` lets it take the name of a built-in one |
| `use(name)` | Shows a theme for now, until the user picks one or your plugin unloads |
| `current()` | The name of the theme on screen |
| `list()` | The names of all themes |
| `color(name)` | A color of the theme on screen, as `"#rrggbb"`. In views you don't need it: `fg = "primary"` follows the theme by itself |
