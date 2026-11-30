# OpenCode-style tool aliases

Crush does not rename its built-in tools globally. Instead, each provider can
advertise **aliases** for the tools it runs, with optional **parameter
remapping**. This makes it possible to present Crush's tools using the names
and argument names used by OpenCode (and by Code Mode tool sets) without
changing the tools themselves.

Aliases are configured as part of `provider add` in `crushrc`:

```sh
provider add <id> \
  --tool-alias NAME TOOL \
  --tool-param-alias NAME PARAM TOOL_PARAM
```

- `--tool-alias NAME TOOL` presents the existing tool `TOOL` to the model as
  `NAME`. The original tool and its name remain available.
- `--tool-param-alias NAME PARAM TOOL_PARAM` maps a parameter the model sends
  for alias `NAME` to the parameter name the real tool expects. Repeat it for
  every parameter you want to rename.
- Both flags are repeatable and scoped to the provider where they are defined.
  They do not affect any other provider and never rename a tool globally.
- When exactly one of the two names is an existing tool (or an existing
  parameter in the tool's schema), either argument order is accepted. Invalid,
  ambiguous, duplicate and conflicting mappings are ignored with a warning,
  or rejected at config-load time for directly conflicting repeats.

## OpenCode-style names are now built in

The names below used to need an alias. They are now the real tool names, so
no configuration is required:

| OpenCode-style tool | Status |
| --- | --- |
| `read` | built in (was `view`) |
| `shell` | built in (was `bash`) |
| `grep` with `literal` | built in (was `literal_text`) |
| `webfetch` | `fetch` (Phase 3) |
| `websearch` | `agentic_fetch` (Phase 3) |
| `subagent` | delegation tools (Phase 3) |
| `question` with `options` | built in (was `choices`) |

Old configs that alias these names (`--tool-alias read view`) now resolve to a
tool that no longer exists; the alias is dropped with a warning and the built-in
name is used. See the migration plan for the one-release compatibility seeding.

Aliases remain useful for the cases below.

## Crush-only tools

These have no counterpart in the OpenCode-style list: `crush_info`,
`crush_logs`, `job_output`, `job_kill`, `download`, `ls`, `sourcegraph`,
`todos`, `multiedit`, the LSP tools (`lsp_diagnostics`, `lsp_references`,
`lsp_restart`, `lsp_symbols`, `lsp_definition`, `lsp_call_hierarchy`,
`lsp_rename`, `lsp_replace_symbol`), the MCP resource tools
(`list_mcp_resources`, `read_mcp_resource`), and the delegation tools
(`agent_send`, `agent_status`, `agent_stop`). `web_fetch` and `web_search`
exist only inside the `agentic_fetch` subagent. MCP server tools are exposed
as `mcp_<server>_<tool>` and can be aliased like any other tool; their
parameters come from the MCP server's own schema.

## Limitations

Aliases change names only. They cannot:

- add parameters a Crush tool does not accept (`hidden`, `limit`,
  `caseSensitive`, `timeout`, `sessionID`, etc.);
- change which parameters are required;
- change tool semantics (for example make `agentic_fetch` a direct web-search
  API, or provide a `skill` or `execute` tool).

Such gaps need a real tool implementation, not configuration.
