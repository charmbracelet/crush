---
title: Custom Providers
summary: Crush supports custom provider configurations for both OpenAI-compatible and Anthropic-compatible APIs.
description: Add OpenAI-compatible or Anthropic-compatible custom providers to Crush, with model pricing, context windows, and capabilities.
tags: providers, custom, openai, anthropic, configuration
---

<callout type="note">
The provider `type` describes the API format the provider speaks. Make sure to
choose the right one to ensure the best experience!

- `responses` should be used when proxying or routing requests through OpenAI.
- `completions` should be used for non-OpenAI providers that have OpenAI-compatible APIs.
- `messages` should be used for Anthropic-compatible APIs.

Legacy values (`openai`, `openai-compat`, `anthropic`) are still accepted and
migrated automatically.
</callout>

## OpenAI-Compatible APIs

Here's an example configuration for Deepseek, which uses an OpenAI-compatible
API. Don't forget to set `DEEPSEEK_API_KEY` in your environment.

<code-group>

```bash title="crushrc"
provider add deepseek --type completions \
  --base-url "https://api.deepseek.com/v1" \
  --api-key "$DEEPSEEK_API_KEY"

model add deepseek/deepseek-chat \
  --name "Deepseek V3" \
  --context-window 64000 \
  --default-max-tokens 5000 \
  --price-input 0.27 \
  --price-output 1.1 \
  --price-cache-create 1.1 \
  --price-cache-hit 0.07
```

```json title="crush.json"
{
  "providers": {
    "deepseek": {
      "type": "completions",
      "base_url": "https://api.deepseek.com/v1",
      "api_key": "$DEEPSEEK_API_KEY",
      "models": [
        {
          "id": "deepseek-chat",
          "name": "Deepseek V3",
          "context_window": 64000,
          "default_max_tokens": 5000,
          "pricing": {
            "input": 0.27,
            "output": 1.1,
            "cache_create": 1.1,
            "cache_hit": 0.07
          }
        }
      ]
    }
  }
}
```

</code-group>

## Local agents

Agents that run on your own machine and speak an OpenAI-compatible Chat
Completions API work the same way. AtomCode, for example, serves
`/v1/chat/completions` from its local daemon:

```bash title="crushrc"
provider add atomcode --type completions \
  --base-url "http://127.0.0.1:8080/v1" \
  --api-key "unused"

model add atomcode/smart-speed \
  --name "AtomCode" \
  --context-window 512000
```

```json title="crush.json"
{
  "providers": {
    "atomcode": {
      "type": "completions",
      "base_url": "http://127.0.0.1:8080/v1",
      "api_key": "unused",
      "models": [
        {
          "id": "smart-speed",
          "name": "AtomCode",
          "context_window": 512000
        }
      ]
    }
  }
}
```

Use `--type completions` rather than `openai`: the latter maps to the
Responses API, which a plain Chat Completions endpoint does not serve.

## Anthropic-Compatible APIs

Custom Anthropic-compatible providers follow this format:

<code-group>

```bash title="crushrc"
provider add custom-anthropic \
  --type messages \
  --base-url "https://api.anthropic.com/v1" \
  --api-key "$ANTHROPIC_API_KEY" \
  --extra-header anthropic-version 2023-06-01

model add custom-anthropic/claude-sonnet-4-20250514 \
  --name "Claude Sonnet 4" \
  --context-window 200000 \
  --default-max-tokens 50000 \
  --thinking toggleable \
  --supports-images true \
  --price-input 3 \
  --price-output 15 \
  --price-cache-create 3.75 \
  --price-cache-hit 0.3
```

```json title="crush.json"
{
  "providers": {
    "custom-anthropic": {
      "type": "messages",
      "base_url": "https://api.anthropic.com/v1",
      "api_key": "$ANTHROPIC_API_KEY",
      "extra_headers": { "anthropic-version": "2023-06-01" },
      "models": [
        {
          "id": "claude-sonnet-4-20250514",
          "name": "Claude Sonnet 4",
          "context_window": 200000,
          "default_max_tokens": 50000,
          "reasoning": { "thinking": "toggleable" },
          "capabilities": { "vision": true },
          "pricing": {
            "input": 3,
            "output": 15,
            "cache_create": 3.75,
            "cache_hit": 0.3
          }
        }
      ]
    }
  }
}
```

</code-group>

## Session affinity headers

Every request Crush sends carries an opaque hash of the session ID, so a
gateway in front of several upstreams can pin a session to one of them and
keep its prompt cache warm. The hash always goes out as `x-session-id` and
`x-session-affinity`.

Some gateways read a header of their own instead: LiteLLM's `session_affinity`
routing looks only at `x-litellm-session-id`, and OpenCode at
`x-opencode-session`. A provider's `session_affinity_header` names that
header, and Crush sends the same hash in it as well as in the two defaults.

Known providers take the value from their [catwalk](https://github.com/charmbracelet/catwalk)
entry, so OpenCode works with no configuration. For a custom provider, or to
override a known one, set it yourself:

<code-group>

```bash title="crushrc"
provider add litellm \
  --type completions \
  --base-url "https://litellm.example.com/v1" \
  --api-key "$LITELLM_API_KEY" \
  --session-affinity-header x-litellm-session-id
```

```json title="crush.json"
{
  "providers": {
    "litellm": {
      "type": "completions",
      "base_url": "https://litellm.example.com/v1",
      "api_key": "$LITELLM_API_KEY",
      "session_affinity_header": "x-litellm-session-id"
    }
  }
}
```

</code-group>

The name must be a valid HTTP header name, or the config fails to load. The
setting belongs to the provider of the model making each call: the main turn
and summaries use the large model's provider, and title generation uses the
small model's provider (or the large one's when it falls back).

## More Options

Every flag `provider add` and `model add` accept, from extra request body
fields to reasoning tiers, is listed in
[Provider & Model Commands](/providers/reference). For providers that sign in
with OAuth instead of taking an API key, see
[Provider plugins](/plugins/providers).
