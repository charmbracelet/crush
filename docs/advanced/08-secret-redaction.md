---
title: Secret Redaction
summary: Keep API keys, tokens, passwords, and private keys out of what the model sees.
description: Learn how Crush hides secrets found in tool output, shell commands, and attachments behind placeholders, what it detects, and how to turn it off with option redact-secrets or redact_secrets.
tags: Secret Redaction, secrets, API keys, redact_secrets, redact-secrets
---

When a tool reads or prints something that looks like a secret, Crush swaps
it for a placeholder before the model sees it. Reading a `.env` file, for
example, gives the model:

```text
[Crush hid 2 secret(s) in this output and replaced each with a [REDACTED:<kind>#<id>] placeholder. ...]

GITHUB_TOKEN=[REDACTED:github-token#3f9a1c]
DATABASE_URL=postgres://app:[REDACTED:url-password#b07e52]@localhost/app
LOG_LEVEL=debug
```

The note at the top tells the model that the values were hidden on purpose
and that the real ones are still on disk. The ID stands for the secret's
value, so the model can still edit text around a secret: when it copies a
placeholder into the `write`, `edit`, or `multiedit` tool, Crush writes the
real value back in its place. These tools refuse a placeholder that stands
for no secret in the file being changed, so a file can't lose its secrets by
accident. An ID reveals nothing about a secret but whether it matches
another, and IDs change each time Crush starts.

## What is hidden

- API keys and tokens with a known shape, such as those from OpenAI,
  Anthropic, GitHub, GitLab, AWS, Google, Slack, Stripe, Hugging Face, npm,
  PyPI, SendGrid, DigitalOcean, Groq, xAI, Replicate, Shopify, and Linear
- Private keys (PEM blocks), JWTs, bearer and basic auth headers, passwords
  in URLs, Docker registry logins, and `.netrc` passwords
- Values assigned to names like `password`, `secret`, `token`, `api_key`, or
  `access_key`, as in `.env`, JSON, YAML, and source files. Code that only
  names a secret, like `token := cfg.Token`, is left alone.

## Where it applies

- The output of every tool, for the main agent and subagents alike,
  including MCP tools and tool errors
- The tool output the session keeps and the UI shows, including live bash
  output
- Background job reports
- Commands you run with `!` and their output
- Text files you attach to a prompt

Secrets stay as they are in your files and environment. Only what Crush
shows and sends changes.

## Turning it off

Detection is a set of patterns, so it can miss a secret in an unusual format
or hide a value that isn't one. To send everything as is:

<code-group>

```bash title="crushrc"
option redact-secrets false
```

```json title="crush.json"
{
  "options": { "redact_secrets": false }
}
```

</code-group>
