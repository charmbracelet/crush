---
title: Host applications
summary: Integrate Crush with an editor's theme, open files, cursor position, and host notes.
description: Set host palettes and syntax themes, transparent backgrounds, active files and line context, or deliver notes with the next prompt without starting a run or adding chat messages.
tags: Host applications, Theme, Host context, Notes
---

If you run Crush inside another program, like an editor with Crush in one of its
panes, these endpoints help the two work together.

### Theme

`POST /v1/workspaces/{id}/theme` gives Crush a theme from the host, so Crush can
match the editor's colors. Every client of the workspace switches to it.

```bash
curl --unix-socket "$sock" "http://crush/v1/workspaces/$ws/theme" -d '{
  "theme": {
    "name": "Tokyo Night",
    "base": "charmtone-panther",
    "palette": {"primary": "#7aa2f7", "bg_base": "#1a1b26"},
    "syntax": {"keyword": "#bb9af7", "literal_string": "#9ece6a"}
  }
}'
```

- `base` is a built-in or user theme that supplies every color you leave out. It
  defaults to `charmtone-panther`.
- `palette` uses the same keys as a
  [theme file](/configuration/themes#editing-themes), like `primary` and `bg_base`.
- `syntax` maps code highlighting tokens, like `keyword` and `literal_string`,
  to colors.
- `transparent`, if you set it, overrides the user's transparent background
  setting.
- `name` and `source` are only labels. Put your application's name in `source`.

Colors can be `#rgb`, `#rrggbb`, an ANSI color number from 0 to 255, or a
CharmTone color name. Unknown keys are ignored. An invalid color or an unknown
`base` gets a `400`, and the message says which one. Send `{"theme": null}` to
go back to Crush's own theme.

The server keeps the theme in memory only. Everyone gets a `host_theme` event
when it changes, and clients that connect later get the current theme as soon as
they open their event stream.

### Host context

`POST /v1/workspaces/{id}/host-context` tells the agent what the user has open
in the host:

```json
{
  "open_files": ["internal/server/server.go", "README.md"],
  "active_file": "internal/server/server.go",
  "line": 42
}
```

The agent gets this with every prompt, so when the user says "this file" or
"here", the agent knows what they mean. The TUI's file completions also list the
open files first. Send an empty body to clear it. The agent has to be set up
before you can set the context. Until then, this endpoint returns `400`.

### Notes

`POST /v1/workspaces/{id}/agent/sessions/{sid}/notes` leaves a note for the
agent:

```json
{ "text": "user did not like the edit." }
```

A note doesn't start a run and doesn't show up in the chat. The agent reads it
along with the next prompt in that session. Use it to tell the agent about
things the user did in the host since its last turn.
