---
title: API Keys
summary: Connect your preferred cloud provider with a model picker or environment variable.
description: Find supported provider credential variables for Hyper, Anthropic, OpenAI, Gemini, OpenRouter, Bedrock, Vertex AI, Azure, and many more, plus Catwalk model catalog contribution details.
tags: API Keys, Environment Variable, Provider, By the Way
---

You can use Crush with many other providers such as Anthopic, OpenAI,
Gemini, OpenRouter and so on. Press <kbd>ctrl+l</kbd> to open the model picker,
choose the provider of your choice, and paste your API key.

That said, you can also set environment variables for preferred providers:

| Environment Variable        | Provider                                           |
| --------------------------- | -------------------------------------------------- |
| `HYPER_API_KEY`             | [Charm Hyper][hyper]                               |
| `ANTHROPIC_API_KEY`         | Anthropic                                          |
| `OPENAI_API_KEY`            | OpenAI                                             |
| `VERCEL_API_KEY`            | Vercel AI Gateway                                  |
| `GEMINI_API_KEY`            | Google Gemini                                      |
| `ZAI_API_KEY`               | Z.ai                                               |
| `ZHIPU_API_KEY`             | Zhipu Coding                                       |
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
| `AIHUBMIX_API_KEY`          | AIHubMix                                           |
| `ATLASCLOUD_API_KEY`        | Atlas Cloud                                        |
| `BASETEN_API_KEY`           | Baseten                                            |
| `CHUTES_API_KEY`            | Chutes                                             |
| `CORALBRICKS_API_KEY`       | CoralBricks                                        |
| `CORTECS_API_KEY`           | Cortecs                                            |
| `DEEPSEEK_API_KEY`          | DeepSeek                                           |
| `FIREWORKS_API_KEY`         | Fireworks                                          |
| `KIMI_CODING_API_KEY`       | Kimi Coding                                        |
| `NEBIUS_API_KEY`            | Nebius Token Factory                               |
| `NEURALWATT_API_KEY`        | Neuralwatt                                         |
| `PARETO_API_KEY`            | Pareto Inference                                   |
| `PIONEER_API_KEY`           | Pioneer                                            |
| `QINIUCLOUD_API_KEY`        | QiniuCloud                                         |
| `SCW_SECRET_KEY`            | Scaleway                                           |
| `VENICE_API_KEY`            | Venice AI                                          |

[hyper]: https://hyper.charm.land

Also note that Crush can support nearly any provider, including
[Local Models](/providers/local). For more info see
[Custom Providers](/providers/custom).

### By the Way

Is there a provider you’d like to see in Crush? Is there an existing model that needs an update?

Crush’s default model listing is managed in [Catwalk](https://github.com/charmbracelet/catwalk), a community-supported, open source repository of Crush-compatible models, and you’re welcome to contribute.

[![Catwalk Badge](https://github.com/user-attachments/assets/95b49515-fe82-4409-b10d-5beb0873787d)](https://github.com/charmbracelet/catwalk)
