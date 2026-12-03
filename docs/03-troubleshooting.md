---
title: Troubleshooting
summary: Fix common Crush problems such as clipboard copy and paste not working.
description: Troubleshoot Crush clipboard and mouse selection issues, rule out your config with --clean, and find where Crush keeps its logs.
tags: troubleshooting, clipboard, logs, linux
---

## Why is clipboard copy and paste not working?

Installing an extra tool might be needed on Unix-like environments.

| Environment         | Tool                     |
| ------------------- | ------------------------ |
| Windows             | Native support           |
| macOS               | Native support           |
| Linux/BSD + Wayland | `wl-copy` and `wl-paste` |
| Linux/BSD + X11     | `xclip` or `xsel`        |

## Why can't I select text with my mouse?

Crush captures the mouse for clicks and scrolling. To let your terminal or tmux
handle selection and copy/paste instead, turn mouse capture off:

<code-group>

```bash title="crushrc"
option ui mouse false
```

```json title="crush.json"
{
  "options": { "tui": { "mouse": false } }
}
```

</code-group>

## Is my config causing this?

Start Crush with `--clean` to rule it out. It ignores all of your config,
plugins, skills, and context files for that run, and keeps nothing afterward.
It keeps you signed in, which may run your global plugins once at startup if
you're signed in to a provider one of them adds.
See [Starting clean](/configuration/index#starting-clean).

```bash
crush --clean
```

## Still stuck?

Logs are your friend: [Logging](/advanced/logging) covers `crush logs`,
`--follow`, and `--debug`.

Need help? We gotchu. You can find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)
