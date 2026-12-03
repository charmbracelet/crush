---
title: Metrics
summary: Crush collects pseudonymous usage metrics that maintainers use to guide development, and you can opt out.
description: See what pseudonymous usage metrics Crush collects, why, and how to opt out with option metrics, CRUSH_DISABLE_METRICS, or DO_NOT_TRACK.
tags: metrics, privacy, telemetry, opt-out
---

Crush records pseudonymous usage metrics (tied to a device-specific hash),
which maintainers rely on to inform development and support priorities. The
metrics include solely usage metadata; prompts and responses are NEVER
collected.

Details on exactly what's collected are in the source code ([here](https://github.com/charmbracelet/crush/tree/main/internal/event)
and [here](https://github.com/charmbracelet/crush/blob/main/internal/llm/agent/event.go)).

When you use Crush with [Hyper](https://hyper.charm.land), your Crush usage
metrics may be associated with your Hyper account to help improve the service
and diagnose issues. For more information, see
[the Hyper Privacy Policy](https://hyper.charm.land/legal/privacy-policy).

You can opt out of metrics collection at any time by setting the following in
your environment:

```bash
export CRUSH_DISABLE_METRICS=1
```

Crush also respects the [`DO_NOT_TRACK`](https://donottrack.sh/) convention
which can be enabled via `export DO_NOT_TRACK=1`.

Or turn metrics off in your config:

<code-group>

```bash title="crushrc"
option metrics false
```

```json title="crush.json"
{
  "options": { "disable_metrics": true }
}
```

</code-group>
