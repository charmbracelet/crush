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

## Crush tools vs. OpenCode / Code Mode tools

| OpenCode-style tool | Crush tool | Crush arguments | Mapping notes |
| --- | --- | --- | --- |
| `read` | `view` | `file_path`, `offset?`, `limit?` | Remap `path` → `file_path`. Same semantics. |
| `write` | `write` | `file_path`, `content` | Remap `path` → `file_path`. |
| `edit` | `edit` / `multiedit` | `file_path`, `old_string`, `new_string`, `replace_all?` | Remap `path`, `oldString`, `newString`, `replaceAll`. |
| `glob` | `glob` | `pattern`, `path?` | No `hidden` or `limit` parameter. |
| `grep` | `grep` | `pattern`, `path?`, `include?`, `literal_text?` | Remap `literal` → `literal_text`. No `caseSensitive` or `limit`. |
| `shell` | `bash` | `description` (required), `command`, `working_dir?`, `run_in_background?`, `auto_background_after?` | Remap `workdir` → `working_dir`, `background` → `run_in_background`. No `timeout`. |
| `webfetch` | `fetch` | `url`, `format` (required), `timeout?` | Close match; `format` must be supplied. |
| `websearch` | `agentic_fetch` | `url?`, `prompt` | Remap `query` → `prompt`. Implemented as a small-model research subagent, not a direct search API. |
| `question` | `question` | `questions[]{question, header, options[], multiple?}` | Exact match; interactive sessions only. |
| `skill` | *(none)* | — | Skills are discovered by `crush_info` and loaded by `view` on a `SKILL.md` path. |
| `subagent` | `agent` (headless) / `agent_dispatch` (interactive) | `prompt`, `access?` / `prompt`, `label`, `access?`, `model?`, `provider?`, `reasoning?` | Remap `description` → `label`. No `agent`, `sessionID` or `background` argument. |
| `execute` | *(none)* | — | No Code Mode tool. `bash` is the closest built-in; `mcp_docker_code-mode` exists only when the Docker MCP server is enabled. |

Names that are identical in both sets (`write`, `edit`, `glob`, `grep`,
`question`) need no alias. Aliasing a name to itself is ignored.

## Ready-to-use configuration

Add this to the provider block in `crushrc`, after the provider is defined:

```sh
provider add myllm \
  --type openai-compat \
  --base-url "http://localhost:1234/v1" \
  --api-key "$MYLLM_API_KEY" \
  --tool-alias read view \
  --tool-param-alias read path file_path \
  --tool-alias shell bash \
  --tool-param-alias shell workdir working_dir \
  --tool-param-alias shell background run_in_background \
  --tool-alias webfetch fetch \
  --tool-alias websearch agentic_fetch \
  --tool-param-alias websearch query prompt \
  --tool-alias subagent agent_dispatch \
  --tool-param-alias subagent description label
model add myllm/model --name "Model"
model large myllm/model
```

With this configuration the model sees `read`, `shell`, `webfetch`,
`websearch` and `subagent`. Calls are resolved back to `view`, `bash`, `fetch`,
`agentic_fetch` and `agent_dispatch` with the original tool's arguments.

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
