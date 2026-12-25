---
title: MCP, LSP, Hook, Permissions and Auto Mode Commands
summary: Reference crushrc commands for MCP servers, language servers, hooks, tool permissions, and the auto permission mode.
description: Review exact usage, flags, and examples for mcp add/remove, lsp add/remove, hook add/remove, permissions allow, permissions deny, and auto_mode.
tags: mcp, lsp, hook, permissions, auto_mode, Command Reference
---

### mcp

Manage Model Context Protocol servers.

```text
Usage:
  mcp [command]

Available Commands:
  add       Add or update an MCP server
  remove    Remove an MCP server
  rm        Alias for remove
```

#### `mcp add`

Add an MCP server, or update an existing server with the same name.

```text
Usage:
  mcp add <name> [flags]

Flags:
      --type string              stdio, sse, or http (default "stdio")
      --command string           executable for stdio servers
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --url string               URL for HTTP/SSE servers
      --header key value         HTTP header (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --disabled-tools string       deny a server tool (repeatable)
      --enabled-tools string        allow only these server tools (repeatable)
      --sessionless bool            mark a server that never issues a session ID
      --channel bool                enable the server as a channel
      --channel-reply JSON          route channel replies through a server tool
      --oauth bool                  enable OAuth 2.1 flow (HTTP only)
      --oauth-client-id string      pre-registered OAuth client ID
      --oauth-client-secret string  pre-registered OAuth client secret
      --oauth-callback-port int     fixed localhost port for the OAuth callback
```

<code-group>

```bash title="crushrc"
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"
```

```json title="crush.json"
{
  "mcp": {
    "github": {
      "type": "http",
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer $GH_PAT" }
    }
  }
}
```

</code-group>

`--channel` and `--channel-reply` are covered in
[Channels](/integrations/channels).

As with providers, a header whose value resolves to the empty string is
dropped from the outgoing request.

#### `mcp remove`

Remove an MCP server.

```text
Usage:
  mcp remove <name>
  mcp rm <name>
```

### lsp

Manage language servers.

```text
Usage:
  lsp [command]

Available Commands:
  add       Add or update a language server
  remove    Remove a language server
  rm        Alias for remove
```

#### `lsp add`

Add a language server, or update an existing server with the same name.

```text
Usage:
  lsp add <name> --command <command> [flags]

Flags:
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --filetypes string         file type to attach to (repeatable)
      --root-markers string      root marker file (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --init-options JSON        initialization options
      --options JSON             server settings
```

`--init-options` is sent with the server's `initialize` request, and
`--options` holds the server's own settings. Both take a JSON value.

<code-group>

```bash title="crushrc"
lsp add go --command gopls --env GOPATH "$HOME/go" \
  --options '{"gofumpt": true}'
```

```json title="crush.json"
{
  "lsp": {
    "go": {
      "command": "gopls",
      "env": { "GOPATH": "$HOME/go" },
      "options": { "gofumpt": true }
    }
  }
}
```

</code-group>

#### `lsp remove`

Remove a language server.

```text
Usage:
  lsp remove <name>
  lsp rm <name>
```

### hook

Manage hooks. See the [hooks docs](/integrations/hooks) for what they can do and how
they run.

```text
Usage:
  hook [command]

Available Commands:
  add       Add a hook to an event
  remove    Remove a named hook, or clear an event
  rm        Alias for remove
```

#### `hook add`

Add a shell command that runs when the given hook event fires.

```text
Usage:
  hook add <event> --command <command> [flags]

Flags:
      --command string           shell command to run (required)
      --name string              name used for later removal
      --matcher string           regex tested against the tool name
      --timeout int              timeout in seconds (default 30)
```

<code-group>

```bash title="crushrc"
hook add PreToolUse --matcher "^bash$" \
  --command "./hooks/no-haskell.sh" --name no-haskell
```

```json title="crush.json"
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "^bash$",
        "command": "./hooks/no-haskell.sh",
        "name": "no-haskell"
      }
    ]
  }
}
```

</code-group>

#### `hook remove`

Remove hooks from an event. Without `--name`, remove every hook for the event.

```text
Usage:
  hook remove <event> [--name <name>]
  hook rm <event> [--name <name>]

Flags:
      --name string              remove hooks with this name
```

### permissions

Configure tool permissions. `allow` skips approval prompts; `deny` hides tools
from the agent entirely. `safe`, `block`, and `unblock` tune how shell
commands are treated.

