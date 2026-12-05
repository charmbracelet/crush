---
title: Environment Variables
summary: Set provider credentials and environment configuration before Crush starts.
description: Reference the environment variables Crush reads for provider API keys, the top-level env config field, behavior settings, and hooks, with shell expansion and AWS profiles.
tags: Environment Variables, env, AWS_PROFILE, CRUSH_DISABLE_METRICS
---

The top-level `env` field sets environment variables at startup, before
providers are configured. This is useful for variables that affect provider
authentication (e.g. the AWS SDK credential chain) without wrapping the
`crush` command in a shell script or exporting them in your shell profile:

```json
{
  "$schema": "https://charm.land/crush.json",
  "env": {
    "AWS_PROFILE": "my-sso-profile"
  }
}
```

Values support the same `$VAR` and `$(command)` expansion as other config
fields, so you can reference existing environment variables or shell out for
a value.

## API Keys

Provider credentials are picked up automatically from these environment
variables:

| Environment Variable        | Provider                                           |
| --------------------------- | -------------------------------------------------- |
| `HYPER_API_KEY`             | [Charm Hyper](https://hyper.charm.land)            |
| `ANTHROPIC_API_KEY`         | Anthropic                                          |
| `OPENAI_API_KEY`            | OpenAI                                             |
| `VERCEL_API_KEY`            | Vercel AI Gateway                                  |
| `GEMINI_API_KEY`            | Google Gemini                                      |
| `ZAI_API_KEY`               | Z.ai                                               |
| `MINIMAX_API_KEY`           | MiniMax                                            |
| `SYNTHETIC_API_KEY`         | Synthetic                                          |
| `HF_TOKEN`                  | Hugging Face Inference                             |
| `CEREBRAS_API_KEY`          | Cerebras                                           |
| `OPENROUTER_API_KEY`        | OpenRouter                                         |
| `IONET_API_KEY`             | io.net                                             |
| `ALIBABA_SINGAPORE_API_KEY` | Alibaba (Singapore)                                |
| `ALIBABA_US_API_KEY`        | Alibaba (United States)                            |
| `GROQ_API_KEY`              | Groq                                               |
| `AVIAN_API_KEY`             | Avian                                              |
| `OPENCODE_API_KEY`          | OpenCode Zen & Go                                  |
| `VERTEXAI_PROJECT`          | Google Cloud VertexAI (Gemini)                     |
| `VERTEXAI_LOCATION`         | Google Cloud VertexAI (Gemini)                     |
| `AWS_ACCESS_KEY_ID`         | Amazon Bedrock (Claude)                            |
| `AWS_SECRET_ACCESS_KEY`     | Amazon Bedrock (Claude)                            |
| `AWS_REGION`                | Amazon Bedrock (Claude)                            |
| `AWS_PROFILE`               | Amazon Bedrock (Custom Profile)                    |
| `AWS_BEARER_TOKEN_BEDROCK`  | Amazon Bedrock                                     |
| `AZURE_OPENAI_API_ENDPOINT` | Azure OpenAI models                                |
| `AZURE_OPENAI_API_KEY`      | Azure OpenAI models (optional when using Entra ID) |
| `AZURE_OPENAI_API_VERSION`  | Azure OpenAI models                                |
| `MOONSHOT_API_KEY`          | Moonshot                                           |
| `XAI_API_KEY`               | xAI                                                |

## Configuration & Behavior

| Variable | Description |
|----------|-------------|
| `CRUSH_GLOBAL_CONFIG` | Override the global config location |
| `CRUSH_GLOBAL_DATA` | Override the global data location |
| `CRUSH_DATA_DIR` | Override the per-project `.crush` directory |
| `CRUSH_CACHE_DIR` | Override the cache directory |
| `CRUSH_SKILLS_DIR` | Use this directory instead of the default global [skills](/integrations/skills) directories |
| `CRUSH_DISABLE_METRICS` | Set to `1` to opt out of [metrics](/advanced/metrics) |
| `DO_NOT_TRACK` | Set to `1` to opt out of metrics (convention) |
| `CRUSH_DISABLE_PROVIDER_AUTO_UPDATE` | Set to `1` to disable [provider auto-updates](/advanced/provider-updates) |
| `CATWALK_URL` | Override the [Catwalk](/advanced/provider-updates) provider catalog URL |
| `NERDFONT` | Force Nerd Font glyphs on or off, overriding [`option ui nerd-fonts`](/configuration/options#option-ui) |

## In crushrc

Crush exports `CRUSH_VERSION` into a `crushrc` while it runs, so the script can
[check which Crush is loading it](/configuration#config-versioning). It
holds the running version, or `devel` for local builds.

Variables a `crushrc` exports are set in Crush's own environment. See
[Environment variables](/configuration/options#environment-variables).

## Hooks

Hooks receive a separate set of `CRUSH_*` variables — see
[Input & Output](/integrations/hooks/input-output#environment-variables).

