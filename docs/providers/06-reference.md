---
title: Provider, Model and Router Commands
summary: The provider, model, and router commands manage providers, models, and model routing from your crushrc.
description: Reference the provider and model commands, with flags for provider types, custom providers, models, reasoning tiers, sampling, the large and small slots, and routers that pick a model for every step.
tags: Command Reference, provider, model, router, provider add, model large, model small
---

## Command Reference

The sections below read like CLI help. Entity commands use `add` to create or
update something and `remove` (or `rm`) to delete it. Booleans accept
`true/false/1/0/yes/no`, in any case.

```text
Available Commands:
  provider      Manage model providers
  model         Manage models and model selection
  mcp           Manage MCP servers
  lsp           Manage language servers
  hook          Manage hooks
  tool          Manage custom agent tools
  router        Route prompts to models with a classifier
  widget        Manage text drawn in the TUI
  schedule      Manage jobs run on a timer
  palette       Manage command palette entries
  permissions   Configure tool permissions
  auto_mode     Configure the auto permission mode's classifier
  option        Configure general Crush behavior
```

### provider

Manage model providers.

```text
Usage:
  provider [command]

Available Commands:
  add       Add or update a provider
  remove    Remove a provider and its custom models
  rm        Alias for remove
```

#### `provider add`

Add a provider, or update an existing provider with the same ID. Calling it
again for the same ID merges the new flags into the existing entry, and that
includes the providers Crush ships with: `provider add openai --extra-header
...` tweaks the built-in OpenAI provider rather than replacing it.

```text
Usage:
  provider add <id> [flags]

Flags:
      --name string                 display name
      --type string                 provider type (completions, responses, messages, ollama, …)
      --api-key string              API key
      --base-url string             API base URL
      --disable bool                disable without removing
      --flat-rate bool              use flat-rate billing
      --discover-models bool        auto-discover and merge provider models
      --system-prompt-prefix string text prepended to the system prompt
      --extra-header key value      add an HTTP header (repeatable)
      --extra-body JSON             merge a JSON object into request bodies
      --provider-options JSON       merge a provider-specific JSON object
      --aws-auth-refresh string     command run when AWS credentials expire (Bedrock only)
      --oauth-kind string           oauth or api_key (default oauth)
      --oauth-flow string           auto, browser, or device (default auto)
      --oauth-issuer URL            authorization server to discover endpoints from
      --oauth-client-id string      OAuth client ID
      --oauth-client-secret string  OAuth client secret (confidential clients)
      --oauth-scope string          request a scope (repeatable)
      --oauth-refresh-scope string  scope a refresh names instead (repeatable)
      --oauth-auth-url URL          authorization endpoint
      --oauth-token-url URL         token endpoint
      --oauth-device-url URL        device authorization endpoint (RFC 8628)
      --oauth-redirect-uri URI      loopback redirect URI the server registered
      --oauth-callback-port int     loopback port for the browser flow
      --oauth-param key value       extra authorization parameter (repeatable)
      --oauth-secret-basic bool     send the client secret with HTTP Basic auth
      --oauth-token-header key value  header sent to the token endpoint (repeatable)
      --oauth-token-encoding string  form or json (default form)
      --usage-url URL               endpoint reporting the quota left
      --usage-method string         HTTP method for the quota call (default GET)
      --usage-body JSON             request body for the quota call (default {})
      --usage-groups PATH           gjson path to the groups holding meters
      --usage-group-label string    field naming each group (default displayName)
      --usage-meters PATH           gjson path to the meters (default buckets)
      --usage-label string          field naming each meter (default displayName)
      --usage-remaining string      field with the fraction or amount left
      --usage-spent-percent string  field with the percent already spent (0-100)
      --usage-reset string          field with the RFC 3339 reset time
      --usage-title string          label for a meter that carries none
      --usage-window string         field with a short meter tag (default window)
      --usage-model-group PREFIX GROUP  model id prefix to group (repeatable)
      --gateway-request JQ          jq program rewriting each request
      --gateway-response JQ         jq program rewriting each response
      --gateway-http1 bool          speak HTTP/1.1 rather than negotiate HTTP/2
      --catalog-url URL             endpoint listing the provider's models
      --catalog-method string       HTTP method for the catalog call (default GET)
      --catalog-body JSON           request body for the catalog call (default {})
      --catalog-program JQ          jq program reading that listing into models
      --catalog-header key value    header sent only with the catalog call (repeatable)
      --session-affinity-header name
                                    extra header carrying the session hash
```

