---
title: Provider Auto-Updates
summary: Crush keeps its provider and model catalog current by checking Catwalk automatically.
description: Learn how Crush auto-updates providers and models from Catwalk, how to point it elsewhere, disable it, or update manually.
tags: providers, models, catwalk, updates, configuration
---

When new providers or models are available, or when model metadata changes, Crush updates your local configuration automatically.

## Custom provider catalog

You can also override [Catwalk](https://github.com/charmbracelet/catwalk) default URL (for testing, using a fork).

You can do so by setting the `CATWALK_URL` environment variable. (e.g. `export CATWALK_URL=http://localhost:8000`)

## Disabling automatic provider updates

For those with restricted internet access, or those who prefer to work in
air-gapped environments, this might not be what you want, and this feature can
be disabled.

To disable automatic provider updates in your config:

<code-group>

```bash title="crushrc"
option provider-auto-update false
```

```json title="crush.json"
{
  "options": { "disable_provider_auto_update": true }
}
```

</code-group>

Or set the `CRUSH_DISABLE_PROVIDER_AUTO_UPDATE` environment variable:

```bash
export CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1
```

## Manually updating providers

Manually updating providers is possible with the `crush update-providers`
command:

```bash
# Update providers remotely from Catwalk.
crush update-providers

# Update providers from a custom Catwalk base URL.
crush update-providers https://example.com/

# Update providers from a local file.
crush update-providers /path/to/local-providers.json

# Reset providers to the embedded version, embedded at crush at build time.
crush update-providers embedded

# For more info:
crush update-providers --help
```
