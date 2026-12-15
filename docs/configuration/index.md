---
title: Configuration
summary: Configure Crush with executable Bash, simple file precedence, and optional legacy JSON.
description: Learn Crush configuration with crushrc, global and project paths, security rules, environment expansion, sourced configs, command references, state locations, and deprecated JSON compatibility.
tags: Configuration, Config, crushrc, Legacy JSON
---

<callout type="note">
Crush ships with a builtin skill for configuring itself. Most of the time
you can just tell what you want it to configure and it will get the job done.
</callout>

Crush runs great with no configuration. That said, if you do need or want to
customize Crush, you can, with a `crushrc`.

A `crushrc` is just Bash with some Crush-specific builtins. It’s a lot like
a `.bashrc`, just for your Crush. Because Crush has a native, built-in Bash
interpreter, Bash-based config works identically across all platforms, including
Windows.

For example:

```bash
# Add Ollama.
provider add ollama --type ollama --base-url "http://localhost:11434/v1"

# Register a model on Ollama.
model add ollama/llama3.3 --name "Llama 3.3" --context-window 128000

# Auto-approve some tools.
permissions allow view edit

# Include some other file on a specific machine.
if [[ $HOSTNAME == "babysquid" ]]; then
    source ~/my-stuff/babysquid.sh
fi

# Add an MCP server, with a GitHub API token stored in 1Password.
mcp add github \
  --type http \
  --url "https://api.github.com/mcp/" \
  --header Authorization "Bearer $(op read 'op://my-secret-key')"
```

Configuration can be added either local to the project itself, or globally,
with the following priority:

| Priority | Unix-like                 | Windows                               |
| -------- | ------------------------- | ------------------------------------- |
| 1        | `./.crushrc`              | `.\.crushrc`                          |
| 2        | `./crushrc`               | `.\crushrc`                           |
| 3        | `~/.config/crush/crushrc` | `%USERPROFILE%\.config\crush\crushrc` |

(Crush respects the [XDG Base Directory Specification][xdg], so your paths
may differ depending on your `XDG_CONFIG_HOME` value. Data directories such as
`~/.local/share/crush` and `%LOCALAPPDATA%\crush` contain JSON state only; Crush
does not execute a `crushrc` from them.)

[xdg]: https://specifications.freedesktop.org/basedir-spec/basedir-spec-latest.html

What about the old JSON format? It’s still supported, but it should be
considered deprecated. See: [the config docs](/configuration) for details.

<callout type="note">
You can override the user and data config locations by setting:

- `CRUSH_GLOBAL_CONFIG`
- `CRUSH_GLOBAL_DATA`
- `CRUSH_DATA_DIR` (overrides the per-project `.crush` directory)
</callout>

As an additional note, Crush also stores ephemeral data, such as application
state, in one additional location. This is state and should not be edited by
hand, nor should it be considered configuration.

```bash
# Unix
$HOME/.local/share/crush/crush.json

# Windows
%LOCALAPPDATA%\crush\crush.json
```

#### A note on security

Both `crushrc` and `crush.json` are trusted code; `crushrc` runs in a full
shell, and any `$(...)` in `crush.json` runs at load time. Don't launch Crush
in a directory whose config you haven't reviewed, and don't randomly `source`
files from the internet into your config.

<callout type="note">
Crush can configure itself via a builtin config skill. That is to say,
can generally just tell Crush want you want to configure using natural
language.

If you're migrating from the old JSON format, you can also ask Crush to
convert the config for you.
</callout>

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

# Add an MCP server
mcp add github \
  --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GITHUB_TOKEN"
