---
title: LSPs
summary: Crush can use language servers for additional context to help inform its decisions.
description: Add and manage language servers in Crush to give the agent richer code context, with the full lsp add and lsp remove command reference.
tags: lsps, integrations, language-servers, configuration
---

LSPs can be added manually like so:

<code-group>

```bash title="crushrc"
lsp add go --command "gopls" --env GOTOOLCHAIN go1.24.5
lsp add typescript --command "typescript-language-server" --args --stdio
lsp add nix --command "nil"
```

```json title="crush.json"
{
  "lsp": {
    "go": { "command": "gopls", "env": { "GOTOOLCHAIN": "go1.24.5" } },
    "typescript": {
      "command": "typescript-language-server",
      "args": ["--stdio"]
    },
    "nix": { "command": "nil" }
  }
}
```

</code-group>

When the name or command matches a language server Crush knows, such as
`gopls`, the file types, root markers, arguments, and settings you leave out
are filled in for you. Set them yourself for anything else.

## Automatic Setup

By default, Crush also starts known language servers on its own when it finds
their root markers in your project, like a `go.mod` for `gopls`. To only use
the servers you configure, turn that off:

<code-group>

```bash title="crushrc"
option auto-lsp false
```

```json title="crush.json"
{
  "options": { "auto_lsp": false }
}
```

</code-group>

## Command Reference

Manage language servers.

```text
Usage:
  lsp [command]

Available Commands:
  add       Add or update a language server
  remove    Remove a language server
  rm        Alias for remove
```

### `lsp add`

Add a language server, or update an existing server with the same name.

```text
Usage:
  lsp add <name> --command <command> [flags]

Flags:
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --filetypes string         file type to attach to (repeatable)
      --root-markers string      root marker file (repeatable)
      --timeout int              startup timeout in seconds (default 30)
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

### `lsp remove`

Remove a language server.

```text
Usage:
  lsp remove <name>
  lsp rm <name>
```
