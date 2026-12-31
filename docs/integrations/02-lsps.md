---
title: LSPs
summary: Give Crush richer code intelligence through the language servers you already use.
description: Add and manage language servers in Crush for additional code context, with examples for gopls, typescript-language-server, and nil, plus automatic setup and the lsp command reference.
tags: LSPs, gopls, typescript-language-server, nil, auto-lsp
---

Crush can use LSPs for additional context to help inform its decisions, just
like you would. LSPs can be added manually like so:

<code-group>

```bash title="crushrc"
# crushrc

lsp add go --command "gopls" --env "GOTOOLCHAIN go1.24.5"
lsp add typescript --command "typescript-language-server" --args --stdio
lsp add nix --command "nil"
```

```json title="crush.json"
{
  "lsp": {
    "go": {
      "command": "gopls",
      "env": {
        "GOTOOLCHAIN": "go1.24.5"
      }
    },
    "typescript": {
      "command": "typescript-language-server",
      "args": [
        "--stdio"
      ]
    },
    "nix": {
      "command": "nil"
    }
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
# crushrc
option auto-lsp false
```

```json title="crush.json"
{
  "options": { "auto_lsp": false }
}
```

</code-group>

The full `lsp add` and `lsp remove` reference lives in
[Commands](/configuration/commands#lsp).

