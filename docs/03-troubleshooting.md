---
title: Q&A
summary: Fix common Crush problems such as clipboard copy and paste not working.
description: Troubleshoot Crush clipboard copy and paste issues and mouse selection, rule out your config with --clean, and find where Crush keeps its logs.
tags: troubleshooting, clipboard, logs, linux, clean
---

## Why is clipboard copy and paste not working?

Installing an extra tool might be needed on Unix-like environments.

| Environment         | Tool                     |
| ------------------- | ------------------------ |
| Windows             | Native support           |
| macOS               | Native support           |
| Linux/BSD + Wayland | `wl-copy` and `wl-paste` |
| Linux/BSD + X11     | `xclip` or `xsel`        |

## How do I paste an image from the clipboard?

Copy an image (for example a screenshot), then paste it into the prompt. Crush
attaches it and sends it to the model with your message. This needs a model
that supports images.

- Your terminal's paste shortcut (`cmd+v`, `ctrl+shift+v`) attaches an image
  when the clipboard holds only an image.
- `ctrl+v` always reads the clipboard itself, which helps in terminals that do
  not forward an image-only paste. It attaches an image, and pastes text or a
  copied image file path as usual.

If nothing is attached, check that:

- the current model supports images, since Crush shows a warning when it does
  not;
- the clipboard tool from the table above is installed on Linux/BSD;
- you are not in an SSH session, which cannot read your local clipboard;
- the image is under 5 MB and is a PNG, JPEG, GIF, or WebP.

## Why can't I select text with my mouse?

Crush captures the mouse for clicks and scrolling. To let your terminal or tmux
handle selection and copy/paste instead, turn mouse capture off:

<code-group>

```bash title="crushrc"
# crushrc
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
See [Starting clean](/configuration#starting-clean).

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
