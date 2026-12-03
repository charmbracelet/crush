---
title: Desktop notifications
summary: Get notified about permission requests and completed turns, even away from the terminal.
description: Choose native, OSC, bell, automatic, or disabled Crush notifications, including focus-state requirements and automatic OSC delivery over SSH.
tags: Desktop notifications, native, osc, bell, disabled
---

Crush sends desktop notifications when a tool call requires permission and when
the agent finishes its turn. They're only sent when the terminal window isn't
focused _and_ your terminal supports reporting the focus state.

```bash
# Choose auto, native, osc, bell, or disabled.
option notifications disabled
```

`auto` uses native notifications locally and OSC notifications over SSH when
supported.

