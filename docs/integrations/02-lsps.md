---
title: LSPs
summary: Give Crush richer code intelligence through the language servers you already use.
description: Add language servers to Crush with crushrc for additional context, with examples for gopls, typescript-language-server, and nil.
tags: LSPs, gopls, typescript-language-server, nil
---

Crush can use LSPs for additional context to help inform its decisions, just
like you would. LSPs can be added manually like so:

```bash
# crushrc

lsp add go --command "gopls" --env "GOTOOLCHAIN go1.24.5"
lsp add typescript --command "typescript-language-server" --args --stdio
lsp add nix --command "nil"
```

