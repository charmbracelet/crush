---
title: Metrics
summary: Crush can send pseudonymous usage metrics and crash reports. You can turn both off.
description: See what Crush sends in usage metrics and crash reports and how to opt out with option metrics, CRUSH_DISABLE_METRICS, or DO_NOT_TRACK.
tags: metrics, privacy, telemetry, opt-out
---

Crush records pseudonymous usage metrics tied to a device-specific hash, which
maintainers use to guide development and support priorities. Usage events
contain metadata such as provider and model names and token counts.

When telemetry is enabled, Crush can also send crash reports to PostHog. These
reports contain the error type and the formatted error or panic message. That
message can contain local file paths or other text from the original error. The
PostHog SDK adds runtime metadata and can attach stack frames from the reporting
code.

Details on exactly what's collected are in the source code ([here](https://github.com/charmbracelet/crush/tree/main/internal/event)
and [here](https://github.com/charmbracelet/crush/blob/main/internal/llm/agent/event.go)).

When you use Crush with [Hyper](https://hyper.charm.land), your Crush usage
metrics may be associated with your Hyper account to help improve the service
and diagnose issues. For more information, see
[the Hyper Privacy Policy](https://hyper.charm.land/legal/privacy-policy).

You can turn off usage metrics and crash reporting by setting the following in
your environment:

```bash
export CRUSH_DISABLE_METRICS=1
```

Crush also respects the [`DO_NOT_TRACK`](https://donottrack.sh/) convention
which can be enabled via `export DO_NOT_TRACK=1`.

Or turn telemetry off in your config:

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
