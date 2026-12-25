---
title: Events and the agent
summary: Step in when the agent does something, send prompts, and work with sessions.
description: Every event a Lua plugin can handle, with its fields and what a handler can change, how to block and allow tool calls, plus crush.agent for prompts, models and modes, and crush.session for sessions and their messages.
tags: Lua plugins, events, pre_tool_use, permission_request, turn_end, crush.agent, crush.session
---

```lua
crush.on({ "pre_tool_use:bash", "pre_tool_use:terminal" }, function(ev)
  local command = ev.input.command or ev.input.text or ""
  if command:find("rm -rf", 1, true) then
    ev:deny("Move things to the trash instead.")
  end
end)
```

A handler gets the event as a table. It can change some of the fields, and decide
with these methods, where the event has them:

| Method | |
| --- | --- |
| `ev:allow()` | It may go on without asking the user |
| `ev:deny(reason)` | It doesn't happen. The model reads the reason and can try something else |
| `ev:halt(reason)` | It doesn't happen, and the agent's turn ends |
| `ev:note(text)` | The model gets a note |

To block something, call `ev:deny()`. Returning `false` or a table instead is an
error that tells you so.

Handlers run one after another, and each gets the event as the one before left
it. After a `deny` or `halt`, the rest aren't asked.

If a handler fails, Crush shows the error. For `pre_tool_use` and `shell`, that
also blocks the call or command, and the model reads why. So a guard with a
mistake in it lets nothing through. For all other events, it's as if the handler
hadn't been there, but what it had denied by then stays denied.

## Events

