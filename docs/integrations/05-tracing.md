# Tracing

Crush can export [OpenTelemetry](https://opentelemetry.io) traces of what it
does: one span for each run, with one span for each model step and one for
each tool call under it. Anything that accepts OTLP over HTTP can receive
them, and a tracing backend built for LLMs can show them per agent with the
tokens and the cost of each step.

Tracing is off until you say where traces go.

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

- **`endpoint`** is an OTLP/HTTP address. A base URL is sent to its
  `/v1/traces` path; a URL that already has a path is used as it is. Spans are
  encoded as `http/protobuf` unless `protocol` is `json`.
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
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `endpoint` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `protocol` |
| `OTEL_EXPORTER_OTLP_HEADERS` | `headers` |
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
| The run | `openinference.span.kind=agent`, `gen_ai.agent.name`, `session.id`, `input.value` (the prompt), `output.value` (the reply) |
| Each model step | `openinference.span.kind=llm`, `gen_ai.request.model`, `gen_ai.usage.input_tokens` and the other token counts, `output.value` |
| Each tool call | `openinference.span.kind=tool`, `tool.name`, `input.value`, `output.value` |

A run that ends in an error is an error span; one the user cancelled is marked
`crush.cancelled` and is not. Model requests carry a `traceparent` header, so
a gateway in front of the model can tie what it spent to the step that spent
it. A model request made outside any run, such as the one that titles a
session, is not traced.

## Before you turn it on

- **Traces hold your content.** Prompts, replies, and the arguments and output
  of every tool call are sent to the collector, which can hold source code and
  secrets a tool printed. `option tracing capture-content false` keeps the
  structure, timing and token counts and drops the text.
- **Secrets are hidden where Crush hides them.** Everything a span carries
  goes through the same redaction as the session, so `redact-secrets` applies
  to traces too. Redaction matches known shapes of keys and tokens; it is not
  a guarantee for anything else.
- **Subagents are runs of their own.** A subagent works in its own session,
  so it is a run beneath the run that dispatched it, with its own steps. A
  backend that files traces by session, as LiteLLM Lens does, lists it apart
  from the run that started it.
