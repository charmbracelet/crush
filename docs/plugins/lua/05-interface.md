---
title: Commands, keys and questions
summary: Add commands and shortcuts to Crush, and ask the user things in dialogs.
description: Reference for crush.command with arguments and completion, crush.key and crush.keys for shortcuts and rebinding, and the dialogs crush.ui.confirm, choose, input, write, form, spin and pager.
tags: Lua plugins, crush.command, crush.key, crush.keys, dialogs, crush.ui.form
---

## Commands: `crush.command`

```lua
crush.command("deploy", {
  description = "Deploy the current branch",
  key = "ctrl+x d",
  args = { { name = "environment", required = true, choices = { "staging", "production" } } },
  run = function(args)
    crush.notify("Deploying to " .. args.environment)
  end,
})
```

The command is in the palette (`ctrl+p`), and typing `/deploy staging` into the
input runs it too. If all you need is a function,
`crush.command("hello", function(args) ... end)` will do.

| Field | |
| --- | --- |
| `description` | Shown in the palette, and searched |
| `run` | Gets the arguments by name, and everything typed after the name as `args.text` |
| `args` | A list of `{ name, description, required, choices }`, or just the name of a single required one |
| `key` | A shortcut |
| `when` | A function that says whether the command is available right now. Like a [view](/plugins/lua/drawing), it can't wait |

Crush asks for required arguments that are missing. If the user gives none at
all, it asks for the optional ones too. To avoid that, leave out `args` and read
`args.text`.

`choices` are the only values that an argument can have. As a function, which
gets what is typed so far and returns a list, they are just suggestions. Each
word that the user types goes to the next argument, and the last one gets the
rest. Quotes keep words together.

`crush.commands()` lists the commands of all plugins that are available right
now.

## Keys: `crush.key` and `crush.keys`

`crush.key(key, fn)` runs a function when a key is pressed. Instead of the
function, you can give a table with `description`, `when` and `run`. Keys are
written like `"ctrl+shift+d"`, `"alt+x"` or `"f5"`, and `"ctrl+x d"` means one
after the other. The first can't be a plain character, or nobody could type that
anymore.

`crush.keys` has Crush's own actions. Assign a key, a list of keys, or `false`
to unbind one. `nil` takes your change back:

```lua
crush.keys.commands = "ctrl+k"
crush.keys.toggle_yolo = false
```

| Where | Actions |
| --- | --- |
| Everywhere | `cancel`, `change_focus`, `commands`, `help`, `models`, `modes`, `new_session`, `next_mode`, `quit`, `scroll_to_latest`, `sessions`, `suspend`, `toggle_details`, `toggle_sidebar`, `toggle_tasks`, `toggle_yolo` |
| Input | `send`, `newline`, `previous_prompt`, `next_prompt`, `open_editor`, `add_image`, `paste_image`, `paste_text`, `select_all`, `copy_selection`, `cut_selection`, `commands_in_empty_editor` (the `/`) |
| Attachments | `select_attachments`, `previous_attachment`, `next_attachment`, `open_attachment`, `remove_attachment`, `delete_attachment`, `delete_all_attachments` |
| Chat | `previous_message`, `next_message`, `copy_message`, `expand`, `scroll_up`, `scroll_down`, `scroll_left`, `scroll_right`, `page_up`, `page_down`, `half_page_up`, `half_page_down`, `scroll_to_top`, `scroll_to_bottom`, `focus_chat`, `focus_sidebar`, `previous_tasks`, `next_tasks` |

`crush.keys()` returns all of them with their current keys, once Crush is up.
`ctrl+c` and `esc` always keep their meaning, and there is always a key that
sends the prompt, so a plugin can't lock you out. That key is `enter`, unless
you give `crush.keys.send` another one. `enter` starts a new line then, unless
your terminal can't report the other key, as many can't report `ctrl+enter`.

## Questions

These functions open a dialog and wait for the answer. Only your function waits.
The answer is `nil` if the user closes the dialog, and right away if there is no
UI, as in `crush run`.

```lua
local ui = crush.ui

crush.command("deploy", function()
  local env = ui.choose("Deploy where?", { "staging", "production" })
  if env and ui.confirm("Deploy to " .. env .. "?", { danger = true }) then
    ui.spin("Deploying", function() return crush.sh("make deploy") end)
  end
end)
```

![A form with fields for a version, a channel, notes and a yes or no](/img/crush/lua-form.png)

| Function | Returns |
| --- | --- |
| `confirm(question, options)` | `true` or `false` |
| `choose(title, items, options)` | The item and its index. With `multiple`, a list of items |
| `input(title, options)` | A line of text |
| `write(title, options)` | A text of several lines |
| `form(title, fields, options)` | A table with the value of each field by its name |
| `spin(title, fn)` | What `fn` returns. The user sees a spinner meanwhile. If they cancel, `nil` and `"canceled"` |
| `pager(title, content)` | Nothing. Shows something long, which can be any [view](/plugins/lua/drawing) |

An item of `choose` is a string, or a table with a `label`, maybe a `detail`,
and whatever else you want back. Lists of eight items or more get a filter. If
the list is empty, the answer is `nil` right away.

| Option | For | |
| --- | --- | --- |
| `detail` | all questions | More text below the title |
| `timeout` | all questions | Seconds until the dialog answers by itself: `confirm` with its default, the others with `nil`. The second result is `"timeout"` then. Touching the dialog stops the clock |
| `yes`, `no` | `confirm` | What the buttons say |
| `default` | `confirm` | `false` to start on No |
| `danger` | `confirm` | `true` for what can't be undone. Starts on No too, unless `default` is `true` |
| `multiple` | `choose` | `true` to let the user pick several |
| `selected` | `choose` | What is picked at first: an index, a label, or a list of those |
| `placeholder` | `choose`, `input`, `write` | Shown while the field is empty |
| `value` | `input`, `write` | The text to start with |
| `password` | `input` | `true` to hide what is typed |
| `validate` | `input`, `write` | A function that gets the text and returns what is wrong with it, or `nil`, but not `false` |

A field of a form has a `name` and maybe a `label`, `required` and a `kind`:
`"input"` (the default), `"write"`, `"confirm"`, or `"choose"` with its `items`.
The options of its kind go in the same table, and `value` is what any field
starts with.

```lua
crush.command("release", function()
  local release = crush.ui.form("Release", {
    { name = "version", required = true, placeholder = "v1.2.0" },
    { name = "env", kind = "choose", items = { "staging", "production" } },
    { name = "tell", kind = "confirm", label = "Tell the team" },
  })
  if release then crush.notify(release.version .. " goes to " .. release.env) end
end)
```

To take a question back, ask it in a `crush.spawn` and call `stop()` on that:

```lua
local question = crush.spawn(function()
  if crush.ui.confirm("Stop the deploy?") then cancel_deploy() end
end)
wait_for_deploy()
question.stop() -- too late to stop it
```

For more than questions, write a [program](/plugins/lua/programs).

## Crush itself

| Function | |
| --- | --- |
| `crush.reload()` | Loads all plugins again. The function that calls it ends there |
| `crush.quit()` | Ends Crush |
| `crush.ui.title(text)` | Sets the title of the terminal window. `nil` gives it back |
