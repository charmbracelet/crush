---
title: Endpoints
summary: Find every documented Crush HTTP endpoint in one reference.
description: Browse API routes for server control, workspaces, sessions, agent runs, permissions, host applications, configuration, projects, LSP diagnostics and counts, MCP, and skills.
tags: Endpoints, Server, Workspaces, Sessions, Agent, LSP, MCP, Skills
---

These are the endpoints, grouped by what they're for. For request and response
bodies, see `/v1/docs/` on a running server.

Paths that start with `{id}/` are under `/v1/workspaces/`. For example,
`{id}/events` means `/v1/workspaces/{id}/events`.

### Server

| Method   | Path                      | What it does                                                                                                                                                                     |
| -------- | ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET`    | `/v1/health`              | Answers `200` when the server is up.                                                                                                                                             |
| `GET`    | `/v1/version`             | Version, commit, build ID, Go version, and platform.                                                                                                                             |
| `POST`   | `/v1/control`             | `{"command": "shutdown_if_idle"}` shuts the server down if no workspaces are open, and returns `409` if any are open or opening. `shutdown` is an older name for the same thing. |
| `GET`    | `/v1/config`              | The server's own config.                                                                                                                                                         |
| `DELETE` | `/v1/clients/{client_id}` | Retires a client and releases everything it holds.                                                                                                                               |
| `GET`    | `/v1/docs/`               | This API as an HTML page.                                                                                                                                                        |
| `GET`    | `/v1/docs/openapi.json`   | This API as an OpenAPI spec.                                                                                                                                                     |

### Workspaces

| Method   | Path                   | What it does                                                         |
| -------- | ---------------------- | -------------------------------------------------------------------- |
| `GET`    | `/v1/workspaces`       | Lists open workspaces.                                               |
| `POST`   | `/v1/workspaces`       | Opens a workspace, or returns the one already open at that path.     |
| `GET`    | `/v1/workspaces/{id}`  | Returns one workspace.                                               |
| `DELETE` | `/v1/workspaces/{id}`  | Releases your claim on a workspace. Needs `client_id`.               |
| `GET`    | `{id}/events`          | The event stream. Needs `client_id`.                                 |
| `POST`   | `{id}/current-session` | Tells the server which session you're looking at. Needs `client_id`. |
| `GET`    | `{id}/config`          | The workspace's resolved config.                                     |
| `GET`    | `{id}/providers`       | The providers available in the workspace.                            |
| `GET`    | `{id}/messages/user`   | The user's messages from every session.                              |
| `GET`    | `{id}/git/branch`      | The project's current Git branch.                                    |

### Sessions

| Method   | Path                                    | What it does                                               |
| -------- | --------------------------------------- | ---------------------------------------------------------- |
| `GET`    | `{id}/sessions`                         | Lists sessions.                                            |
| `POST`   | `{id}/sessions`                         | Creates a session.                                         |
| `GET`    | `{id}/sessions/{sid}`                   | Returns one session.                                       |
| `PUT`    | `{id}/sessions/{sid}`                   | Replaces a session. Send the whole session, with its `id`. |
| `DELETE` | `{id}/sessions/{sid}`                   | Deletes a session.                                         |
| `GET`    | `{id}/sessions/{sid}/messages`          | The session's messages.                                    |
| `GET`    | `{id}/sessions/{sid}/messages/user`     | Only the user's messages.                                  |
| `GET`    | `{id}/sessions/{sid}/history`           | Versions of the files the agent changed.                   |
| `GET`    | `{id}/sessions/{sid}/filetracker/files` | Files the agent has read.                                  |
| `PUT`    | `{id}/sessions/{sid}/context`           | Extra folders the session reads, and its system prompt.    |
| `PUT`    | `{id}/sessions/{sid}/host`              | Makes a client read, write and run for the session.        |
| `POST`   | `{id}/host-calls/{cid}`                 | Answers what the session asked its host client to do.      |
| `POST`   | `{id}/filetracker/read`                 | Records that a file was read.                              |
| `GET`    | `{id}/filetracker/lastread`             | When a file was last read. Takes `path` and `session_id`.  |

### Agent

| Method   | Path                                                 | What it does                                                                                    |
| -------- | ---------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `GET`    | `{id}/agent`                                         | Whether the agent is ready or busy, and which model it uses.                                    |
| `POST`   | `{id}/agent`                                         | Sends a prompt. Answers `202`.                                                                  |
| `POST`   | `{id}/agent/init`                                    | Sets the agent up.                                                                              |
| `POST`   | `{id}/agent/update`                                  | Reloads the agent's model settings.                                                             |
| `POST`   | `{id}/agent/main`                                    | Switches between the `coder` and `plan` agents. Returns `409` while the agent is busy.          |
| `GET`    | `{id}/agent/default-small-model`                     | The default small model for a provider. Takes `provider_id`.                                    |
| `GET`    | `{id}/agent/sessions/{sid}`                          | The session, plus whether the agent is busy in it.                                              |
| `POST`   | `{id}/agent/sessions/{sid}/cancel`                   | Cancels what the agent is doing in the session.                                                 |
| `GET`    | `{id}/agent/sessions/{sid}/prompts/queued`           | How many prompts are waiting.                                                                   |
| `GET`    | `{id}/agent/sessions/{sid}/prompts/list`             | The waiting prompts.                                                                            |
| `POST`   | `{id}/agent/sessions/{sid}/prompts/clear`            | Throws the waiting prompts away.                                                                |
| `POST`   | `{id}/agent/sessions/{sid}/prompts/cancel`           | Throws one waiting prompt away: the `nth` (from 0) of those that read `prompt`.                 |
| `POST`   | `{id}/agent/sessions/{sid}/notes`                    | Leaves a note for the next prompt.                                                              |
| `POST`   | `{id}/agent/sessions/{sid}/summarize`                | Summarizes the session so it takes up less context.                                             |
| `POST`   | `{id}/agent/sessions/{sid}/summarize/preview`        | Writes a checkpoint to read before keeping it. The session is unchanged until it is accepted.   |
| `POST`   | `{id}/agent/sessions/{sid}/summarize/preview/accept` | Keeps a previewed checkpoint. The body is the preview as the server returned it.                |
| `DELETE` | `{id}/agent/sessions/{sid}/summarize/preview/{cid}`  | Throws a previewed checkpoint away.                                                             |
| `POST`   | `{id}/agent/sessions/{sid}/shell`                    | Runs a shell command in the project, like `!` in the TUI, and returns its output and exit code. |

### Permissions and prompts

| Method | Path                     | What it does                                                                                           |
| ------ | ------------------------ | ------------------------------------------------------------------------------------------------------ |
| `POST` | `{id}/permissions/grant` | Answers a permission request.                                                                          |
| `POST` | `{id}/permissions/mode`  | Sets the permission mode to `normal`, `auto`, `yolo`, or `sysadmin`. Anything else counts as `normal`. |
| `POST` | `{id}/questions/answer`  | Answers a batch of questions.                                                                          |
| `POST` | `{id}/questions/cancel`  | Dismisses a batch of questions.                                                                        |
| `GET`  | `{id}/prompts/pending`   | The permission requests and question batches still waiting for an answer.                              |
| `POST` | `{id}/pinentry/answer`   | Answers a GPG prompt.                                                                                  |
| `POST` | `{id}/pinentry/cancel`   | Declines a GPG prompt.                                                                                 |
| `POST` | `{id}/ssh/answer`        | Answers an SSH prompt.                                                                                 |
| `POST` | `{id}/ssh/cancel`        | Declines an SSH prompt.                                                                                |

### Host

| Method        | Path                | What it does                                     |
| ------------- | ------------------- | ------------------------------------------------ |
| `GET`, `POST` | `{id}/theme`        | Gets or sets the host theme.                     |
| `GET`, `POST` | `{id}/host-context` | Gets or sets what the user has open in the host. |

### Config

| Method | Path                         | What it does                        |
| ------ | ---------------------------- | ----------------------------------- |
| `POST` | `{id}/config/set`            | Sets a config field.                |
| `POST` | `{id}/config/remove`         | Removes a config field.             |
| `POST` | `{id}/config/model`          | Sets the preferred model.           |
| `POST` | `{id}/config/compact`        | Turns compact mode on or off.       |
| `POST` | `{id}/config/provider-key`   | Sets a provider's API key.          |
| `POST` | `{id}/config/import-copilot` | Imports GitHub Copilot credentials. |
| `POST` | `{id}/config/refresh-oauth`  | Refreshes a provider's OAuth token. |

### Project

| Method | Path                       | What it does                                          |
| ------ | -------------------------- | ----------------------------------------------------- |
| `GET`  | `{id}/project/needs-init`  | Whether Crush should offer to initialize the project. |
| `POST` | `{id}/project/init`        | Marks the project as initialized.                     |
| `GET`  | `{id}/project/init-prompt` | The prompt Crush uses to initialize a project.        |

### LSP

| Method | Path                                | What it does                                          |
| ------ | ----------------------------------- | ----------------------------------------------------- |
| `GET`  | `{id}/lsps`                         | Lists LSP servers and their state.                    |
| `GET`  | `{id}/lsps/{lsp}/diagnostics`       | Diagnostics from one LSP server.                      |
| `GET`  | `{id}/lsps/{lsp}/diagnostic-counts` | How many diagnostics one LSP server has, by severity. |
| `POST` | `{id}/lsps/start`                   | Starts an LSP server.                                 |
| `POST` | `{id}/lsps/stop`                    | Stops all LSP servers.                                |

### MCP

| Method | Path                         | What it does                                                                    |
| ------ | ---------------------------- | ------------------------------------------------------------------------------- |
| `GET`  | `{id}/mcp/states`            | The state of each MCP server.                                                   |
| `POST` | `{id}/mcp/start`             | Starts an MCP server.                                                           |
| `POST` | `{id}/mcp/refresh-tools`     | Reloads an MCP server's tools.                                                  |
| `POST` | `{id}/mcp/refresh-prompts`   | Reloads an MCP server's prompts.                                                |
| `POST` | `{id}/mcp/refresh-resources` | Reloads an MCP server's resources.                                              |
| `GET`  | `{id}/mcp/prompts`           | Lists MCP prompts. With `session_id`, leaves out other sessions' own servers.   |
| `POST` | `{id}/mcp/get-prompt`        | Fetches one MCP prompt.                                                         |
| `POST` | `{id}/mcp/read-resource`     | Reads an MCP resource.                                                          |
| `GET`  | `{id}/mcp/pending-auth`      | MCP servers waiting for an OAuth login.                                         |
| `GET`  | `{id}/mcp/auth-url`          | The OAuth URL for an MCP server while its login is in progress. Takes `name`.   |
| `POST` | `{id}/mcp/auth`              | Runs the OAuth login for an MCP server. Doesn't return until the login is over. |
| `GET`  | `{id}/mcp/disabled`          | MCP servers turned off for this project.                                        |
| `POST` | `{id}/mcp/disabled`          | Turns an MCP server on or off for this project.                                 |
| `GET`  | `{id}/mcp/enabled`           | MCP servers turned off in the config but turned on for this project.            |
| `POST` | `{id}/mcp/config-disabled`   | Turns an MCP server on or off in the global config.                             |
| `POST` | `{id}/mcp/docker/enable`     | Turns on the Docker MCP server.                                                 |
| `POST` | `{id}/mcp/docker/disable`    | Turns off the Docker MCP server.                                                |
| `PUT`  | `{id}/sessions/{sid}/mcp`    | Sets the MCP servers a client added for one session. Never saved to the config. |

### Skills

| Method | Path                          | What it does                                                    |
| ------ | ----------------------------- | --------------------------------------------------------------- |
| `GET`  | `{id}/skills`                 | Lists the skills the agent can see.                             |
| `POST` | `{id}/skills/read`            | Returns a skill's content.                                      |
| `GET`  | `{id}/skills/disabled`        | Skills turned off for this project.                             |
| `POST` | `{id}/skills/disabled`        | Turns a skill on or off for this project.                       |
| `GET`  | `{id}/skills/enabled`         | Skills turned off in the config but turned on for this project. |
| `POST` | `{id}/skills/config-disabled` | Turns a skill on or off in the global config.                   |
