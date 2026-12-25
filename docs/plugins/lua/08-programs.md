---
title: Programs
summary: Write interactive UI in Lua, from a file browser to a game.
description: Reference for crush.ui.run and crush.ui.open, with the fields of a program, its messages for keys, mouse, paste and ticks, where it appears, how it returns results, and text fields.
tags: Lua plugins, crush.ui.run, Bubble Tea, interactive UI, textinput
---

![The snake example running over the chat](/img/crush/lua-snake.png)

A program is an interactive piece of UI, built like one in
[Bubble Tea](https://github.com/charmbracelet/bubbletea): `update` changes the
state when something happens, and `view` returns
[what to show](/plugins/lua/drawing).

```lua
crush.command("count", function()
  local count = crush.ui.run {
    title = "Count",
    count = 0,
    help = { { "↑", "more" }, { "enter", "done" } },
    update = function(self, msg)
      if msg.key == "up" then self.count = self.count + 1 end
      if msg.key == "enter" then self:quit(self.count) end
    end,
    view = function(self) return "Count: " .. self.count end,
  }
  if count then crush.notify("You got to " .. count) end
end)
```

The table is your state, and becomes `self`. `crush.ui.run` waits until the
program is over and returns what it quit with, or `nil` if the user closed it.
`crush.ui.open` returns the table at once instead.

| Field | |
| --- | --- |
| `view(self, w, h)` | Returns what to show |
| `update(self, msg)` | Handles a message |
| `init(self)` | Runs once, before the program is drawn or gets a message. If something takes longer, do it in `crush.spawn` and show that you're waiting |
| `where` | `"overlay"` (the default), `"editor"` for the place of the input, or `"full"` for the whole screen |
| `title`, `help`, `border` | The frame. `help` is a list like the one above, and `border = false` leaves out the lines |
| `width`, `height` | In cells, or like `"80%"`. The default is 60 cells, and as tall as what the program shows |
| `anchor` | Where an overlay sits, such as `"right"` or `"top_left"` |
| `tick` | Seconds between ticks |
| `escape` | `true` if the program wants the escape key instead of closing on it |
| `releases` | `true` to hear of keys being let go, in terminals that report it |

You can assign all of them but `where` while the program runs, such as
`self.title = "Game over"`.

Every program has three methods: `self:quit(...)` closes it with results,
`self:send(msg)` puts a message in line for `update`, and `:wait()` waits for
its end after `crush.ui.open`. Fields of your own can't have these names.

In the place of the input, a program has no title or frame. Crush's own
shortcuts come first there, so keys such as `tab` and `ctrl+l` never reach it.

## Messages

| `msg.type` | Fields |
| --- | --- |
| `"key"` | `key` such as `"ctrl+a"`, `text` that it types, `action`: `"press"`, `"repeat"` or, with `releases`, `"release"` |
| `"paste"` | `text` |
| `"mouse"` | `x` and `y` from 1, `button` such as `"left"` if there is one, `action`: `"press"`, `"release"`, `"drag"`, `"move"`, `"wheel_up"`, `"wheel_down"`, `"wheel_left"` or `"wheel_right"` |
| `"tick"` | |
| `"resize"` | `width`, `height`. Comes first of all |
| `"focus"` | `focused` |

Keys and the mouse also have `ctrl`, `alt`, `shift`, `meta` and `super`, which
are `true` while those are held.

`update` may call things that wait, such as `crush.sh`. The program is still
drawn meanwhile and gets its messages. `ctrl+c` always closes a program, even one
that hangs, and pressed again within two seconds it asks whether to quit Crush.

## Text fields: `crush.ui.textinput`

```lua
local program = { title = "Hello" }

function program:init()
  self.name = crush.ui.textinput { placeholder = "Name" }
end

function program:update(msg)
  if self.name:update(msg) then return end
  if msg.key == "enter" then self:quit(self.name.value) end
end

function program:view() return { "What's your name?", self.name } end

crush.command("hello", function()
  local name = crush.ui.run(program)
  if name then crush.notify("Hello, " .. name .. "!") end
end)
```

`update` on a field returns whether it had a use for the message. The options
are `value`, `placeholder`, `prompt`, `width`, `focused`, `password`,
`multiline`, `height` and `on_submit`, a function that gets the text when the
user presses enter. You can assign all but `multiline` later. A password has a
single line.
