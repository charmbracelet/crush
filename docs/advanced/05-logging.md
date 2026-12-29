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

## Heap Profiles

If a Crush process grows past 1GiB of memory, it writes a heap profile next to
its log, as `heap-<time>-<pid>.pb.gz`, and logs a warning with the path. It
writes another each time its memory doubles from there, and keeps the last 10.

A profile lists which functions allocated the memory in use, and how much. It
holds none of your prompts, files, or keys, but it does include the path to the
Crush binary, which may contain your username. To look at one yourself:

```bash
go tool pprof -top .crush/logs/heap-20261229T213000.000-4242.pb.gz
```
