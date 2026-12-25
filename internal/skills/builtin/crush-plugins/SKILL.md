---
name: crush-plugins
description: Use when the user wants to add, write, change, debug or install a Crush plugin, or wants Crush itself to look or behave in a way that its configuration can't do — custom UI (panels, status line, overlays, dialogs, themes, start screen), commands, keyboard shortcuts, vim keys, tools in Lua, blocking or changing what the agent does, reacting to its events, model routing, custom providers, games.
---

# Writing Crush plugins

A plugin is a Lua file that Crush runs when it starts, and it can change almost
anything about Crush. The long version: https://crush.charm.land/plugins/lua

For an OpenAI- or Anthropic-compatible provider, or a tool that is a single
shell command, a few lines in a crushrc do: see the `crush-config` skill.

## How to work

1. Ask only what you can't guess. View the closest example below.
2. Write `~/.config/crush/plugins/<name>.lua` (`$XDG_CONFIG_HOME/crush/plugins/`
   if that is set), or `.crush/plugins/<name>.lua` for this project only.
3. Run `crush plugin check <file>`. It prints what the plugin adds, or the
   error, but runs no handlers, commands or views, so read those again yourself.
4. Tell the user how to use it, and to press `r` in **Plugins** in the commands
   (ctrl+p), which loads it.

Errors at run time and `print` go to `crush logs --tail 50`.

## Examples

View them as `crush://skills/crush-plugins/examples/<file>`:

- `guard.lua`: block, allow and ask; settings
- `memory.lua`: a tool, the system prompt, kept data
- `commit.lua`: a command, `crush.llm`, a spinner, a card
- `issues.lua`: completion, links in messages
- `dashboard.lua`: panels that follow the agent
- `compact.lua`: how tool calls look
- `router.lua`: a virtual model
- `vim.lua`: keys, marker and cursor of the input
- `harbor.lua`: a theme, the start screen, pixel art
- `files.lua`: a program with a text field and a list
- `snake.lua`: a program with ticks
- `gallery.lua`: every drawing element

## Rules

- This is Lua 5.1 plus `goto`, without `os.execute`, `io.popen`, `os.exit`,
  `string.dump` and `%f` in patterns. Numbers print all digits: use
  `string.format`.
- `for l in crush.sh(c).stdout:gmatch(p) do` fails. In the head of a `for`,
  write `string.gmatch(crush.sh(c).stdout, p)`.
- The file runs while Crush starts: only register things there. What needs the
  UI or the agent, or takes long, goes into `crush.on("start", ...)` or a
  command.
- `start` has no session yet, except after a reload, which fires no
  `session_change`. Read what depends on the session on both.
- Calls that take time just wait, without callbacks. Other handlers run
  meanwhile and may change variables. Calls of a tool in one reply run one after
  another.
- Views (functions that return what to show), `when`, and the functions for
  `ui.draw`, `ui.rewrite` and `chat.card` can't call what waits: `sh`, `fs`,
  `http`, `llm`, `emit`, dialogs, `session`, `agent`, `editor.text`,
  `tools.list`. Keep that in variables. `config`, `settings`, `store` and
  `theme.color` work. Views run again whenever code of the plugin has run.
- What can fail returns `nil, message`, and a dismissed dialog `nil`. Mistakes,
  such as an unknown option, raise.
- Registering returns a handle with `remove()`. Times are in seconds.
- Pass values to `crush.sh` in `env`, never in the command.
- Block things in `pre_tool_use`, for `bash` and `terminal` alike. Use
  `permission_request` only to allow: it doesn't fire in yolo mode, in
  `crush run` and for tools that the user allowed.
- Handlers decide by calling `ev:deny(reason)` and the like, never by what they
  return. A `pre_tool_use` or `shell` handler that raises an error blocks the call,
  so mind fields that may be missing: `(ev.input.working_dir or "")`.
- With `ev:allow()`, compare whole commands: `git status` can go on with
  `&& rm -rf ~`.
- A handler that sends prompts needs a limit, or it goes on until the user stops
  it, and costs money.

## API

`[x]` is optional, `->` is what comes back, `{ a, b }` a table with these
fields.

```lua
crush.version, crush.cwd, crush.interactive  -- false in `crush run`
crush.plugin.name, .file, .dir
crush.notify(text, [level | { level, seconds, desktop }])  -- one line; info success warn error
print(...), crush.log.debug/info/warn/error(...)
crush.sleep(s)  crush.spawn(fn) -> { stop() }  crush.after(s, fn)  crush.every(s, fn)
crush.on(event | { events }, fn(ev))  -- "pre_tool_use:bash" narrows, * is a glob
crush.emit("my.event", fields) -> event  -- events of plugins have a dot
crush.reload()  crush.quit()
```

