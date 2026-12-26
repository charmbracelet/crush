---
title: Lua plugins
summary: Change almost anything about Crush with a small Lua file, from tools and commands to the screen itself.
description: Write your first Lua plugin, learn what plugins can do and where they live, try them out with --plugin and crush plugin check, reload them without a restart, and see how Crush handles errors.
tags: Lua, Lua plugins, extensions, custom UI, crush plugin check
---

A Lua plugin is a small file that changes how Crush works. It can give the
agent tools, step in when the agent does something, add commands and keys, ask
you questions, draw on the screen, and change Crush's own look, models and
settings.

Here is a whole one. Save it as `~/.config/crush/plugins/hello.lua`:

```lua
crush.command("hello", {
  description = "Say hello",
  run = function()
    local name = crush.ui.input("What's your name?")
    if name then crush.notify("Hello, " .. name .. "!") end
  end,
})
```

Start Crush, type `/hello`, and press enter.

You don't have to write plugins yourself, either. Crush knows how they work, so
ask it: "Write me a plugin that runs the tests whenever you're done."

## What plugins can do

| | |
| --- | --- |
| [Events and the agent](/plugins/lua/agent) | Allow, block or change what the agent does. Send prompts, switch models and modes, work with sessions |
| [Tools](/plugins/lua/tools) | Give the agent new tools, or change those it has |
| [Commands, keys and questions](/plugins/lua/interface) | Add commands and shortcuts, and ask the user things |
| [Drawing](/plugins/lua/drawing) | Tables, boxes, charts, Markdown, diffs, pictures |
| [The screen](/plugins/lua/screen) | Put panels around the chat, change how messages and tool calls look, extend the input, add themes |
| [Programs](/plugins/lua/programs) | Interactive UI of your own, from a file browser to a game |
| [Models](/plugins/lua/models) | Ask a model, add a provider, choose a model for each request |
| [Library and settings](/plugins/lua/library) | Commands, files, HTTP, JSON, tables that are kept on disk, and Crush's own configuration |

Read [How plugins run](/plugins/lua/basics) first. It's short. The
[examples](/plugins/lua/examples) are complete plugins to start from.

## Where plugins live

Crush looks in `~/.config/crush/plugins/`, and in `.crush/plugins/` for plugins
that belong to a project. A plugin is a file there, or a folder with an
`init.lua`:

```
~/.config/crush/plugins/
├── hello.lua
└── deploys/
    ├── init.lua
    └── lua/
        └── api.lua
```

Its name is that of the file or folder: `hello` and `deploys`. If a project has a
plugin with the same name as one of yours, the project's is used.

[Installing plugins from GitHub](/plugins#installing-plugins-from-github) works
for Lua plugins too. A repository with an `init.lua` is one plugin, with the
name of the repository.

## While you write one

- `crush --plugin ./hello.lua` loads a plugin for one run, from wherever it is.
  Add `--clean` to run it without any others, and without your configuration.
- Open **Plugins** in the commands (`ctrl+p`) and press `r` to load all plugins
  again. You don't have to restart Crush, and the session goes on.
- The same dialog shows what each plugin adds, and why one didn't load. There
  you can turn plugins off, too.
- `crush plugin check ./hello.lua` says in the terminal whether a plugin loads, and
  whether something is wrong with its tools or with what it sets in Crush's
  configuration. It then exits with 1, which is handy in CI.
- `print()` writes to Crush's log. Follow it with `crush logs -f`.

## When something goes wrong

A plugin with a mistake in it doesn't keep Crush from starting. Crush leaves it
out and tells you where the mistake is:

```
Plugin hello did not load, see Plugins in the palette:
hello.lua:3: there is no crush.notfy (did you mean "notify"?)
```

You find it in the Plugins dialog as well, next to what the other plugins add:

![The Plugins dialog with seven plugins, one of which did not load](/img/crush/lua-plugins.png)

If a function of a plugin fails later on, Crush shows the error and carries on.
Only a tool call or a `!` command that the function was to decide about is
[blocked](/plugins/lua/agent#blocking-and-allowing). Code that hangs is stopped. If
that isn't possible, Crush loads the plugin again, and turns it off if it hangs once
more.

<callout type="warn">
A Lua plugin runs with your permissions. Like any other program, it can read and
change your files and use the network. Read a plugin before you install it. The
plugins in `.crush/plugins/` run as soon as you start Crush there, also in a
repository that you have just cloned.
</callout>