| Event | When | Fields | You can |
| --- | --- | --- | --- |
| `start` | Crush is up, or plugins were loaded again | `reload` | |
| `stop` | Before the plugin is unloaded | | |
| `session_start` | A session is new, or `crush run` goes on with one | `session`, `source`: `"startup"` or `"resume"` | |
| `pre_session_change` | The user wants to go to another session | `session`, `previous` | deny |
| `session_change` | They are there | `session`, `previous` | |
| `session_end` | Crush exits | `session`, `reason` | |
| `prompt` | A prompt is sent | `session`, `prompt`, `files`, and `plugin` if one sent it | change `prompt` and `files`, note, deny |
| `turn_start` | The agent starts on it | `session`, `prompt` | |
| `request` | Before each request to the model in a turn | `session`, `provider`, `model`, `step`, `system`, `messages`, `tools` | change `system`, `messages` and `tools` |
| `message` | While a message is written | `session`, `id`, `role`, `text`, `thinking`, `done` | |
| `pre_tool_use` | Before a tool runs | `session`, `id`, `tool`, `input` | change `input`, allow, deny, halt, note |
| `permission_request` | Before the user is asked | `session`, `id`, `tool`, `action`, `path`, `description`, `input`, `danger` | allow, deny |
| `post_tool_use` | After a tool ran | `session`, `id`, `tool`, `input`, `output`, `data`, `error`, `seconds` | change `output`, halt, note |
| `turn_end` | The agent is done | `session`, `text`, `reason`, `error`, `usage` | |
| `pre_compact` | Before the session is summarized | `session`, `trigger`, `instructions`, `before` | change `instructions`, set `summary`, deny |
| `post_compact` | After that | `session`, `trigger`, `error` | |
| `model_change` | Another model is in use | `provider`, `model`, `effort` | |
| `mode_change` | Another mode is on | `mode` | |
| `shell` | The user runs a `!` command, but not a `!!` one | `session`, `command` | change `command`, set `output` and `code` to answer in its place, deny |
| `http_request`, `http_response` | See [Models](/plugins/lua/models#requests-over-http) | | |

`pre_tool_use`, `permission_request` and `post_tool_use` can be narrowed to a
tool, as in `"pre_tool_use:edit"`, and `http_request` and `http_response` to a
provider.

Some details:

- **Sessions:** `session_start` doesn't fire when the user opens an old session,
  only `session_change` does. `session` is `""` for a new one without a prompt.
  The first `prompt` of a session can come before its `session_change`.
- **`prompt`:** `ev:deny("reason")` shows the reason and puts the prompt back into
  the input, or only into its history if the user has typed on. `ev:deny()`
  without one means that your plugin has dealt with the prompt. Prompts that
  plugins send fire the event too. If yours sends prompts from here, look at
  `ev.plugin` first: it can't answer its own prompts with more of them.
- **`request`:** your changes are for this one request. `tools` is a list of
  names such as `"bash"`, from which you can take some out. A message is
  `{ id, role, text, tool_calls, tool_result }`. Leave the `id` as it is, and
  everything that you don't see here, such as pictures, stays with the message.
  Titles, summaries and `crush.llm` don't fire this event.

  Make the same changes to every request if you can. When something changes early
  in a conversation, you pay the full price again for all that comes after it, and
  Claude forgets what it has thought so far.
- **`turn_end`:** `reason` is `"done"`, `"canceled"` or `"error"`. `usage` has the
  `input` and `output` tokens of the turn and its `cost`.
- **`pre_compact`:** `trigger` is `"manual"` or `"auto"`. The summary takes the
  place of all messages before the one with the ID `before`, or of all if that
  is `nil`. If you set `summary`, the model doesn't write one.
- **In the background:** sessions that the user isn't looking at fire these
  events, too, and that session is then the [current
  one](#the-current-session) for your code. To know which one is on screen,
  remember the `session` of the last `session_change`. Crush's own subagents only
  fire the events of tools, permissions and requests. Their `session` is one of
  their own, while the current one is the session they work for.
- **Secrets** in notes, in prompts that you send, and in what you add to prompts
  and requests are [hidden from the model](/advanced/secret-redaction), as in the
  output of tools.

## Blocking and allowing

To keep the agent from something, use `pre_tool_use`. It comes before every
call, in yolo mode and in `crush run` too. The [guard](/plugins/lua/examples)
example uses it to ask before the agent pushes:

![A dialog that asks whether the agent may push, with the command in it](/img/crush/lua-guard.png)

The agent runs commands with two tools, so look at both: `bash`, and `terminal`
for those that need one, such as an editor. When the agent types into a terminal
that is open, the input has a `text` instead of a `command`.

Plugins handle `pre_tool_use` before the user's
[shell hooks](/integrations/hooks) do, and what a hook blocks stays blocked. If
another handler or a hook changes the input after yours has seen it, your handler
is asked once more, with the final input. Only a `deny` or `halt` counts then.
`ev:allow()` holds for the input as your handler left it. If that changes, the
user is asked after all. For `prompt`, handlers are asked again in the same way.

`permission_request` is for answering in the user's place. It only comes when
Crush is about to ask them, so never in yolo mode or in `crush run`, nor for
tools that they have allowed. In auto mode it comes before the classifier
decides, which only gets to see what your handler leaves open:

```lua
crush.on("permission_request:bash", function(ev)
  if ev.input.command == "make test" then ev:allow() end
end)
```

The `input` of this event is what the user would see: the `command` of `bash`,
or the absolute `file_path`, the `old_content` and the `new_content` of `edit`
and `write`. `path` is a folder, and `danger` says why Crush thinks that a
command could do harm.

<callout type="warn">
Be careful with `ev:allow()`. A command that starts with `git status` can go on
with `&& rm -rf ~`. Compare whole commands, or make sure that there is nothing
else in them.
</callout>

## The agent: `crush.agent`

```lua
local tries = 0

crush.on("prompt", function(ev)
  if not ev.plugin then tries = 0 end -- the user wrote it
end)

crush.on("turn_end", function(ev)
  if ev.reason ~= "done" or tries == 3 then return end
  local tests = crush.sh("make test")
  if tests.ok then return end
  tries = tries + 1
  crush.agent.send("The tests fail:\n" .. tests.stdout, { session = ev.session })
end)
```

A plugin that sends prompts needs an end, like the three tries here. Without it,
the agent would go on for as long as the tests fail, and each turn costs money.

| Function | |
| --- | --- |
| `send(text, { files, session })` | Sends a prompt, as if the user had typed it, and doesn't wait for the answer. An agent that is busy gets it with its next step. To send it once the agent is done, call `wait()` first |
| `tell(text)` | Gives the model a note along with the next prompt. The user doesn't see it |
| `stop()` | Cancels what the agent is doing |
| `busy()` | Whether the agent is working |
| `wait()` | Waits until it's done |
| `compact(instructions)` | Summarizes the session to make room |
| `model()` | The model in use: `{ provider, model, name, effort, context_window }` |
| `use_model(name, { effort, session })` | Switches this session to `"provider/model"`, or all new ones if none is open. The user's configuration stays as it is |
| `mode()`, `set_mode(mode)` | `"code"`, `"plan"`, `"auto"`, `"yolo"` or `"sysadmin"`. Going to or from `"plan"` fails while the agent is busy |

`send` returns `nil` and a message if 20 prompts are waiting already. It does the
same in `turn_end` after the user canceled the turn, so that they can stop a
plugin that has the agent go on and on.

`stop`, `busy`, `wait` and `model` take the ID of a session, and mean the
[current one](#the-current-session) without it. A handler that the agent is
waiting for can't wait for the agent: `wait()` returns `nil` and a message there.

A `/command` in a prompt that you send is just text. `crush run` exits once
every prompt is answered, those of plugins included.

## Sessions: `crush.session`

| Function | |
| --- | --- |
| `current()` | The [current session](#the-current-session). `nil` if there is none yet, as right after Crush started |
| `list()` | All sessions, newest first |
| `messages(id)` | The messages of a session |
| `new(title)` | Starts a session and shows it |
| `open(id)` | Shows a session |
| `rename(title, id)` | Changes its title |
| `delete(id)` | Deletes it |
| `fork(id, { before })` | Copies a session and returns the copy, which you can `open`. `before` is the ID of the first message to leave out |

`messages`, `rename` and `fork` mean the current session if you leave out the
ID.

### The current session

In the handler of an event with a `session`, that session is the current one, even
if the user has gone to another by then. Only in `pre_session_change` they haven't
gone yet. In the functions of your own tools and models, it's the session that the
call is for. The same goes for what you `spawn` there and for timers you start. If
you create or open a session, the rest of your function is about that one.

Everywhere else, as in a command, the current session is the one the user is in.
On a [server](/server), where several people or windows may be in different ones,
it's the one that somebody went to last.

### What you get

A session is a table with `id`, `title`, `created`, `updated`, `messages` (how
many), `cost`, `tokens = { input, output }` of the last request, and `context`,
the share of the context window that is in use, from 0 to 1. Times are in Unix
seconds, as for `os.date`.

A message has `id`, `role`, `text`, `thinking`, `created`, `provider`, `model`,
`tool_calls` and `tool_results`. `summary` is `true` for a summary of what came
before. The roles are `"user"`, `"assistant"`, `"tool"` and, for cards,
`"plugin"`. A call is `{ id, name, input }`, and a result
`{ id, name, text, error, data }`.

What your own tools returned as `data` is in `tool_results`, and
[cards](/plugins/lua/screen#cards-crushchat) are messages with a `card`. That makes
the session a good place for state that belongs to it, since it's still right after
the user goes back to an old session:

```lua
local todos = {}

crush.on({ "start", "session_change" }, function()
  todos = {}
  for _, message in ipairs(crush.session.messages() or {}) do
    for _, result in ipairs(message.tool_results) do
      if result.name == "todo" then todos = result.data or todos end
    end
  end
end)
```

`start` is for when plugins are loaded again. The session stays the same then,
so there is no `session_change`.

## Subagents

A subagent works in a session of its own, so that the user's doesn't fill up
with all that it reads. This function has one work on a task, and returns its
answer:

```lua
local function ask(task)
  -- A copy without any messages. The user doesn't see it.
  local first = crush.session.messages()[1]
  local session = crush.session.fork(nil, { before = first and first.id })
  crush.agent.send(task, { session = session.id })
  crush.agent.wait(session.id)
  local messages = crush.session.messages(session.id)
  crush.session.delete(session.id)
  return messages[#messages].text
end
```

The task is all that the subagent knows, so say in it what to do and what to
answer. It has the same tools as the agent, and asks the user as usual. There
has to be an open session to copy. A tool that calls this function needs a
longer `timeout`.

If the agent should get the answer rather than your plugin, use Crush's own
subagents:
`crush.tools.call("agent_dispatch", { label = "tests", prompt = task })`.
