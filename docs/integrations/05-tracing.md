# Tracing

Crush can export [OpenTelemetry](https://opentelemetry.io) traces of what it
does: one span for each run, with one span for each model step and one for
each tool call under it. Anything that accepts OTLP over HTTP can receive
them, and a tracing backend built for LLMs can show them per agent with the
tokens and the cost of each step.

Tracing is off until you say where traces go. The server runs several
workspaces in one process; each one is traced by its own configuration, and
closing one does not turn tracing off for the others.

## Turning it on

<code-group>

```bash title="crushrc"
option tracing endpoint https://my-collector.example
option tracing service-name my-agent
option tracing header 'Authorization=Bearer my-token'
```

```json title="crush.json"
{
  "options": {
    "tracing": {
      "endpoint": "https://my-collector.example",
      "service_name": "my-agent",
      "headers": { "Authorization": "Bearer my-token" }
    }
  }
}
```

</code-group>

- **`endpoint`** is an OTLP/HTTP address: an `http` or `https` URL. A base
  URL is sent to its `/v1/traces` path; a URL that already has a path is used
  as it is. Anything else is refused, in `crushrc` where it is written and at
  startup for `crush.json`, and tracing stays off.
- **`protocol`** is `http/protobuf` (the default) or `json`. `http/json`, the
  name the environment variable uses, is taken too.
- **`service-name`** labels the process in the traces. It is also the agent
  name each run is listed under, so give each agent its own when more than one
  sends to the same collector.
- **`header`** takes one `Name=value` pair per line. It is how a collector
  that wants a credential gets it.

## Environment variables

Tracing follows the OpenTelemetry environment convention, so the same options
are available without a config file, and a launcher can set them:

| Variable | Replaces |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | `endpoint` |
| `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` | `protocol` |
| `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_TRACES_HEADERS` | `headers` |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | `service-name`, and other resource fields |

Setting an endpoint in either place turns tracing on. Where both name the same
thing the environment wins, except that headers are merged. `OTEL_TRACES_EXPORTER=none`
turns tracing off whatever the config says. Sampling, certificates, timeouts
and compression come from the exporter's own variables, which Crush passes
through untouched.

Crush does **not** trace by default, although the convention's default
exporter is `otlp`: that would send every user's prompts to an unconfigured
`localhost`.

## What a trace holds

| Span | Attributes |
| --- | --- |
| The run | Named `Turn N: <prompt start>`, so a tracing back end groups and lists the turns of a session by number. `openinference.span.kind=agent`, `gen_ai.agent.name`, `session.id`, `gen_ai.conversation.id`, `input.value` (the prompt), `output.value` (the reply) |
| Each model step | Named `crush.llm_request`. `openinference.span.kind=llm`, `gen_ai.request.model`, `llm.model_name`, `gen_ai.agent.name`, `session.id`, `gen_ai.conversation.id`, `gen_ai.usage.input_tokens` and the other token counts, `crush.prompt.message_count`, `llm.input_messages.*` (what is new in the prompt, see below), `output.value` |
| Each tool call | Named with the tool's canonical name (`Bash`, `Write`, `Edit`, `MultiEdit`, `Grep`, `Glob`, `WebSearch`, `TodoWrite`), so LiteLLM Lens sorts it into a task type. `openinference.span.kind=tool`, `tool.name`, `tool.id`, `gen_ai.operation.name=execute_tool`, `gen_ai.tool.name`, `gen_ai.agent.name`, `session.id`, `gen_ai.conversation.id`, `input.value`, `output.value` |

A run that ends in an error is an error span; one the user cancelled is marked
`crush.cancelled` and is not. Model requests carry a `traceparent` header, so
a gateway in front of the model can tie what it spent to the step that spent
it. A model request made outside any run, such as the one that titles a
session, is not traced, and neither is one that is not a step of the run, such
as the request that warms a provider's prompt cache.

A model request carries the whole conversation, but its span records only what
is new: the model's last reply and the messages since. The first step of a run
also records the system prompt. Earlier messages are on the spans of the steps
that first sent them, so a long session's trace grows with the conversation
instead of repeating it on every step. `crush.prompt.message_count` is how many
messages the request really carried. The text of one message, or of one tool
call's arguments, is cut at 60 KiB, with a note of its full size.

A tool call is a child of the model step that asked for it. When the model
asks for several tools in one step, each is a child of that step.

A subagent runs as its own session, with its own `session.id`, but its runs
are children of the span that dispatched it and share the dispatching run's
`gen_ai.conversation.id`, so a tracing back end files the subagent and its
caller as one conversation under a single waterfall.

## Before you turn it on

- **Traces hold your content.** Prompts, replies, and the arguments and output
  of every tool call are sent to the collector, which can hold source code and
  secrets a tool printed. `option tracing capture-content false` keeps the
  structure, timing and token counts and drops the text. The text of an error
  is kept, since it says why a step failed; it is redacted as below.
- **Secrets are hidden where Crush hides them.** Everything a span carries,
  the text of an error included, goes through the same redaction as the
  session, so `redact-secrets` applies to traces too. Redaction matches known shapes of keys and tokens; it is not
  a guarantee for anything else.
- **Subagents are runs of their own.** A subagent works in its own session,
  so it is a run beneath the run that dispatched it, with its own steps. A
  backend that files traces by session, as LiteLLM Lens does, lists it apart
  from the run that started it.
