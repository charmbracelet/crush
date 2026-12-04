---
title: Vertex AI
summary: Vertex AI will appear in the list of available providers when VERTEXAI_PROJECT and VERTEXAI_LOCATION are set.
description: Use Google Vertex AI models in Crush by setting VERTEXAI_PROJECT and VERTEXAI_LOCATION and authenticating with gcloud.
tags: providers, vertex-ai, google-cloud, gemini, authentication
---

You will also need to be authenticated:

```bash
$ gcloud auth application-default login
```

To add specific models to the configuration, configure as such:

<code-group>

```bash title="crushrc"
# Authentication still comes from gcloud and the VERTEXAI_* env vars.
provider add vertexai

model add vertexai/claude-sonnet-4@20250514 \
  --name "VertexAI Sonnet 4" \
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
    "vertexai": {
      "models": [
        {
          "id": "claude-sonnet-4@20250514",
          "name": "VertexAI Sonnet 4",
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