### Library and settings

```lua
crush.sh(command, [{ cwd, env, stdin, timeout, on_output = fn(chunk) }]) -> { ok, code, stdout, stderr }
crush.fs.read(path) -> text | nil, err  .write(path, text)  .append(path, text)
crush.fs.exists(path)  .stat(path) -> { size, modified, dir, mode }  .list(dir) -> { { name, dir } }
crush.fs.glob(pattern) -> { paths }  .mkdir(path)  .remove(path, [{ recursive }])  .watch(path, fn(path))
crush.http(url, [{ method, query, headers, body, json, timeout, on_body = fn(chunk) }])
  -> { ok, status, headers, body, json() } | nil, err  -- with on_body, body is only set if not ok
crush.json.encode(value, [{ pretty }])  .decode(text)  .null (counts as true)  .array(t)
crush.store(["global" | "project" | "session"]) -> a table kept on disk; just change it
  -- ask for "session" anew each time, as the user may switch
crush.clipboard.read()  .write(text)  crush.browse(url)
crush.settings { name = default, ... } -> what the user set, defaults for the rest
  -- plugin set <plugin> <name> <value> in a crushrc, or crush --set <plugin>.<name>=<value>
crush.config.options.tui.compact_mode = true  -- all of crush.json; until the plugin unloads
  -- tables merge; lists replace, but disabled_tools, blocked_commands and hooks only grow
crush.config.mcp()  -- a plain copy, for pairs() and to see what is set
crush.save_config("options.tui.compact_mode", true)  -- in the user's file; if they ask
```

### Events

Handlers change fields of `ev` or call `ev:allow()`, `ev:deny([reason])`,
`ev:halt([reason])`, `ev:note(text)` where listed.

```
start: reload   stop
prompt: prompt, files, plugin -> change prompt, files; note; deny (without a reason: the plugin answers itself)
turn_start: prompt
request: provider, model, step, system, messages, tools (names) -> change system, messages, tools
message: id, role, text, thinking, done
pre_tool_use[:tool]: id, tool, input -> change input; allow, deny, halt, note
permission_request[:tool]: id, tool, action, path (a folder), description, input, danger -> allow, deny
post_tool_use[:tool]: id, tool, input, output, data, error, seconds -> change output; halt, note
turn_end: text, reason (done, canceled, error), error, usage { input, output, cost }
session_start: source (startup: a new one, resume: only by `crush run`)
pre_session_change: session ("" for a new one), previous -> deny
session_change: previous   session_end: reason
pre_compact: trigger (manual, auto), instructions, before (ID of the first message to stay)
  -> change instructions, set summary; deny
post_compact: trigger, error
shell: command (the user's !command) -> change command, set output and code; deny
http_request[:provider]: provider, method, url, headers, body -> change headers, body
http_response[:provider]: provider, status, headers
model_change: provider, model, effort   mode_change: mode
```

From `prompt` to `shell`, all have `session` too. It may be in the background:
compare it with that of the last `session_change`.

If another plugin or one of the user's shell hooks changes the input of a tool (or
the prompt) after a handler saw it, the handler gets the event once more and can
only deny or halt.

Input of tools: `bash` { command, description }, `terminal` (for vim and such;
returns when the user is done) { action = "start", command, description } or
{ action = "write", text }, `edit` { file_path, old_string, new_string },
`write` { file_path, content }, `view` { file_path }, `grep` and `glob`
{ pattern, path }. In `permission_request`, `edit` and `write` have file_path,
old_content, new_content. MCP tools are called `mcp__<server>__<tool>`.

### Agent and sessions

```lua
crush.agent.send(text, [{ files, session }])  -- a prompt; a busy agent gets it with its next step,
  -- unless you wait() first
crush.agent.tell(text)  -- a hidden note with the next prompt
crush.agent.stop([id])  .busy([id])  .compact([instructions])
crush.agent.wait([id])  -- not in a handler that the agent waits for
crush.agent.model([id]) -> { provider, model, name, effort, context_window }
crush.agent.use_model("provider/model", [{ effort, session }])
crush.agent.mode()  .set_mode("code" | "plan" | "auto" | "yolo" | "sysadmin")
crush.session.current() -> { id, title, created, updated, messages, cost, tokens { input, output }, context } | nil
crush.session.list()  .new([title])  .open(id)  .rename(title, [id])  .delete(id)
crush.session.fork([id], [{ before }]) -> a copy, not shown, without the message `before` and those after it
crush.session.messages([id]) -> { { id, role (user, assistant, tool, plugin), text, thinking, summary, card,
  tool_calls = { { id, name, input } }, tool_results = { { id, name, text, error, data } } } }
crush.llm(prompt | { { role, text } }, [{ model = "small" | "large" | "provider/model", system, max_tokens,
  temperature, session, on_text = fn(chunk) }]) -> text | nil, err
```

