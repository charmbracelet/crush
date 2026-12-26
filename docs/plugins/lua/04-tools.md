---
title: Tools
summary: Give the agent new tools written in Lua, wrap those it has, and choose which ones it gets.
description: Reference for crush.tool and crush.tools, with parameters, permissions, progress, results with data and images, replacing built-in and MCP tools, and calling tools from a plugin.
tags: Lua plugins, crush.tool, crush.tools, custom tools, permissions
---

```lua
crush.tool("weather", {
  description = "Looks up the weather in a city.",
  params = { city = "The city" },
  title = "Weather",
  summary = "in {city}",
  run = function(input, call)
    call:progress("Asking...")
    local res, err = crush.http("https://wttr.in/" .. input.city, { query = { format = "3" } })
    if not res then return nil, err end
    return res.body
  end,
})
```

| Field | |
| --- | --- |
| `description` | What the model reads to decide when to use the tool |
| `params` | The [parameters](#parameters) by name |
| `schema` | A JSON Schema, instead of `params` |
| `run` | `run(input, call)` does the work. The input has been checked by then |
| `permission` | `"ask"` (the default) asks the user first, and `"allow"` never does. A function gets the input and returns `false`, `true`, or the question to ask |
| `title`, `summary` | How a call reads in the chat. `{city}` becomes the parameter's value |
| `view` | Draws the call in the chat, see [Drawing tool calls](/plugins/lua/screen#drawing-tool-calls-crushuidraw) |
| `agents` | A list of who gets the tool: `"coder"` (the default), `"plan"` and `"task"`, which is for subagents. With `replace`, the default is all that have the original |
| `timeout` | Seconds a call may take, 60 by default. While it waits for the user or another tool, the clock stops, and starts over after that |
| `replace` | `true` to take the place of the tool with that name. Without it, a name that is taken is an error |

`call` has the `id`, `name`, `session` and `cwd` of the call.
`call:progress(text)` shows text in the chat until the tool is done. If the
model calls your tool several times in one reply, the calls run one after
another, so `run` can change variables of your plugin without a lock.

In yolo mode and in `crush run`, nobody is asked and every call goes on. What
must never happen is for `run` to refuse.

## Parameters

A parameter is its description, or a table with its type and description:

```lua
params = {
  city = "The city",
  days = { "integer", "How many days", default = 1 },
  units = { "string", "The units", enum = { "metric", "imperial" } },
  ["extras?"] = { "array", "Such as wind or humidity", items = "string" },
}
```

The types are `string`, `number`, `integer`, `boolean`, `array` and `object`. A
name that ends in `?` is optional, and so is a parameter with a `default`.
`items` is the type of what is in an array. If those are objects, write a
`schema`.

## Results

`run` returns the text for the model, or `nil` and what went wrong. A second
value, after the text, is `data`. For more, return a table:

| Field | |
| --- | --- |
| `text` | The text for the model |
| `data` | Anything. It's kept with the session, for your own `view` and for [`crush.session.messages`](/plugins/lua/agent#sessions-crushsession) |
| `error` | `true` if `text` says what went wrong |
| `stop` | `true` to end the agent's turn |
| `image` | A picture for the model: a path, or `{ data, type }` |

Long output is cut before the model gets it, and kept in a file that the model
can read.

## Replacing a tool

A tool with `replace = true` takes the place of one of Crush's own, or of an MCP
server's. Under its own name it can still call the original, so a wrapper is
short:

```lua
crush.tool("bash", {
  replace = true,
  permission = "original",
  run = function(input)
    if input.command:find("^npm ") then return nil, "Use pnpm here." end
    return crush.tools.call("bash", input)
  end,
})
```

A replacement has to say who asks the user. `"original"` leaves that to the tool
it calls. If yours does the work itself, use `"ask"`. A yes is then also one for
the original, if you call it with the same input. Any other input goes through
hooks and events like a call of its own, and the user is asked about it.

Leave out `agents`, and your tool takes the place of the original for every agent
that has it, subagents included. No other agent gets it.

If your file fails to load later, the agent goes without the tool until that is
fixed, rather than with an original that your plugin may be there to guard. Crush
doesn't get to see what comes after an error, so replace tools at the top of the
file.

Calls of a replacement run the way those of its original do. For tools that only
read, such as `view` or `grep`, that may be several at once.

If you only want to look at calls, change their input or block some, an
[event](/plugins/lua/agent#events) is simpler.

## All tools: `crush.tools`

| Function | |
| --- | --- |
| `list()` | Every tool: `{ name, description, schema, enabled, plugin }` |
| `call(name, input)` | Runs a tool as the model would, permission prompts included. Returns its text and data, or `nil` and a message |
| `enable(name)`, `disable(name)` | Changes which tools the main agent is offered, but not plan mode and subagents. The name may be a list |

`call` needs an open session. While a tool of yours runs, `list` and `call` are
about the tools of the agent that called it, which may be plan mode's or a
subagent. So in plan mode there is no `write`, for example. Anywhere else, such as
in a command, they are about the tools of the agent that the user talks to.

A tool with `agents = {}` stays hidden until you enable it. That way, a plugin
with fifty tools can offer one that finds the right ones.

What the user lists in `disabled_tools` stays off, whatever a plugin says.
