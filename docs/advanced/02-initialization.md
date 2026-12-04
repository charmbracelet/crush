---
title: Initialization
summary: Initializing a project makes Crush analyze your codebase and write a context file that guides future sessions.
description: Crush analyzes your codebase during initialization and writes a project context file, named AGENTS.md by default.
tags: initialization, agents-md, context, project-setup
---

By default, Crush writes this context file to `AGENTS.md`, but you can customize the name and location with the `initialize-as` option:

<code-group>

```bash title="crushrc"
option initialize-as AGENTS.md
```

```json title="crush.json"
{
  "options": { "initialize_as": "AGENTS.md" }
}
```

</code-group>

This is useful if you prefer a different naming convention or want to place the
file in a specific directory (e.g. `CRUSH.md` or `docs/LLMs.md`). Crush will
fill the file with project-specific context like build commands, code patterns,
and conventions it discovered during initialization.
