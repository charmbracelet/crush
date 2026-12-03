---
title: Troubleshooting
summary: Fix common Crush problems such as clipboard copy and paste not working.
description: Troubleshoot Crush clipboard copy and paste issues and find where Crush keeps its logs.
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

## Still stuck?

Logs are your friend: [Logging](/advanced/logging) covers `crush logs`,
`--follow`, and `--debug`.

Need help? We gotchu. You can find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)
