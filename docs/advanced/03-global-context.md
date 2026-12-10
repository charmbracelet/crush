---
title: Global context files
summary: Give every Crush project the same baseline instructions without repeating yourself.
description: Manage global CRUSH.md and AGENTS.md context files, add custom context paths, and exclude files with Gitignore-style .crushignore rules.
tags: Global context files, CRUSH.md, AGENTS.md, .crushignore
---

Crush automatically includes two files for cross-project instructions. Think of
these are personal additions to the system prompt.

- `~/.config/crush/CRUSH.md`: Crush-specific rules that would confuse other
  agentic coding tools. If you only use Crush, this is the only one you need to
  edit.
- `~/.config/AGENTS.md`: generic instructions that other coding tools might
  read. Avoid referring to Crush-specific features or workflows here. You
  probably only care about this if you use multiple agentic coding tools and
  want to share instructions between them.

You can customize these paths with `option global-context-path`. Repeat the
command to add multiple paths:

<code-group>

```bash title="crushrc"
# Load a single markdown file.
option global-context-path "~/path/to/custom/context/file.md"

# Recursively load all Markdown files in the folder.
option global-context-path "/full/path/to/folder/of/files/"
```

```json title="crush.json"
{
  "options": {
    "global_context_paths": [
      "~/path/to/custom/context/file.md",
      "/full/path/to/folder/of/files/"
    ]
  }
}
```

</code-group>

Setting any global context path replaces the two defaults above, so add them
back too if you still want them. `option reset global-context-path` clears
paths added earlier, for example by a sourced base config.

## Project Context Files

In each project, Crush also reads well-known context files from the working
directory, including `AGENTS.md`, `CRUSH.md`, `CLAUDE.md`, `GEMINI.md`,
`.cursorrules`, `.github/copilot-instructions.md`, `CLAUDE.local.md`, and
`CRUSH.local.md`. To have it read more, add paths with
`option context-path`. These add to the defaults rather than replacing them:

<code-group>

```bash title="crushrc"
option context-path docs/CONVENTIONS.md
```

```json title="crush.json"
{
  "options": { "context_paths": ["docs/CONVENTIONS.md"] }
}
```

</code-group>

### Ignoring Files

Crush respects `.gitignore` files by default, but you can also create a
`.crushignore` file to specify additional files and directories that Crush
should ignore. This is useful for excluding files that you want in version
control but don't want Crush to consider when providing context.

The `.crushignore` file uses the same syntax as `.gitignore` and can be placed
in the root of your project or in subdirectories.

