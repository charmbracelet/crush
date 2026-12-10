---
title: Logging
summary: Read project logs, follow live output, and increase diagnostic detail when something goes wrong.
description: Locate Crush project logs and use crush logs with --tail and --follow, or enable detailed agent and LSP logging with --debug, option debug, and option debug-lsp.
tags: Logging, crush logs, debug, debug-lsp
---

Sometimes you need to look at logs. Luckily, Crush logs all sorts of
stuff. Logs are stored in `./.crush/logs/crush.log` relative to the project.

The CLI also contains some helper commands to make perusing recent logs easier:

```bash
# Print the last 1000 lines
crush logs

# Print the last 500 lines
crush logs --tail 500

# Follow logs in real time
crush logs --follow
```

Want more logging? Run `crush` with the `--debug` flag, or enable it in your
`crushrc`:

<code-group>

```bash title="crushrc"
# crushrc
option debug true
option debug-lsp true
```

```json title="crush.json"
{
  "options": { "debug": true, "debug_lsp": true }
}
```

</code-group>

