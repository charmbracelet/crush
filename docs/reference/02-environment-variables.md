---
title: Environment Variables
summary: Set provider credentials and environment configuration before Crush starts.
description: Use top-level env configuration for provider authentication, shell expansion, and AWS profiles, with values that support both environment substitution and command execution.
tags: Environment Variables, env, AWS_PROFILE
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

