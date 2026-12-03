---
title: Logging
summary: Crush writes logs to a file in your project and bundles CLI commands for reading them.
description: Find Crush's log file, tail and follow logs from the CLI, and turn on debug logging when you need more detail.
tags: logging, debugging, cli, troubleshooting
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
option debug true
option debug-lsp true
```

```json title="crush.json"
{
  "options": { "debug": true, "debug_lsp": true }
}
```

</code-group>
