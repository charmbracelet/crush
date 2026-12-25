---
title: Library and settings
summary: Run commands, read files, talk to web services, keep data, and read or change Crush's configuration.
description: Reference for crush.sh, crush.fs, crush.http, crush.json, crush.store, the clipboard and the browser, for the settings of a plugin with crush.settings, and for crush.config.
tags: Lua plugins, crush.sh, crush.fs, crush.http, crush.store, crush.settings, crush.config
---

## Commands: `crush.sh`

```lua
local result = crush.sh("git status --short")
if result.ok then crush.notify(result.stdout) end
```

Runs a command in Crush's built-in shell, which is the same on every system,
Windows included. It waits for the command, and only your handler does: the
rest of the plugin and all of Crush carry on.

You get a table with `ok`, `code`, `stdout` and `stderr`. Newlines at the end of
the output are cut off, as with `$(...)`. If there is more than 1 MiB of it, the
middle is left out.

| Option | |
| --- | --- |
| `cwd` | Where to run it. The default is the project |
| `env` | Extra environment variables. Pass values this way instead of pasting them into the command, and you never have to quote them |
| `stdin` | Text for the command's input |
| `timeout` | Seconds until the command is stopped. `code` is 124 then. The default is no limit |
| `on_output` | A function that gets the output while it comes in |

```lua
crush.sh('git commit -m "$message"', { env = { message = text } })
```

For a program that needs a terminal, such as an editor, call the agent's tool
`terminal`. It asks the user, opens in the chat, and returns when they are done,
or after five minutes. Like
[every tool](/plugins/lua/tools#all-tools-crushtools), it needs an open session:

```lua
crush.command("notes", function()
  local text, err = crush.tools.call("terminal", {
    action = "start", command = "vim notes.md", description = "Edit the notes",
  })
  if not text then crush.notify(err, "warn") end
end)
```

## Files: `crush.fs`

Paths are relative to the project, and `~` is your home folder. Functions that
can fail return `nil` and a message.

| Function | |
| --- | --- |
| `read(path)` | The content of a file, which can have up to 64 MiB |
| `write(path, text)` | Writes a file, and creates the folders on the way |
| `append(path, text)` | Adds to the end of a file |
| `exists(path)` | Whether something is there |
| `stat(path)` | `{ size, modified, dir, mode }`. `modified` is in Unix seconds and `mode` is a string such as `"644"` |
| `list(dir)` | A sorted list of `{ name, dir }` |
| `glob(pattern)` | Matching files, not folders, sorted. `**` goes through folders. Ignored files are left out, unless the pattern starts in an ignored folder |
| `mkdir(path)` | Creates a folder and those on the way |
| `remove(path)` | Removes a file or an empty folder. `{ recursive = true }` removes everything in it too |
| `watch(path, fn)` | Calls `fn(path)` when a file changes, or anything in a folder. Returns a handle |

A watch looks twice a second, and less often in big folders. In a folder, it
leaves out ignored files. Your function gets the path of what changed, or the
folder they share if several files did.

## HTTP: `crush.http`

```lua
local function search(words)
  local res, err = crush.http("https://api.example.com/search", {
    query = { q = words },
    headers = { authorization = "Bearer " .. os.getenv("EXAMPLE_API_KEY") },
  })
  if not res then return nil, err end
  return res.json().hits
end
```

The response has `ok`, `status`, `headers` (by their names in lower case),
`body` and `json()`, which decodes the body. A status such as 404 is a response
with `ok = false`. Only a request that got no response at all returns `nil` and
a message.

| Option | |
| --- | --- |
| `method` | `GET` by default, or `POST` if there is something to send |
| `query` | Values for the address. They are escaped for you |
| `headers` | Extra headers |
| `body` | Text to send |
| `json` | A value to send as JSON, instead of `body` |
| `timeout` | Seconds. The default is 30. With `on_body`, it starts over with everything that arrives |
| `on_body` | A function that gets the body bit by bit while it comes in. `body` is empty then. If the status says that something went wrong, the function isn't called, and `body` says what |

## JSON: `crush.json`

| Function | |
| --- | --- |
| `encode(value, { pretty })` | JSON as text |
| `decode(text)` | The value, or `nil` and what is wrong |
| `null` | What a JSON `null` is decoded to, and encodes as. It counts as true, so compare with `== crush.json.null` |
| `array(t)` | Marks a table as a list, so that an empty one is `[]` instead of `{}` |

## Tables that are kept: `crush.store`

```lua
local store = crush.store()
store.launches = (store.launches or 0) + 1
```

`crush.store()` returns an ordinary table that is still there the next time
Crush starts. Change it however you like, nested tables included. It is saved a
moment after your code ran, and when Crush exits.

`crush.store("project")` belongs to the project, and `crush.store("session")` to
the [current session](/plugins/lua/agent#the-current-session). Call that one
whenever you need it instead of keeping the table in a variable, as the user may
go to another session. Functions can't be kept.

If two Crush windows change the same key, the last one to save wins. A window
doesn't see what the other one changed until it starts again. The same goes for a
tool or handler that is still running when your plugin is loaded again: the new
copy of the plugin doesn't see what the old one saves after that.

## Clipboard and browser

`crush.clipboard.read()` returns the text in your clipboard, and
`crush.clipboard.write(text)` replaces it, over SSH too. `crush.browse(url)`
opens a web page.

## Settings of your plugin: `crush.settings`

```lua
local s = crush.settings { greeting = "Hello", paths = { ".env" }, loud = false }
```

Returns what the user set for your plugin, and your defaults for the rest. A
default also says which type the setting has. If the user got that wrong, the
plugin doesn't load, and the message names the setting. A setting that your
plugin doesn't have is only mentioned in the log.

Users have three ways to set them:

<code-group>

```bash title="crushrc"
plugin set hello greeting "Yo"
plugin set hello paths .env,secrets
plugin disable clock
```

```json title="crush.json"
{
  "plugins": {
    "hello": { "settings": { "greeting": "Yo", "paths": [".env", "secrets"] } },
    "clock": { "disabled": true }
  }
}
```

```bash title="for one run"
crush --set hello.greeting=Yo
```

</code-group>

## Crush's configuration: `crush.config`

This is the whole configuration, with the names of `crush.json`:

```lua
crush.config.options.tui.compact_mode = true
crush.config.mcp.docs = { type = "http", url = "https://docs.example.com/mcp" }
crush.config.permissions.allowed_tools = { "view", "grep" }
```

A change takes effect at once and lasts until your plugin unloads. If the user
changes the same thing in Crush later, their choice counts, also when the plugins
are loaded again. The next time Crush starts, it's your plugin's turn again.

- A table is merged with the user's, and replaces what your plugin had set there
  before.
- A list replaces the user's, except for those that keep something from running.
  Yours is added to `options.disabled_tools` and that of an MCP server, to
  `permissions.blocked_commands` and to the hooks of an event.
- `nil` takes back what plugins set.

Assigning to a misspelled name, or a value of the wrong type, raises an error
that says what would be right.

- To go through a section, call it. `crush.config.mcp()` returns a plain copy.
- Reading what isn't set returns `nil`. But a section, such as
  `crush.config.mcp.docs`, is always there, even if it's empty. To find out, ask
  for `crush.config.mcp().docs`.
- `local` is a reserved word in Lua, so write `crush.config.providers["local"]`.
- `options.data_directory` is in use by the time plugins load and can't be
  changed.

`crush.save_config("options.tui.compact_mode", true)` also writes the change to
the user's configuration, where it stays. It returns `true`, or `nil` and a
message.
