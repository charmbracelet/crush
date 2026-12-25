---
title: Models
summary: Ask a model from a plugin, add a provider in Lua, or choose a model for each request.
description: Reference for crush.llm, for crush.provider with run and route, for streaming replies with text, thinking, tool calls and usage, and for the events that show and change requests over HTTP.
tags: Lua plugins, crush.llm, crush.provider, model routing, virtual models, http_request
---

## Asking a model: `crush.llm`

```lua
crush.command("suggest", function()
  local diff = crush.sh("git diff --cached").stdout
  local message, err = crush.llm("Suggest a commit message:\n" .. diff, {
    system = "Reply with a single line.",
  })
  crush.notify(message or err)
end)
```

Asks a model once, outside of the conversation, and returns its text, or `nil`
and what went wrong. The cost is added to the session. The prompt is text, or a
list of `{ role, text }`. Secrets in it are
[hidden](/advanced/secret-redaction) from the model.

| Option | |
| --- | --- |
| `model` | `"small"` (the default), `"large"` or `"provider/model"` |
| `system` | The system prompt |
| `max_tokens` | The most the reply may take. Models that think get at least 4096, or there would be nothing left for the reply |
| `temperature` | |
| `on_text` | A function that gets the text while it comes in |
| `session` | The ID of the session that pays |

## Providers: `crush.provider`

For an API that speaks OpenAI's or Anthropic's protocol, you don't need Lua: set
`crush.config.providers.name`, or write a [provider plugin](/plugins/providers).
`crush.provider` is for everything else. It takes an ID that none of Crush's own
providers has.

### Answering in Lua

With `run`, your plugin answers requests itself:

```lua
crush.provider("echo", {
  name = "Echo",
  models = { { id = "echo-1", name = "Echo 1" } },
  run = function(request, reply)
    local last = request.messages[#request.messages]
    for word in last.text:gmatch("%S+") do
      reply:text(word .. " ")
      crush.sleep(0.05)
    end
  end,
})
```

`request` has `model`, `system`, `messages`, `tools`, `max_tokens`,
`temperature`, `effort` and `session`. A tool is
`{ name, description, schema }`. A message has `role`, `text`, `thinking`,
`images`, and `tool_calls` or a `tool_result`. A call is `{ id, name, input }`,
a result `{ id, text, error }`, and an image `{ type, data }` in base64.

Write the answer with `reply:text(chunk)`, `reply:thinking(chunk)`,
`reply:tool(name, input)` and `reply:usage { input, output, cached, cost }`. It
ends when `run` returns. If you have the whole text at once, you can return that
instead. To fail, return `nil` and a message, or
`nil, { message = "...", retry = true }` if the same request may work in a
moment.

### Choosing a model for each request

With `route`, your plugin picks one of the user's models each time:

```lua
crush.provider("auto", {
  name = "Auto",
  models = { { id = "auto", name = "Auto" } },
  fallback = "anthropic/claude-sonnet-5-5",
  route = function(request)
    if #request.tools == 0 then return "openai/gpt-5-mini" end -- such as a summary
  end,
})
```

Return `"provider/model"`, and `{ effort = "low" }` as a second value if you
like. Return nothing to use `fallback`. Without one, that's an error. The footer
of a reply shows which model answered.

`route` is asked for every request to its models, so keep it fast. For the main
model, that's each step of a turn and each summary. Titles come from the small
model.

### Models of a provider

A model has an `id`, and may have:

| Field | |
| --- | --- |
| `name` | How it's called in the list of models |
| `context_window`, `max_tokens` | How many tokens fit, 128000 by default, and the most that a reply can have |
| `images` | Whether it can see pictures. The default is `true` with `route`, and `false` with `run` |
| `reasoning` | `true`, or a list of efforts such as `{ "low", "high" }` |
| `cost` | In dollars per million tokens: `{ input = 3, output = 15, cached = 0.3 }` |

## Requests over HTTP

```lua
crush.on("http_request:anthropic", function(ev)
  ev.headers["x-team"] = "platform"
end)
```

`http_request` comes before each request to the API of a provider, with
`provider`, `method`, `url`, `headers` and `body`. You can change the last two.
`http_response` has the `provider`, `status` and `headers` of the answer.

This is as low as it gets. To change what the model reads, the
[`request` event](/plugins/lua/agent#events) is easier. Changes to requests that
are signed with AWS credentials, as for Amazon Bedrock, are ignored.
