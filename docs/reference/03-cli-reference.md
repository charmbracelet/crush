---
title: CLI Reference
summary: The crush command offers non-interactive and day-to-day operations beyond the TUI.
description: Reference for the crush command and its subcommands, including server, logs, dirs, session vacuum, models, keybinds, and update-providers.
tags: CLI Reference, commands, flags, dirs, session vacuum, keybinds, update-providers
---

## `crush`

Run Crush in the current directory. Useful flags:

| Flag | Description |
|------|-------------|
| `-y`, `--yolo` | Skip permission prompts and block dangerous commands. Use `-yy` or `--sysadmin` to allow those too. Be very, very careful. |
| `-yy`, `--sysadmin` | Skip permission prompts and allow dangerous commands too. Be very, very careful. |
| `--normal` | Ask for permission again, overriding a `yolo` or `sysadmin` `default_mode`. |
| `-d`, `--debug` | Enable debug logging |
| `-c`, `--cwd <path>` | Set the working directory (also keys the shared [workspace](/advanced/sessions)) |
| `-D`, `--data-dir <path>` | Use a custom Crush data directory |
| `-C`, `--continue` | Continue the most recent session |
| `-s`, `--session <id>` | Continue a previous session by ID |
| `-H`, `--host <address>` | Connect to a specific Crush [server](/server) |
| `--clean` | Start without reading any config, plugins, skills, context files, custom commands, or saved sessions |
| `--prompt <name=path>` | Replace a built-in [prompt](/configuration/prompts) for this run (repeatable) |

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

## `crush dirs`

Show where Crush stores its configuration and data, including any
project-level config files found from the current directory up to the project
root:

```bash
crush dirs
```

## `crush session vacuum`

Shrink the project's database. Deleting a session frees its space on disk
shortly after, but a database created by an older version of Crush can't do that
until it is rewritten once, which this command does:

```bash
crush session vacuum
```

The rewrite can take a while on a large database and needs enough free disk
space for a copy of it. Run it while no other Crush is using the project; it
refuses to run while a Crush server owns the project's data directory.

## `crush models`

List available models, in the same `<provider>/<id>` form used by the
[configuration commands](/providers/reference).

## `crush keybinds`

List every [keybind](/configuration/keybinds) with its current and default
keys:

```bash
crush keybinds                     # everything
crush keybinds --category models   # one category
crush keybinds --action accept     # one action, in every category
crush keybinds --changed           # only what the config changed
crush keybinds --json              # machine-readable
crush keybinds check               # validate the config without starting Crush
```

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