<code-group>

```bash title="crushrc"
provider add deepseek \
  --type completions \
  --base-url "https://api.deepseek.com/v1" \
  --api-key "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
```

```json title="crush.json"
{
  "providers": {
    "deepseek": {
      "type": "completions",
      "base_url": "https://api.deepseek.com/v1",
      "api_key": "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
    }
  }
}
```

</code-group>

The type describes the API format the provider speaks: `completions`
(OpenAI chat completions), `responses` (OpenAI responses), or `messages`
(Anthropic messages). Local providers with a registered enricher (`ollama`,
`litellm`, `lmstudio`, `llamacpp`, `omlx`) keep their own type. Legacy values
(`openai`, `openai-compat`, `anthropic`, …) are migrated automatically at load.

A few flags in more detail:

- `--flat-rate true` stops Crush from adding up per-token costs, which is the
  honest setting for a subscription.
- `--discover-models` reads the provider's `/models` listing. Discovery runs on
  its own for a custom provider with a base URL and no models; with
  `--discover-models true`, discovered models are merged with the ones you
  declared, and yours win. `--discover-models false` turns it off.
- `--extra-body` only applies to providers that speak an OpenAI-compatible
  API.
- `--aws-auth-refresh` is covered in [Amazon Bedrock](/providers/bedrock).
- `--session-affinity-header` names one more header that carries the session
  hash, beside `x-session-id` and `x-session-affinity`, for gateways that
  route on a header of their own. See
  [Session affinity headers](/providers/custom#session-affinity-headers).

Headers whose value resolves to the empty string (an unset `$VAR`, a
`$(...)` that prints nothing, or a literal `""`) are dropped from the
outgoing request. This makes env-gated headers safe:

<code-group>

```bash title="crushrc"
provider add openai \
  --extra-header OpenAI-Organization "$OPENAI_ORG_ID"
```

```json title="crush.json"
{
  "providers": {
    "openai": {
      "extra_headers": { "OpenAI-Organization": "$OPENAI_ORG_ID" }
    }
  }
}
```

</code-group>

If `OPENAI_ORG_ID` is unset, the header is simply not sent.

#### `provider remove`

Remove a provider and all custom models registered on it.

```text
Usage:
  provider remove <id>
  provider rm <id>
```


The `--oauth-*`, `--usage-*`, `--gateway-*`, and `--catalog-*` flags —
sign-in flows, usage meters, traffic gateways, model catalogs, pricing — are
covered in the [Provider Plugin Reference](/plugins/provider-reference).
Plugins themselves, including installing them from GitHub, are described in
[Plugins](/plugins/index).


### model

Manage custom models and the large/small model slots. Model references use the
same `<provider>/<id>` form printed by `crush models`.

```text
Usage:
  model [command]

Available Commands:
  add       Register a custom model on an existing provider
  remove    Remove a custom model
  rm        Alias for remove
  large     Set or print the large model
  small     Set or print the small model
```

#### `model add`

Register a custom model on an existing provider. The provider has to be
declared first, with `provider add`, or it's an error. Adding a model ID that's
already registered replaces it. Model IDs use the same `<provider>/<id>` form
printed by `crush models`. Only the first slash separates the provider from the
model, so model IDs that contain slashes work as-is.

```text
Usage:
  model add <provider>/<id> [flags]

Flags:
      --name string                 display name
      --context-window int          context window in tokens
      --default-max-tokens int      default maximum output tokens
      --thinking string             always, never, or toggleable
      --supports-images bool        model accepts image input
      --price-input float           input price per 1M tokens
      --price-output float          output price per 1M tokens
      --price-cache-create float    cache-creation price per 1M tokens
      --price-cache-hit float       cache-hit price per 1M tokens
      --reasoning-effort string     low, medium, or high
      --reasoning-level string      a selectable reasoning tier (repeatable)
      --max-attachments int         maximum attachments per request
```

`--reasoning-level` lists the reasoning tiers a model offers, so several tiers
of one model show up as a single entry in the model picker.

In `crush.json`, `--supports-images` is `capabilities.vision`, the price flags
live under `pricing` (`input`, `output`, `cache_create`, `cache_hit`), and
`--thinking`, `--reasoning-effort`, and `--reasoning-level` live under
`reasoning` (`thinking`, `default_effort_level`, `effort_levels`).

#### `model remove`

Remove a custom model from its provider.

```text
Usage:
  model remove <provider>/<id>
  model rm <provider>/<id>
```

#### `model large`, `model small`

Set the large or small model slot. `large` is the main coding model; `small`
handles lighter background work, such as naming sessions. With no model
argument, print the current selection as `<provider>/<id>`, which you can use
in `$(model large)`.

```text
Usage:
  model large [<provider>/<id>] [flags]
  model small [<provider>/<id>] [flags]

Flags:
      --think                       enable thinking mode
      --reasoning-effort string     low, medium, or high
      --max-tokens int              maximum output tokens
      --temperature float           sampling temperature
      --top-p float                 top-p sampling (0–1)
      --top-k int                   top-k sampling
      --frequency-penalty float     frequency penalty
      --presence-penalty float      presence penalty
      --provider-options JSON       merge a provider-specific JSON object
```

```bash
model large openai/gpt-4o --think
echo "coding with: $(model large)"   # prints: openai/gpt-4o
```

### router

A router picks the model for every step of the agent loop. A cheap
**classifier** model reads the prompt (and, after the first step, a summary of
the latest step: what was said, which tools ran, what they returned) and
answers with one of the router's **routes**; the next step then runs on that
route's model. A single prompt can therefore explore on a cheap model and
implement on a strong one. An active router takes the place of the large model;
selecting a regular large model (or `crush run --model`) turns it off.
Routers can also be created, edited, and activated in the TUI: open the
command palette and choose **Routers**, or pick one from the **Routers**
group in **Switch Model**.

```text
Usage:
  router [command]

Available Commands:
  add       Add or update a router
  route     Add or replace a route on a router
  remove    Remove a router or one of its routes
  rm        Alias for remove
  use       Activate a router
```

```bash
router add auto --classifier anthropic/claude-haiku-4-5 --default simple
router route auto simple anthropic/claude-haiku-4-5 \
  --description "Questions, small edits, explanations"
router route auto complex anthropic/claude-opus-4-1 \
  --description "Multi-file changes, refactors, debugging"
router use auto
```

#### `router add`

```text
Usage:
  router add <name> --classifier <provider>/<id> [flags]

Flags:
      --classifier provider/id   model that classifies each step (required)
      --default string           route used when classification fails (default: first route)
      --instructions string      extra guidance appended to the classifier prompt
      --timeout int              classifier timeout in seconds (default 10)
```

#### `router route`

```text
Usage:
  router route <name> <route> <provider>/<id> --description <text>
```

#### `router remove`, `router use`

```text
Usage:
  router remove <name> [<route>]
  router use <name>
  router use --none
```

Routing never fails a turn. If the classifier errors, times out, or answers
with something that isn't a route, the first step uses the default route and
later steps keep the model they were on; if a route's model is unavailable,
the default route is used, then the large model. When a
session nears a route model's context window, the route with the largest
window is used instead. Sub-agents, titles, and summaries keep using the
large and small models.

Keep in mind that every step costs one extra (small) classifier call, which
is added to the session cost, and that switching models between steps
defeats provider prompt caching. Write route descriptions about the kind of
step ("reading and searching", "writing new code"), not the whole task.

The classifier can also be [TypeSafe's Jev](https://docs.typesafe.ai), a
model built for structured decisions. Add it as a `typesafe` provider; it
answers a single Choice question over your routes, so there's no text to
parse. Jev can't chat, so it only appears in the router editor's picker.

```bash
provider add typesafe --type typesafe \
  --base-url "https://api.typesafe.ai/v1" --api-key '$TYPESAFE_API_KEY'
model add typesafe/jev-latest --name "Jev"
router add auto --classifier typesafe/jev-latest
```
