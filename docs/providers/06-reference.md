---
title: Provider & Model Commands
summary: The provider and model commands manage providers and models from your crushrc.
description: Reference for Crush's provider and model commands, including flags for custom providers, models, pricing, and the large and small slots.
tags: providers, models, cli, reference, configuration
---

Entity commands use `add` to create or update something and `remove` (or `rm`) to delete it. Booleans accept `true/false/1/0/yes/no`, in any case, and boolean flags always take a value (`--disable true`).

## provider

Manage model providers.

```text
Usage:
  provider [command]

Available Commands:
  add       Add or update a provider
  remove    Remove a provider and its custom models
  rm        Alias for remove
```

### `provider add`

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

Plugins can also declare providers that sign in with OAuth, report their
remaining quota, rewrite traffic for a gateway, or read their own model
catalog. Those flags are covered in [Provider plugins](/plugins/providers).

### `provider remove`

Remove a provider and all custom models registered on it.

```text
Usage:
  provider remove <id>
  provider rm <id>
```

## model

Manage custom models and the large/small model slots. Model references use the
same `<provider>/<id>` form printed by `crush models`. Only the first slash
separates the provider from the model, so model IDs that contain slashes work
as-is.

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

### `model add`

Register a custom model on an existing provider. The provider has to be
declared first, with `provider add`, or it's an error. Adding a model ID that's
already registered replaces it.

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
      --reasoning-effort string     default reasoning effort: low, medium, or high
      --reasoning-level string      a selectable reasoning tier (repeatable)
      --max-attachments int         maximum attachments per request
```

`--reasoning-level` lists the reasoning tiers a model offers, so several tiers
of one model show up as a single entry in the model picker.

<code-group>

```bash title="crushrc"
model add deepseek/deepseek-chat \
  --name "Deepseek V3" \
  --context-window 64000 \
  --thinking never \
  --price-input 0.27 \
  --price-output 1.1
```

```json title="crush.json"
{
  "providers": {
    "deepseek": {
      "models": [
        {
          "id": "deepseek-chat",
          "name": "Deepseek V3",
          "context_window": 64000,
          "reasoning": { "thinking": "never" },
          "pricing": { "input": 0.27, "output": 1.1 }
        }
      ]
    }
  }
}
```

</code-group>

In `crush.json`, `--supports-images` is `capabilities.vision`, the price flags
live under `pricing` (`input`, `output`, `cache_create`, `cache_hit`), and
`--thinking`, `--reasoning-effort`, and `--reasoning-level` live under
`reasoning` (`thinking`, `default_effort_level`, `effort_levels`).

### `model remove`

Remove a custom model from its provider.

```text
Usage:
  model remove <provider>/<id>
  model rm <provider>/<id>
```

### `model large`, `model small`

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

`--think` is the one flag that takes no value.

<code-group>

```bash title="crushrc"
model large openai/gpt-4o --think
model small openai/gpt-4o-mini --max-tokens 4096
```

```json title="crush.json"
{
  "models": {
    "large": { "provider": "openai", "model": "gpt-4o", "think": true },
    "small": { "provider": "openai", "model": "gpt-4o-mini", "max_tokens": 4096 }
  }
}
```

</code-group>

```bash
echo "coding with: $(model large)"   # prints: openai/gpt-4o
```
