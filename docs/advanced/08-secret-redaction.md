---
title: Secret Redaction
summary: Keep API keys, tokens, passwords, and private keys out of what the model sees.
description: Learn how Crush hides secrets found in tool output, shell commands, and attachments behind placeholders, what it detects, and how to turn it off with option secret-redaction or disable_secret_redaction.
tags: Secret Redaction, secrets, API keys, disable_secret_redaction, secret-redaction
---

When a tool reads or prints something that looks like a secret, Crush swaps
it for a placeholder before the model sees it. Reading a `.env` file, for
example, gives the model:

```text
[Crush hid 2 secret(s) in this output and replaced each with a [REDACTED:<kind>] placeholder. ...]

GITHUB_TOKEN=[REDACTED:github-token]
DATABASE_URL=postgres://app:[REDACTED:url-password]@localhost/app
LOG_LEVEL=debug
```

The note at the top tells the model that the values were hidden on purpose,
that the real ones are still on disk, and that it must not write the
placeholders back. The `write`, `edit`, and `multiedit` tools also refuse to
save a placeholder over a file that held the real value, so a file can't
lose its secrets by accident.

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
option secret-redaction false
```

```json title="crush.json"
{
  "options": { "disable_secret_redaction": true }
}
```

</code-group>