```

```json title="crush.json"
{
  "providers": {
    "ollama": {
      "type": "ollama",
      "base_url": "http://localhost:11434/v1",
      "models": [
        {
          "id": "llama3.3",
          "name": "Llama 3.3",
          "context_window": 128000
        }
      ]
    }
  },
  "mcp": {
    "github": {
      "type": "http",
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": {
        "Authorization": "Bearer $GITHUB_TOKEN"
      }
    }
  },
  "permissions": {
    "allowed_tools": [
      "view",
      "edit"
    ]
  }
}
```

</code-group>

Since it’s Bash, so you can use logic, `source` other files, and so on. It’s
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
target specific Crush versions with `$CRUSH_VERSION`:

```bash
if [[ ${CRUSH_VERSION#v} == 0.85.* ]]; then
    option debug true
fi
```

Leave the pattern unquoted: a quoted pattern is compared literally and never
matches. Some builds report the version with a leading `v`, which
`${CRUSH_VERSION#v}` strips. Local development builds report `devel`.

## Security

Just like `crush.json`, `crushrc` is a trusted file. Guard it carefully and
don't download random configs without reading them first.

### Project config trust

Crush can load project-level configuration from the repository you're working
in: `crush.json`, `crushrc`, and plugin scripts in `.crush/plugins`. Because
these files can run shell commands and define providers, MCP servers, hooks,
and other settings that affect how Crush operates, Crush verifies trust before
loading them.

When Crush encounters a project config it has not seen before (or one that has
changed since the last decision), it shows a **trust screen** asking whether
you trust the file. Your answer is remembered as a SHA-256 hash of the file's
contents:

- **Trust**: the config loads silently on subsequent runs until it changes.
- **Reject**: the config is excluded without asking again until it changes. A
  modified config is treated as new and triggers the prompt once more.

Until you decide, the config is not loaded. `crush run` never prompts: it skips
untrusted project configs and prints a warning for each one, so scripts and CI
never hang waiting for input.

To revisit a previous decision, open the command palette (`ctrl+p`):

- **Trust this config?** clears rejection decisions for the project configs
  and asks the question again.
- **Don't trust** clears trust decisions for the project configs and asks the
  question again.

Trust decisions are stored in `~/.local/share/crush/trusted_configs.json`.

#### Disabling project configs entirely

To treat every project as untrusted (useful for shared machines or managed
fleets), set `trust_project_configs` to `false`. Crush then ignores the
project's configs and plugins without asking, and also skips the project's
context files (such as `AGENTS.md`), its skills, and automatic LSP startup.

The setting is read before any project file is loaded, so it only counts in
places a project cannot change: the `CRUSH_TRUST_PROJECT_CONFIGS` environment
variable, or a global JSON config (the user `crush.json`, or
`/etc/crush/crush.json` on Unix-like systems). It is not read from a
`crushrc`, because deciding must not run any shell. A project config cannot
turn it back on.

<code-group>

```bash title="Environment"
export CRUSH_TRUST_PROJECT_CONFIGS=false
```

```json title="crush.json"
{
  "options": {
    "trust_project_configs": false
  }
}
```

</code-group>

On Windows, which has no system-wide config file, set the environment
variable machine-wide to enforce it for every user.

#### Auto-trust all (dangerous)

<callout type="warn">
This option is extremely dangerous. It bypasses all trust verification and
loads every project config without prompting. A malicious repository could use
a `crushrc` to execute arbitrary shell commands on your machine. Only enable
this in fully controlled environments where you trust every repository you
open.
</callout>

Like `trust_project_configs`, it is only read from a global JSON config, and
`trust_project_configs: false` wins over it.

```json title="crush.json"
{
  "options": {
    "auto_trust_all": true
  }
}
```

## Where config lives

Crush looks for config in the following places, with lower numbers taking
precedence:

| Priority | Unix-like                        | Windows                           |
| -------- | -------------------------------- | --------------------------------- |
| 1        | `./.crushrc`                     | `.\.crushrc`                      |
| 2        | `./crushrc`                      | `.\crushrc`                       |
| 3        | `$XDG_CONFIG_HOME/crush/crushrc` | `%XDG_CONFIG_HOME%\crush\crushrc` |

Project config is looked up in the working directory and each parent directory
up to the root of the Git repository you're in (outside a repository, only the
working directory), with the closest one winning. On Unix-like systems, a
system-wide `/etc/crush/crush.json` is read too, below everything else.

Legacy JSON uses `.crush.json` / `crush.json` in the same directories as the
above. Everything found is merged, with project settings overriding global ones
and `crushrc` overriding JSON in the same directory. If a folder has both, they
merge and Crush logs a warning.

Data directories (`~/.local/share/crush` on Unix-like systems and
`%LOCALAPPDATA%\crush` on Windows) contain machine-owned JSON state. Crush does
not discover or execute a `crushrc` from those locations.

<callout type="note">
Crush also stores state data in `$XDG_DATA_HOME/crush`
(`%LOCALAPPDATA%\crush` on Windows). This is application state, and should
not be edited by hand.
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

API keys and credentials from the environment still work, and `.gitignore` and
`.crushignore` files still hide what they hide. `--clean` can't be combined
with `--data-dir`, `--host`, `--session`, or `--continue`.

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

## Command reference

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
  tool          Manage custom agent tools
  permissions   Configure tool permissions
  option        Configure general Crush behavior
```

Detailed references live on their own pages:

| Command       | Where                                           |
| ------------- | ----------------------------------------------- |
| `provider`    | [Providers](/providers/reference#provider)      |
| `model`       | [Models](/providers/reference#model)            |
| `mcp`         | [Commands](/configuration/commands#mcp)         |
| `lsp`         | [Commands](/configuration/commands#lsp)         |
| `hook`        | [Commands](/configuration/commands#hook)        |
| `tool`        | [Tool Reference](/plugins/tool-reference)       |
| `permissions` | [Commands](/configuration/commands#permissions) |
| `option`      | [Options](/configuration/options)               |

Plugins use the same builtins, plus a few of their own for signing in to
providers and adding agent tools. See [Plugins](/plugins/index).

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
it for the forseeable future, but new configuration options will only be added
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

For a full reference, See the [JSON schema](https://github.com/charmbracelet/crush/blob/main/schema.json).

In JSON, only selected string fields (API keys, URLs, MCP/LSP commands and args,
headers) are shell-expanded at load time. In `crushrc` there's no such list —
it's all just Bash, and values are expanded once, by Bash. A single-quoted
`'$FOO'` stays the literal text `$FOO`.

Both formats are trusted code: they run with your shell privileges before the UI
appears. Don't launch Crush in a directory whose config you haven't read.
[Plugins](/plugins/index) are trusted code in the same way.
