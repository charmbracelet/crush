---
title: Local Models
summary: Crush can auto-discover models from local providers such as llama.cpp, LM Studio, Ollama, Unsloth, and LiteLLM.
description: Run local models in Crush with Ollama, llama.cpp, LM Studio, Unsloth, or LiteLLM, with automatic model discovery and manual overrides.
tags: providers, local-models, ollama, llama-cpp, lm-studio, unsloth
---

Add a custom provider with `type` set to `llamacpp`, `omlx`, `lmstudio`, `litellm`, `ollama`, or `unsloth` and leave out the models list. Crush will populate the model list automatically.

<code-group>

```bash title="crushrc"
# Piece of cake.
provider add ollama \
  --name Ollama \
  --type ollama \
  --base-url "http://localhost:11434/v1/"
```

```json title="crush.json"
{
  "providers": {
    "ollama": {
      "name": "Ollama",
      "type": "ollama",
      "base_url": "http://localhost:11434/v1/"
    }
  }
}
```

</code-group>

For llama.cpp (`llama-server`), point at the server's base URL:

<code-group>

```bash title="crushrc"
provider add llamacpp \
  --name "llama.cpp" \
  --type llamacpp \
  --base-url "http://localhost:2222"
```

```json title="crush.json"
{
  "providers": {
    "llamacpp": {
      "name": "llama.cpp",
      "type": "llamacpp",
      "base_url": "http://localhost:2222"
    }
  }
}
```

</code-group>

For [Unsloth](https://unsloth.ai/docs/basics/api) (Desktop or `unsloth run`),
point at the server. An API key created in **Settings → API** is optional —
Unsloth also answers unauthenticated requests:

<code-group>

```bash title="crushrc"
provider add unsloth \
  --name Unsloth \
  --type unsloth \
  --base-url "http://localhost:8888/v1/"
# API key optional: --api-key "sk-unsloth-..."
```

```json title="crush.json"
{
  "providers": {
    "unsloth": {
      "name": "Unsloth",
      "type": "unsloth",
      "base_url": "http://localhost:8888/v1/"
    }
  }
}
```

</code-group>

## Manual Model Configuration

You can still list models explicitly. User-defined models always take
precedence over discovered ones, and any fields you set won't be overwritten
by auto-discovery. Auto discovery runs for any custom provider with a base URL
and an empty model list. If you pass `--discover-models true`
(`"discover_models": true` in `crush.json`), it also runs when you've listed
models, and merges the found models with your hand-configured ones.
`--discover-models false` turns discovery off.

<code-group>

```bash title="crushrc"
provider add ollama \
  --name Ollama \
  --type ollama \
  --base-url "http://localhost:11434/v1/" \
  --discover-models true

model add ollama/qwen3:30b \
  --name "Qwen 3 30B" \
  --context-window 256000 \
  --default-max-tokens 20000
```

```json title="crush.json"
{
  "providers": {
    "ollama": {
      "name": "Ollama",
      "type": "ollama",
      "base_url": "http://localhost:11434/v1/",
      "discover_models": true,
      "models": [
        {
          "id": "qwen3:30b",
          "name": "Qwen 3 30B",
          "context_window": 256000,
          "default_max_tokens": 20000
        }
      ]
    }
  }
}
```

</code-group>

The `--discover-models true` flag merges discovered models with the one above;
your explicit model fields win on conflicts.
