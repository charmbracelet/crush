---
title: Examples
summary: Complete Lua plugins to read, copy and change.
description: Ready-made Lua plugins for guarding files and pushes, project memory, commits, issue completion, dashboards, compact tool calls, model routing, vim keys, themes, a file browser and a game.
tags: Lua plugins, examples, guard, memory, commit, vim mode, dashboard, snake
---

These plugins are short, and each is about one thing. Copy one into
`~/.config/crush/plugins/`, or try it first with `crush --plugin ./snake.lua`.

| Plugin | What it does | Shows how to |
| --- | --- | --- |
| [guard.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/guard.lua) | Keeps the agent away from secrets, and has you confirm each push | Block and allow tool calls, ask questions, have settings |
| [memory.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/memory.lua) | Gives the agent a memory for each project | Add a tool, change the system prompt, keep data |
| [commit.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/commit.lua) | Writes the message for what is staged, and commits | Ask a model, run commands, add a card to the chat |
| [issues.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/issues.lua) | Completes `#` with your open issues, and links them in replies | Extend the input, rewrite messages |
| [dashboard.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/dashboard.lua) | Runs your tests after each turn that changed a file, and shows them next to the chat | Add panels, react to the agent |
| [compact.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/compact.lua) | Shows each tool call in one line | Draw tool calls |
| [router.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/router.lua) | Sends easy requests to one model and hard ones to another | Route requests |
| [vim.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/vim.lua) | Vim keys for the input | Handle keys, change the prompt and the cursor |
| [harbor.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/harbor.lua) | A theme with a start screen and an animation to match | Change how Crush looks |
| [files.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/files.lua) | A file browser with a preview | Write a program with a text field |
| [snake.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/snake.lua) | A game, for the long builds | Write a program with ticks |
| [gallery.lua](https://github.com/charmbracelet/crush/blob/main/internal/skills/builtin/crush-plugins/examples/gallery.lua) | Every element that a view can have | Draw |

Crush has these built in, too. Ask it to write a plugin, and it looks at them
first.

![The harbor example: a blue theme, and a boat on the start screen](/img/crush/lua-harbor.png)

![The files example: a list of files on the left, and the chosen one on the right](/img/crush/lua-files.png)

## Small ones

A desktop notification when the agent is done:

```lua
crush.on("turn_end", function(ev)
  if ev.reason == "done" then crush.notify("Crush is done.", { desktop = true }) end
end)
```

Formatting after each edit:

```lua
crush.on({ "post_tool_use:edit", "post_tool_use:write" }, function(ev)
  local file = ev.input.file_path or ""
  if file:match("%.go$") then crush.sh('gofumpt -w "$file"', { env = { file = file } }) end
end)
```

A note with every prompt:

```lua
crush.on("prompt", function(ev)
  ev:note("Today is " .. os.date("%A, %B %d") .. ".")
end)
```

The weather in the status line:

```lua
local weather

local function update()
  local res = crush.http("https://wttr.in/?format=%c%t")
  weather = res and res.ok and res.body or nil
end

crush.on("start", update)
crush.every(600, update)
crush.ui.panel("status", { align = "right", view = function() return weather end })
```
