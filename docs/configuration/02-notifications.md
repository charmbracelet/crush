---
title: Desktop notifications
summary: Get notified about permission requests and completed turns, even away from the terminal.
description: Choose native, OSC, bell, automatic, or disabled Crush notifications, including focus-state requirements and automatic OSC delivery over SSH.
tags: Desktop notifications, native, osc, bell, disabled
---

Crush pings your desktop when it needs you, so you can go do something else
while it works. It'll tell you when:

- a tool call is asking for permission, and
- the agent finishes its turn.

No more staring at the terminal willing it to finish. Go make coffee.

## When they fire

Only when you're actually away: notifications are sent when the terminal
window isn't focused _and_ your terminal supports reporting focus state. If
you're watching, Crush stays quiet.

## Choosing a style

<code-group>

```bash title="crushrc"
# crushrc
option notifications auto
```

```json title="crush.json"
{
  "options": { "notifications": "auto" }
}
```

</code-group>

Pick the one that suits you:

| Style | Behavior |
|-------|----------|
| `auto` | Native notifications locally, OSC over SSH when supported |
| `native` | Your OS's desktop notifications |
| `osc` | Terminal escape-sequence notifications — works over SSH |
| `bell` | The terminal bell. Old school. Still gets you. |
| `disabled` | Silence. You'll check on Crush when you're good and ready. |