```text
Usage:
  permissions [command]

Available Commands:
  allow     Allow tools without prompting
  deny      Hide tools from the agent
  safe      Run exact command lines without prompting
  block     Treat commands as dangerous
  unblock   Stop treating commands as dangerous
```

Adding the same value twice has no effect.

#### `permissions allow`

Allow one or more tools to run without prompting.

```text
Usage:
  permissions allow <tool> [<tool> ...]
```

#### `permissions deny`

Hide one or more tools from the agent so they cannot be called.

```text
Usage:
  permissions deny <tool> [<tool> ...]
```

#### `permissions safe`

Run one or more exact command lines without prompting. Extra flags or
arguments make the command ask again.

```text
Usage:
  permissions safe <command line> [<command line> ...]
```

#### `permissions block`

Add one or more commands to the dangerous-command list.

```text
Usage:
  permissions block <command> [<command> ...]
```

#### `permissions unblock`

Remove one or more commands from the dangerous-command list, including
built-in entries.

```text
Usage:
  permissions unblock <command> [<command> ...]
```

<code-group>

```bash title="crushrc"
permissions allow view ls grep edit
permissions deny bash
permissions safe "go build" "cargo check"
permissions block kubectl terraform
permissions unblock curl
```

```json title="crush.json"
{
  "permissions": {
    "allowed_tools": [
      "view",
      "ls",
      "grep",
      "edit"
    ],
    "safe_commands": [
      "go build",
      "cargo check"
    ],
    "blocked_commands": [
      "kubectl",
      "terraform"
    ],
    "allowed_commands": [
      "curl"
    ]
  },
  "options": {
    "disabled_tools": [
      "bash"
    ]
  }
}
```

</code-group>

### auto_mode

Configure the classifier behind the `auto` permission mode: the one that
decides each command the cheaper rules leave open and asks you only when it is
unsure. There is no enable flag, because the permission mode is already the
switch — `auto_mode on` sets the start mode to `auto`, and `auto_mode off`
clears it back to asking. The rest tunes how it decides, and none of it
matters until a session actually runs in auto mode.

```text
Usage:
  auto_mode on|off
  auto_mode model <provider>/<id>
  auto_mode max-tokens <n>
  auto_mode timeout <seconds>
  auto_mode fail-open [true|false]
  auto_mode environment "<prose>"
  auto_mode prompt stage1|stage2 <file>
  auto_mode transcript-max-chars <n>
  auto_mode max-consecutive-denials <n>
  auto_mode max-total-denials <n>
```

- `model` names the grading model as `provider/id`, and should be a cheap
  model: it runs before every command that needs deciding. The model picker
  reaches the same setting: press Tab until the Auto Mode slot is selected and
  choose a model there, which is the easier way when the provider's catalog is
  already open. Without any selection auto mode runs rules-only, so obvious
  cases are settled and anything ambiguous is asked about.
- `environment` appends one line describing what you trust (repos, domains,
  buckets). Repeat it once per system; the lines are given to the classifier
  as context.
- `fail-open` allows when the classifier errors instead of asking. It defaults
  to false, since allowing on a crash is the direction that surprises people.
- `max-consecutive-denials` and `max-total-denials` pause the classifier once
  exceeded, so a stuck agent falls back to asking rather than grinding.

```bash title="crushrc"
auto_mode on
auto_mode model local-llama/gemma4-e4b
auto_mode timeout 30
auto_mode environment "prod deploys go through the release repo only"
```

### plugin

Set up [Lua plugins](/plugins/lua).

```text
USAGE:

  plugin set <name> <setting> [value]
  plugin disable <name>
  plugin enable <name>
```

The name of a plugin is that of its file without `.lua`, or of its folder. A
repository with an `init.lua` that you installed has the name of the repository,
without the author.

`set` gives a plugin one of the settings that it documents. `true` can be left
out, and a list is written as `a,b` or as JSON:

<code-group>

```bash title="crushrc"
plugin set guard secrets .env,.pem
plugin set dashboard test "make test"
```

```json title="crush.json"
{
  "plugins": {
    "guard": {
      "settings": {
        "secrets": [
          ".env",
          ".pem"
        ]
      }
    },
    "dashboard": {
      "settings": {
        "test": "make test"
      }
    }
  }
}
```

</code-group>

`disable` keeps a plugin from running. `enable` undoes that, such as for a single
project. To change a setting for one run only, use
`crush --set dashboard.test="go test ./..."`.
