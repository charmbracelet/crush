---
title: How plugins run
summary: Events, waiting, timers, state, and what to know about Lua in Crush.
description: Understand when plugin code runs, how waiting calls work without callbacks, how to use events, timers and background functions, share modules, handle errors, notify the user, and publish a Lua plugin.
tags: Lua plugins, crush.on, crush.sleep, crush.spawn, crush.notify, modules
---

Everything a plugin uses hangs off one global table, `crush`. A few rules hold
for all of it:

- What you register, such as a command or a panel, comes back as a handle. Its
  `remove()` takes it away again. When a plugin is unloaded, everything it added
  goes with it.
- Functions that can fail return `nil` and a message, like Lua's own `io.open`.
- A mistake in your code, such as a misspelled option, raises an error that says
  what is wrong and what would be right.
- Times are in seconds.

On these pages, `{ id, name }` is short for a table with fields of these names,
such as `{ id = 7, name = "web" }`.

## When code runs

Your file runs once while Crush starts. Use it to register things. Crush isn't up
yet at that point, so do the rest when the `start` event comes:

```lua
crush.on("start", function()
  crush.notify("Ready.")
end)
```

Commands such as `crush models` and `crush login` run your file too, to see which
providers it adds, but your plugin doesn't start there.

`crush.on` takes the name of an event, or a list of names. A few events are about
something with a name, such as a tool. Add it to hear only of that one, and use
`*` for several:

```lua
crush.on("pre_tool_use:mcp__github__*", function(ev) ... end)
```

The function gets the event as a table. All events are listed in
[Events and the agent](/plugins/lua/agent). `stop` comes before a plugin is
unloaded. That's the place to clean up, and it has two seconds for it.

Plugins can talk to each other with events of their own. Their names have a dot:

```lua
local ev = crush.emit("deploys.finished", { name = "web" })
```

`crush.emit` returns the event the way the handlers left it.

## Waiting

A function that takes time simply takes time. There are no callbacks:

```lua
crush.command("deploy", function()
  local result = crush.sh("make deploy") -- a minute, maybe
  if not result.ok then return crush.notify(result.stderr, "error") end
  crush.sleep(5)
  crush.notify("The site is live.")
end)
```

Only this function waits. The rest of your plugin and all of Crush go on, so other
handlers may run in the meantime and change your variables. Between two calls
that wait, nothing else of your plugin runs.

| Function | |
| --- | --- |
| `crush.sleep(seconds)` | Waits |
| `crush.spawn(fn)` | Runs `fn` alongside. `stop()` on what it returns ends `fn` wherever it is waiting, and closes a dialog it waits for |
| `crush.after(seconds, fn)` | Runs `fn` later |
| `crush.every(seconds, fn)` | Runs `fn` again and again, the first time after that many seconds. If it takes longer than that, runs are skipped |

Code that computes for ten seconds without waiting for anything is taken for an
endless loop and stopped. Your file as a whole has 30 seconds, and a
[view](/plugins/lua/drawing) has two.

## Remembering things

Variables of your plugin last until it is unloaded, and it is loaded again on
every reload. For what should stay, there are
[tables that are kept on disk](/plugins/lua/library#tables-that-are-kept-crushstore).

## Telling the user

```lua
crush.notify("Deployed.", "success")
crush.notify("Your turn.", { desktop = true })
```

A message is a single line, and a new one takes the place of the last. The
levels are `"info"`, `"success"`, `"warn"` and `"error"`. In a table of options,
`level` is one of them, `seconds` is how long to show the message, and
`desktop = true` also sends a desktop notification if Crush isn't in front.

`crush.log.debug`, `info`, `warn` and `error` write to Crush's log, and `print`
is the same as `crush.log.info`. In `crush run`, the messages of `crush.notify`
go there too.

## Several files

`require("api")` loads `lua/api.lua` next to your plugin, or `api.lua` in the same
folder. In a folder that Crush loads plugins from, keep modules in `lua/`.
Otherwise Crush takes them for plugins.

## Where am I?

| | |
| --- | --- |
| `crush.version` | Crush's version |
| `crush.cwd` | The folder of the project |
| `crush.interactive` | `false` if nobody is looking, as in `crush run`. Questions are answered with `nil` then, and what only draws does nothing |
| `crush.plugin` | Your plugin: `{ name, file, dir }` |

If you connect to a [Crush server](/server), plugins run there. Their tools,
models and most events work, and you see what they say with `crush.notify`. But
they can't change anything else on your screen or ask you anything, and they don't
hear of what only happens on your side, such as `shell` and `pre_session_change`.

## Which Lua is this?

It's Lua 5.1 with the usual library, plus `goto`. A few things are different:

- `os.execute`, `io.popen` and `os.exit` raise an error. Use `crush.sh` and
  `crush.quit`.
- `os.clock()` counts real seconds, so it's good for timing things.
- `list[#list + 1] = crush.sh(...).stdout` can lose items, since Lua looks at the
  length before it waits. Use `table.insert`, or put the result in a variable
  first.
- `for line in crush.sh("ls").stdout:gmatch("[^\n]+") do` raises an error. In
  the head of a `for` loop, you can't call a method on what comes from another
  call. Write `string.gmatch(crush.sh("ls").stdout, "[^\n]+")`, or put the text
  in a variable first.
- `gmatch` only works in the head of a `for` loop. You can't call what it
  returns.
- Numbers print with all their digits: `0.1 + 0.2` is `0.30000000000000004`. Use
  `string.format` for money and percentages.
- A coroutine can't yield out of a function that `pcall` runs.
- Patterns have no `%f`. Using it is an error.
- Asking for something that isn't there, such as `crush.nope`, is an error. If
  your plugin should also run in an older Crush, ask with
  `rawget(crush, "nope")`.

## Publishing a plugin

Put the file at the root of a GitHub repository, and others can install it with
`crush plugin install you/your-repo`. Every `.lua` and `.sh` file there is a
plugin. If there is an `init.lua`, all the Lua files together are one, with the
name of the repository. Modules go into `lua/`. The rest of the repository isn't
installed, so it can have a README, tests and pictures.

To check your plugin in CI, run `crush plugin check .`.