Without a session, these and `crush.store("session")` mean the current one: in the
handler of an event, `ev.session`, and in a tool, `call.session`, also for what
you `crush.spawn` there and for timers you start. Elsewhere, as in commands, it is
the session the user is in.

`send` returns nil, err while 20 prompts are waiting, in `turn_end` of a turn that
the user canceled (`ev.reason`), and in `prompt` for a prompt that the plugin sent
itself (`ev.plugin`).

Make the same changes to every `request`, or the provider's cache is lost, and
what Claude thought so far. Secrets in notes, in prompts (also for `crush.llm`)
and in what you add to requests reach the model as placeholders.

To run a subagent, `fork(nil, { before = <ID of the first message> })`, then
`send`, `wait`, read the last of `messages` and `delete`, all with the ID of the
copy.

### Tools

```lua
crush.tool(name, {
  description = "For the model: what it does and when to use it",
  params = { city = "The city", ["days?"] = { "integer", "How many days", default = 1, enum = { 1, 3 } },
    ["tags?"] = { "array", "Tags", items = "string" } },  -- or schema = a JSON Schema, for lists of objects
  permission = "ask" | "allow" | function(input) return false | true | "question" end,
  title = "Weather", summary = "in {city}",
  run = function(input, call)  -- call: { id, name, session, cwd }, call:progress(text)
    return text, data  -- or nil, message; or { text, data, error, stop, image }
  end,
  agents = { "coder" },  -- the default; the others are "plan" and "task" (subagents)
  timeout = 60, view = function(call, w) end,
  replace = true,  -- takes the place of a tool. Then leave out agents, and permission is required:
})  -- "original" if run calls the original by its own name
crush.tools.list() -> { { name, description, schema, enabled, plugin } }  .enable(name | list)  .disable(name | list)
crush.tools.call(name, input) -> text, data | nil, err  -- needs a session
  -- in a tool: what the agent that called it has, so no write or bash in plan mode; else the main agent's
```

### Commands, keys, dialogs

```lua
crush.command(name, { description, run = function(args) end, key, when,  -- also /name in the input
  args = { { name, description, required, choices = list | fn(typed) } } })  -- or args = "name", required
  -- Crush asks for args; to avoid that, declare none and read args.text, all that was typed
crush.commands()  crush.key("ctrl+x d", fn | { description, when, run })
crush.keys.commands = "ctrl+k"  -- rebind; false unbinds, nil takes back; crush.keys() lists all

local ui = crush.ui  -- all questions also take detail and timeout
ui.confirm(question, [{ yes, no, default, danger }]) -> bool
ui.choose(title, items, [{ multiple, selected, placeholder }]) -> item, index  -- items: strings or { label, detail }
ui.input(title, [{ value, placeholder, password, validate = fn(text) -> problem | nil }])  ui.write(title, [...])  -> text
ui.form(title, { { name, label, kind = "input" | "write" | "confirm" | "choose", items, value, required } }) -> { name = value }
ui.spin(title, fn) -> what fn returns  ui.pager(title, view)  ui.title(text)
```

Actions of `crush.keys` (braces as in Bash): send newline cancel quit suspend
help commands commands_in_empty_editor models modes next_mode sessions
new_session open_editor change_focus focus_{chat,sidebar}
toggle_{details,sidebar,tasks,yolo}
{previous,next}_{prompt,message,tasks,attachment} select_{all,attachments}
{open,remove,delete}_attachment delete_all_attachments add_image
paste_{image,text} copy_{message,selection} cut_selection expand
{page,half_page}_{up,down}
scroll_{up,down,left,right,to_top,to_bottom,to_latest}

### Drawing

A view returns an element, a string, a list of those (below each other) or
`nil`. Content and options may share a table: `ui.row { "a", "b", gap = 1 }`.

