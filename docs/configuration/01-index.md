---
title: Configuration
summary: Crush is configured with Bash via a set of Crush-specific builtin commands.
description: Configure Crush with Bash-based crushrc files, understand where config lives, and learn about legacy JSON support.
tags: configuration, crushrc, bash, environment-variables, json
---

<callout type="note">
Crush can configure itself via a builtin config skill. That is to say,
can generally just tell Crush want you want to configure using natural
language.

If you're migrating from the old JSON format, you can also ask Crush to
convert the config for you.
</callout>

Crush runs great with no configuration. That said, if you do need or want to
customize Crush, you can, with a `crushrc`.

Crush is configured with Bash via a set of Crush-specific builtin commands. By
default, global config lives at `~/.config/crush/crushrc` on Unix-like systems
and `%USERPROFILE%\.config\crush\crushrc` on Windows. It works like a `.bashrc`:
it runs when Crush starts and configures the agent.

<code-group>

```bash title="crushrc"
# Add Ollama.
provider add ollama --type ollama --base-url "http://localhost:11434/v1"

# Register a model on Ollama.
model add ollama/llama3.3 --name "Llama 3.3" --context-window 128000

# Auto-approve some tools.
permissions allow view edit

# Add an MCP server, with a GitHub API token stored in 1Password.
mcp add github \
  --type http \
  --url "https://api.github.com/mcp/" \
  --header Authorization "Bearer $(op read 'op://my-secret-key')"
```

```json title="crush.json"
{
  "providers": {
    "ollama": {
      "type": "ollama",
      "base_url": "http://localhost:11434/v1",
      "models": [
        { "id": "llama3.3", "name": "Llama 3.3", "context_window": 128000 }
      ]
    }
  },
  "permissions": { "allowed_tools": ["view", "edit"] },
  "mcp": {
    "github": {
      "type": "http",
      "url": "https://api.github.com/mcp/",
      "headers": {
        "Authorization": "Bearer $(op read 'op://my-secret-key')"
      }
    }
  }
}
```

</code-group>

Since it's Bash, so you can use logic, `source` other files, and so on. It's
really handy.

```bash
# Change config based on the machine you're on.
if [[ $HOSTNAME == "babysquid" ]]; then
    option skill-path "$HOME/squid-skills"
fi

# Load some extra config
source "$XDG_CONFIG_HOME/squid-config.sh"

# Get API keys from your password manager.
provider add my-secret-provider \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --api-key "$(op read my-secret-key)"
```

Because Crush has a native, built-in Bash interpreter, Bash-based config works
identically across all platforms, including Windows.

## Why Bash?

Two reasons:

1. Crush ships with a first-class Bash interpreter, so we get the logic for
   free.
2. Ultimately, Crush needs to be able to configure itself, and command-based
   config allows both users and the agent to use the same tools.

## What about JSON?

JSON is still supported but is deprecated and, while it's supported, it won't
be receiving new features. For more see [Legacy JSON](#legacy-json).

## Config versioning

Not breaking the config API is really important to us! That said, you can
target specific Crush versions with `$CRUSH_VERSION`, which Crush exports into
the script while it runs:

```bash
if [[ ${CRUSH_VERSION#v} == 0.85.* ]]; then
    option debug true
fi
```

Leave the pattern unquoted: a quoted pattern is compared literally and never
matches. Some builds report the version with a leading `v`, which
`${CRUSH_VERSION#v}` strips. Local development builds report `devel`.

## How a crushrc runs

A `crushrc` runs top to bottom, like any shell script. Each builtin
(`provider`, `model`, `mcp`, `lsp`, `hook`, `permissions`, `option`) records a
piece of config as it runs, so later lines win, and `remove`, `rm`, and
`option reset` act on whatever was set before them.

- The script runs in the directory that holds it, so relative paths in
  `source` and `$(...)` resolve against the config file, not against where you
  launched Crush.
- Values are expanded once, by Bash. A single-quoted `'$FOO'` stays the
  literal text `$FOO`.
- A builtin given an unknown flag or an invalid value stops the script, and
  the config fails to load with that error rather than loading half a config.
- A script gets 30 seconds to finish. One that hangs, say on a `$(...)` that
  waits for input, is stopped and reported.

## Security

Just like `crush.json`, `crushrc` is a trusted file. Guard it carefully and
don't download random configs without reading them first.

Both formats run with your shell privileges before the UI appears: a
`crushrc` runs in full, and any `$(...)` in a `crush.json` runs at load time.
That includes project configs, so don't launch Crush in a directory whose
`crushrc` or `crush.json` you haven't read. [Plugins](/plugins/index) are
trusted code in the same way.

## Where config lives

Crush looks for config in the following places, with lower numbers taking
precedence:

| Priority | Unix-like                        | Windows                               |
| -------- | -------------------------------- | ------------------------------------- |
| 1        | `./.crushrc`                     | `.\.crushrc`                          |
| 2        | `./crushrc`                      | `.\crushrc`                           |
| 3        | `$XDG_CONFIG_HOME/crush/crushrc` | `%USERPROFILE%\.config\crush\crushrc` |

Project config is looked up in the working directory and each parent directory
up to the root of the Git repository you're in (outside a repository, only the
working directory), with the closest one winning.
On Windows, `%XDG_CONFIG_HOME%\crush\crushrc` is used instead of the
`%USERPROFILE%` path when `XDG_CONFIG_HOME` is set. On Unix-like systems, a
system-wide `/etc/crush/crush.json` is read too, below everything else.

