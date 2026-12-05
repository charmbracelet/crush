---
title: CLI Reference
summary: The crush command offers non-interactive and day-to-day operations beyond the TUI.
description: Reference for the crush command and its subcommands, including server, logs, models, and update-providers.
tags: CLI Reference, commands, flags, update-providers
---

## `crush`

Run Crush in the current directory. Useful flags:

| Flag | Description |
|------|-------------|
| `--yolo` | Skip all permission prompts. Be very, very careful. |
| `--debug` | Enable debug logging |
| `--cwd <path>` | Set the working directory (also keys the shared [workspace](/advanced/sessions)) |

For how commands behave when client/server mode is enabled, see
[Commands](/reference/cli).

## `crush server`

Run Crush as a shared backend that multiple clients can attach to. See
[Client/Server Mode](/server) for how to start, stop, and address it,
the [Server API](/server/api) for its HTTP API, and
[Sharing a workspace across clients](/advanced/sessions) for how clients group
into workspaces.

## `crush logs`

Print or follow Crush's logs:

```bash
# Print the last 1000 lines
crush logs

# Print the last 500 lines
crush logs --tail 500

# Follow logs in real time
crush logs --follow
```

See [Logging](/advanced/logging) for more.

## `crush models`

List available models, in the same `<provider>/<id>` form used by the
[configuration commands](/providers/reference).

## `crush update-providers`

Update the provider and model catalog from
[Catwalk](/advanced/provider-updates):

```bash
crush update-providers              # from Catwalk
crush update-providers https://…    # from a custom URL
crush update-providers embedded     # reset to the built-in catalog
```

## More

Run `crush --help` (or any subcommand with `--help`) for the full list of
commands and flags.
