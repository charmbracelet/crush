---
title: Metrics
summary: Review what Crush collects, what it never records, and how to opt out.
description: Understand Crush pseudonymous usage metrics, device-based identifiers, Hyper account association, implementation references, and opt-outs through CRUSH_DISABLE_METRICS and DO_NOT_TRACK.
tags: Metrics, CRUSH_DISABLE_METRICS, DO_NOT_TRACK, Hyper
---

Crush records pseudonymous usage metrics (tied to a device-specific hash),
which maintainers rely on to inform development and support priorities. The
metrics include solely usage metadata; prompts and responses are NEVER
collected.

Details on exactly what’s collected are in the source code ([here](https://github.com/charmbracelet/crush/tree/main/internal/event)
and [here](https://github.com/charmbracelet/crush/blob/main/internal/llm/agent/event.go)).

Also, when you use Crush with [Hyper][hyper], your Crush usage metrics may 
be associated with your Hyper account to help us improve the service and
diagnose issues. For more information, see [the Hyper Privacy Policy](https://hyper.charm.land/legal/privacy-policy).

Either way, you can opt out of metrics collection at any time by setting 
the following  in your environment:

<code-group>

```bash title="crushrc"
export CRUSH_DISABLE_METRICS=1
```

```json title="crush.json"
{
  "env": {
    "CRUSH_DISABLE_METRICS": "1"
  }
}
```

</code-group>

Crush also respects the [`DO_NOT_TRACK`](https://donottrack.sh/) convention
which can be enabled via `export DO_NOT_TRACK=1`.

Or turn metrics off in your config:

<code-group>

```bash title="crushrc"
# crushrc
option metrics false
```

```json title="crush.json"
{
  "options": { "disable_metrics": true }
}
```

</code-group>

[hyper]: https://hyper.charm.land