Legacy JSON uses `.crush.json` / `crush.json` in the same directories as the
above. Everything found is merged, with project settings overriding global ones
and `crushrc` overriding JSON in the same directory. If a folder has both, they
merge and Crush logs a warning.

Data directories (`~/.local/share/crush` on Unix-like systems and
`%LOCALAPPDATA%\crush` on Windows) contain machine-owned JSON state. Crush does
not discover or execute a `crushrc` from those locations.

<callout type="note">
Crush also stores ephemeral data, such as application state, in `crush.json`:
`$XDG_DATA_HOME/crush/crush.json` (`~/.local/share/crush/crush.json` by
default) on Unix-like systems and `%LOCALAPPDATA%\crush\crush.json` on
Windows. This is application state, and should not be edited by hand.
</callout>

Crush respects the [XDG Base Directory Specification][xdg], so your paths
may differ depending on your `XDG_CONFIG_HOME` value.

[xdg]: https://specifications.freedesktop.org/basedir-spec/basedir-spec-latest.html

<callout type="note">
You can override the user and data config locations by setting:

- `CRUSH_GLOBAL_CONFIG`
- `CRUSH_GLOBAL_DATA`
- `CRUSH_DATA_DIR` (overrides the per-project `.crush` directory)
</callout>

### Starting clean

Wondering whether your setup is the problem? `crush --clean` starts Crush
without reading any of the above: no system, global, or project config, no
plugins, skills, context files such as `AGENTS.md`, or custom commands, and no
saved sessions. Crush keeps its config and data in a scratch directory for that
run, so onboarding and anything else it saves are discarded when it exits, and
it writes nothing into the project.

```bash
crush --clean
```

You stay signed in: the API keys and logins you saved are carried over, and a
login Crush renews is saved back so your other sessions keep working. A login
to a provider that a plugin adds needs that plugin's provider, so when you have
one Crush runs your global plugins once at startup to find it, and uses
nothing else they set. API keys and credentials from the environment still
work, and `.gitignore` and `.crushignore` files still hide what they hide.
`--clean` can't be combined with `--data-dir`, `--host`, `--session`, or
`--continue`.

## Environment variables

Variables you `export` in a `crushrc` are set in Crush's environment when it
starts, before providers are configured. In `crush.json`, the top-level `env`
object does the same. This is useful for variables that affect provider
authentication (e.g. the AWS SDK credential chain) without wrapping the
`crush` command in a shell script or exporting them in your shell profile:

<code-group>

```bash title="crushrc"
export AWS_PROFILE=my-sso-profile
```

```json title="crush.json"
{
  "env": {
    "AWS_PROFILE": "my-sso-profile"
  }
}
```

</code-group>

Only variables the script exports or changes count; the environment Crush
inherited is left alone. Anything a sourced script exports comes along too. To
override it, export again after the `source`; the last assignment wins, as in
any shell.

In `crush.json`, values support the same `$VAR` and `$(command)` expansion as
other config fields, so you can reference existing environment variables or
shell out for a value.

## Command Reference

The sections below read like CLI help. Entity commands use `add` to create or
update something and `remove` (or `rm`) to delete it. Booleans accept
`true/false/1/0/yes/no`, in any case.

```text
Available Commands:
  provider      Manage model providers
  model         Manage models and model selection
  mcp           Manage MCP servers
  lsp           Manage language servers
  hook          Manage hooks
  permissions   Configure tool permissions
  option        Configure general Crush behavior
```

Detailed references live on their own pages:

| Command       | Where                                                       |
| ------------- | ----------------------------------------------------------- |
| `provider`    | [Providers](/providers/reference#provider)                  |
| `model`       | [Models](/providers/reference#model)                        |
| `mcp`         | [MCPs](/integrations/mcps#command-reference)                |
| `lsp`         | [LSPs](/integrations/lsps#command-reference)                |
| `hook`        | [Hooks](/integrations/hooks/execution#managing-hooks)       |
| `permissions` | [Permissions](/configuration/permissions#command-reference) |
| `option`      | [Options](/configuration/options)                           |

Plugins use the same builtins, plus a few of their own for signing in to
providers, adding agent tools, and adding widgets, scheduled jobs, and command
palette entries. See [Plugins](/plugins/index).

## Composing configs

Because it's Bash, a shared base config is just a `source`:

```bash
# Unix-like: ~/.config/crush/crushrc
# Windows:   %USERPROFILE%\.config\crush\crushrc
source ~/team/crush-base.sh    # sets up providers, a few skills

# …but on this machine, drop a skill path the base added and add my own.
option reset skill-path
option skill-path ~/my/skills
```

`remove`, `rm`, and `option reset` all act on whatever was set earlier in the
script or pulled in via `source`. Later lines win, just like a shell.

## Legacy JSON

`crush.json` is the original format and is now deprecated. We plan to support
it for the foreseeable future, but new configuration options will only be added
to Bash-based config.

```jsonc
{
    "$schema": "https://charm.land/crush.json",
    "providers": {
        "anthropic": { "api_key": "$ANTHROPIC_API_KEY" },
    },
    "models": {
        "large": {
            "provider": "anthropic",
            "model": "claude-sonnet-4-20250514",
        },
    },
    "permissions": { "allowed_tools": ["view", "ls", "grep"] },
}
```

For a full reference, see the [JSON schema](https://charm.land/crush.json).

In JSON, only selected string fields (API keys, URLs, MCP/LSP commands and args,
headers) are shell-expanded at load time. In `crushrc` there's no such list —
it's all just Bash.

Both formats are trusted code: they run with your shell privileges before the UI
appears. Don't launch Crush in a directory whose config you haven't read.
