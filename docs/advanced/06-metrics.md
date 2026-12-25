---
title: Metrics
summary: Crush can send pseudonymous usage metrics and crash reports. You can turn both off.
description: See what Crush sends in usage metrics and crash reports, how Hyper usage may be associated with your account, and how to opt out.
tags: Metrics, CRUSH_DISABLE_METRICS, DO_NOT_TRACK, Hyper
---

Crush records pseudonymous usage metrics (tied to a device-specific hash),
which maintainers rely on to inform development and support priorities. The
usage events include metadata such as provider and model names and token
counts. These events do not include prompts or responses.

When telemetry is enabled, Crush can also send crash reports to PostHog. They
include the error type and the formatted error or panic message, which can
contain local file paths or other text from the original error. The PostHog
SDK adds runtime metadata and can attach stack frames from the reporting code.

Details on exactly what’s collected are in the source code ([here](https://github.com/charmbracelet/crush/tree/main/internal/event)
and [here](https://github.com/charmbracelet/crush/blob/main/internal/llm/agent/event.go)).

Also, when you use Crush with [Hyper][hyper], your Crush usage metrics may
be associated with your Hyper account to help us improve the service and
diagnose issues. For more information, see [the Hyper Privacy Policy](https://hyper.charm.land/legal/privacy-policy).

To opt out of both usage metrics and crash reporting, set
`CRUSH_DISABLE_METRICS=1` in your environment or set it through your config:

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

You can also turn off both in your config:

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

