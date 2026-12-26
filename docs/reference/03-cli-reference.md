---
title: CLI Reference
summary: The crush command offers non-interactive and day-to-day operations beyond the TUI.
description: Reference for the crush command and its subcommands, including server, acp, logs, dirs, session vacuum, models, and update-providers.
tags: CLI Reference, commands, flags, dirs, session vacuum, update-providers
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
| `--plugin <path>` | Load one more [Lua plugin](/plugins/lua) for this run, from a file or a folder (repeatable) |
| `--set <plugin.setting=value>` | Change a setting of a Lua plugin for this run (repeatable) |

`--plugin` and `--set` work for `crush run` too. They have no effect with a
[server](/server), which runs the plugins itself.

For how commands behave when client/server mode is enabled, see
[Commands](/reference/cli).

## `crush server`

Run Crush as a shared backend that multiple clients can attach to. See
[Client/Server Mode](/server) for how to start, stop, and address it,
the [Server API](/server/api) for its HTTP API, and
[Sharing a workspace across clients](/advanced/sessions) for how clients group
into workspaces.

## `crush acp`

Run Crush as an [Agent Client Protocol](https://agentclientprotocol.com) agent
for editors such as Zed and JetBrains IDEs. The editor starts it and talks to
it over stdin and stdout, and each thread in the editor is a Crush session of
the project the editor has open. In Zed's `settings.json`:

```json
{
  "agent_servers": {
    "Crush": {
      "type": "custom",
      "command": "crush",
      "args": ["acp"]
    }
  }
}
```

JetBrains IDEs read the same `agent_servers`, without `type`, from
`~/.jetbrains/acp.json`. Add flags such as `--normal` or `--yolo` to `args` to
pick the permission mode. Stdout carries the protocol alone: logs go to Crush's
log file, and with `--debug` to stderr too. Sign in with `crush login`, or
from an editor that can run Crush in a terminal, which runs
`crush acp login <platform>`. In
[client/server mode](../server/index.md), `crush acp` works through the
server, so the editor's threads share the project with the TUI windows on it.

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

## `crush plugin`

Install [plugins](/plugins/index) from GitHub, update them, and check your own.

```bash
crush plugin install example/crush-plugins  # add @v1.2.3 for a branch, tag, or commit
crush plugin update                         # everything, or name a repository
crush plugin list                           # what's installed, and at which commit
crush plugin trust example/crush-plugins    # accept edited files as they are now
crush plugin uninstall example/crush-plugins
crush plugin check ./hello.lua              # does this plugin load?
```

`crush plugin check` loads Lua plugins the way Crush does when it starts. It says
what each of them adds, or why it doesn't load, and exits with 1 then. Without an
argument, it checks every plugin that Crush would load in this directory.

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
