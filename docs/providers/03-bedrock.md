---
title: Amazon Bedrock
summary: Crush currently supports running Anthropic models through Bedrock, with caching disabled.
description: Run Anthropic models through Amazon Bedrock in Crush using an API key or the AWS credential chain, plus SSO session refresh.
tags: providers, bedrock, aws, anthropic, authentication
---

A Bedrock provider appears once Crush can find AWS credentials. You can
authenticate in one of two ways:

**API key.** Set `AWS_BEARER_TOKEN_BEDROCK` to a Bedrock API key. This is the
simplest option and never expires mid-session.

**AWS credential chain (SSO, profiles, access keys).** Configure AWS the usual
way with `aws configure` or `aws configure sso`. Crush picks up whatever the
AWS SDK credential chain resolves, including `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`
/ `AWS_SECRET_ACCESS_KEY`, or an SSO session. To select a specific profile,
set `AWS_PROFILE` in your shell (`AWS_PROFILE=myprofile crush`) or in your
config, with [`export` or the top-level `env`](/configuration/index#environment-variables).

## Refreshing SSO sessions

If you authenticate via AWS SSO, your session expires periodically. Set
`--aws-auth-refresh` (`aws_auth_refresh` in `crush.json`) to a command that
refreshes it. When Bedrock returns a credential error, Crush runs the command,
then retries the request in place (no duplicate messages, no manual restart):

<code-group>

```bash title="crushrc"
export AWS_PROFILE=my-sso-profile

provider add bedrock \
  --aws-auth-refresh "aws sso login --profile my-sso-profile"
provider add bedrock-europe \
  --aws-auth-refresh "aws sso login --profile my-eu-sso-profile"
```

```json title="crush.json"
{
  "env": {
    "AWS_PROFILE": "my-sso-profile"
  },
  "providers": {
    "bedrock": {
      "aws_auth_refresh": "aws sso login --profile my-sso-profile"
    },
    "bedrock-europe": {
      "aws_auth_refresh": "aws sso login --profile my-eu-sso-profile"
    }
  }
}
```

</code-group>

- `--aws-auth-refresh` / `aws_auth_refresh` — shell command run when AWS credentials expire (e.g. `aws sso login`)