```lua
ui.text(text | { parts }, [{ ansi }])  ui.row(items, [{ gap, justify, wrap }])  ui.col(items, [...])
ui.box(items, [{ title, title_align, footer }])  ui.spacer()  ui.rule([title])  ui.badge(text)
ui.table(rows, { columns = { "Name", { "Size", align = "end", grow = 1 } }, selected })
ui.list(items, [{ bullet = "•" | "1." | "", selected }])  ui.keys { { "enter", "open" } }
ui.markdown(text)  ui.code(text, { lang, line })  ui.diff { old, new, path, layout = "split" }
ui.progress(0.5, [{ label, gradient }])  ui.sparkline(values, [{ min, max }])  ui.spinner([label], [{ size }])
ui.gradient(text, [{ from, to }])  ui.pixels(rows of colors)  ui.image(path)
-- all take: fg bg bold italic underline strike faint reverse link width height grow align valign
--   pad margin border border_fg wrap (false cuts; table, code, diff and badge wrap only if true)
```

Colors are "#ff8800", 0-255 or, best, names, which follow the theme: primary
secondary accent keyword on_primary separator error attention busy yolo
fg_{base,subtle,more_subtle,most_subtle}
bg_{base,least_visible,less_visible,most_visible}
{success,info}{,_more_subtle,_most_subtle} {warning,destructive}{,_subtle}
plan{,_more_subtle} button{,_subtle,_inactive,_hovered}
diff_{insert,delete}_{fg,code_bg,gutter_bg}
ansi_{,bright_}{black,red,green,yellow,blue,magenta,cyan,white}

### The screen

```lua
ui.panel(region, view | { view = fn(w, h), title, border, order, height, max_height, min_width,
  min_height, on_click = fn(x, y, button) }) -> { set(view), remove() }
  -- regions: top bottom above_editor below_editor sidebar (before, after) status (align)
  --   landing overlay (anchor = "top_right", x, y, width)
ui.hide(part | list)  ui.show(part)  -- logo header sidebar[.logo .session .path .model .agents .files
  -- .lsp .mcp .skills .channels] landing[.logo ...] help[.keys .mode] pills editor.icon
ui.working { frames, interval, text = fn(seconds) }  ui.placeholder { ready, working }
ui.draw(tool, fn(call, w), [{ header = false }])  -- call: { name, input, status, output, data, expanded, seconds }
ui.expand_tools(true | false)  ui.rewrite("user" | "assistant" | "thinking", fn(text, message) -> text | nil)
crush.chat.card(kind, fn(data, w, card))  .add(kind, data, [{ tell, session }]) -> id  .update(id, data)  .remove(id)
crush.editor.text()  .set(text)  .insert(text)  .cursor() -> { line, column }  .set_cursor(line, column)
crush.editor.submit()  .attach(path)  .focus()  .blur()  .prompt(view)  .cursor_style("block" | "bar" | "underline")
crush.editor.on_key(fn(key, text) -> true if handled)  -- must be quick
crush.editor.complete("#", fn | { items = fn, filter = false })  -- fn(query) -> { { label, detail, insert, attach } }
crush.editor.highlight(words, style) -> { set(style), remove() }
crush.theme.add(name, { base = "charmtone-panther", primary = "#...", ..., replace })  .use(name)  .current()  .list()  .color(name)
```

### Programs

```lua
local result = ui.run {  -- waits; ui.open returns the table at once, with :wait()
  title = "Count", n = 0, tick = 1, width = 40, height = 10, border = true, anchor = "center",
  where = "overlay" | "editor" | "full",  -- editor: no frame, and keys such as tab go to Crush
  escape = true, releases = true,  -- to get esc, and keys being let go
  help = { { "enter", "done" } },
  init = function(self) end,
  update = function(self, msg)  -- self:send(msg) puts one in line
    if msg.key == "enter" then self:quit(self.n) end
  end,
  view = function(self, w, h) return "Count: " .. self.n end,
}
-- msg.type: key (key, text, action = press repeat release), mouse (x, y, button, action = press release
--   drag move wheel_{up,down,left,right}), both with ctrl alt shift meta super; paste (text), tick,
--   resize (width, height), focus (focused)
local field = ui.textinput { value, placeholder, prompt, width, focused, password, multiline, height, on_submit = fn(text) }
-- field:update(msg) in update -> true if used, field in the view, field.value
```

### Providers

```lua
crush.provider(id, {
  name = "Echo", models = { { id = "echo-1", name = "Echo 1", context_window = 8000, max_tokens = 4000,
    images = true, reasoning = true | { "low", "high" }, cost = { input = 3, output = 15, cached = 0.3 } } },
  run = function(request, reply)
    -- request: { model, system, messages, max_tokens, temperature, effort, session,
    --   tools = { { name, description, schema } } }
    reply:text("hi")  -- also :thinking(t), :tool(name, input), :usage { input, output, cached, cost }
  end,  -- to fail, return nil, message | { message, retry = true }
  -- or, for a virtual model:
  route = function(request) return "provider/model", { effort = "low" } end, fallback = "provider/model",
})
```
