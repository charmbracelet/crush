---
title: Endpoints
summary: Find every documented Crush HTTP endpoint in one reference.
description: Browse API routes for server control, workspaces, sessions, agent runs, permissions, terminals, host applications, configuration, projects, LSP diagnostics and counts, MCP, skills, and custom commands.
tags: Endpoints, Server, Workspaces, Sessions, Agent, Terminals, LSP, MCP, Skills, Custom commands
---

These are the endpoints, grouped by what they're for. For request and response
bodies, see `/v1/docs/` on a running server.

Paths that start with `{id}/` are under `/v1/workspaces/`. For example,
`{id}/events` means `/v1/workspaces/{id}/events`.

### Server

| Method   | Path                      | What it does                                                                                                                                                                     |
| -------- | ------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET`    | `/v1/health`              | Answers `200` when the server is up.                                                                                                                                             |
| `GET`    | `/v1/version`             | Version, commit, build ID, Go version, platform, and `protocol_version`. See [Versioning](/server/api#versioning).                                                               |
| `POST`   | `/v1/control`             | `{"command": "shutdown_if_idle"}` shuts the server down if no workspaces are open, and returns `409` if any are open or opening. `shutdown` is an older name for the same thing. |
| `DELETE` | `/v1/clients/{client_id}` | Retires a client and releases everything it holds.                                                                                                                               |
| `GET`    | `/v1/docs/`               | This API as an HTML page.                                                                                                                                                        |
| `GET`    | `/v1/docs/openapi.json`   | This API as an OpenAPI spec.                                                                                                                                                     |

### Workspaces

| Method   | Path                              | What it does                                                            |
| -------- | --------------------------------- | ----------------------------------------------------------------------- |
| `GET`    | `/v1/workspaces`                  | Lists open workspaces.                                                  |
| `POST`   | `/v1/workspaces`                  | Opens a workspace, or returns the one already open at that path.        |
| `GET`    | `/v1/projects`                    | Lists the projects Crush was used in, open or not, the latest first.    |
| `GET`    | `/v1/workspaces/{id}`             | Returns one workspace.                                                  |
| `DELETE` | `/v1/workspaces/{id}`             | Releases your claim on a workspace. Needs `client_id`.                  |
| `GET`    | `{id}/events`                     | The event stream. Needs `client_id`. Resumes from `Last-Event-ID`.      |
| `POST`   | `{id}/current-session`            | Tells the server which session you're looking at. Needs `client_id`.    |
| `GET`    | `{id}/config`                     | The workspace's resolved config, with secrets redacted.                 |
| `GET`    | `{id}/providers`                  | The providers available in the workspace.                               |
| `GET`    | `{id}/providers/{provider}/usage` | The quota a provider's plan reports, read with the server's credential. |
| `GET`    | `{id}/hyper/credits`              | The remaining Hyper credits, read with the server's credential.         |
| `GET`    | `{id}/messages/user`              | The user's messages from every session.                                 |
| `GET`    | `{id}/git/branch`                 | The project's current Git branch.                                       |

`/v1/projects` returns the list `crush projects` prints on the server's machine.
A folder may be gone by now, so opening one can fail:

```json
[
  {
    "path": "/home/me/src/app",
    "data_dir": "/home/me/src/app/.crush",
    "last_accessed": "2026-12-22T17:22:35.204518Z"
  }
]
```

`providers/{provider}/usage` returns `404` when the provider is unknown,
disabled, or declares no usage endpoint, and `502` when the provider's own
report fails. Percent-encode the provider ID in the path, so `lm/studio` is
`lm%2Fstudio`.

Servers older than these two routes answer them with the router's plain-text
`404` rather than a JSON error. Crush clients read that as "no figure
available" and keep showing the last one, so a newer client on an older
server just goes without the usage meter and Hyper balance.

### Sessions

| Method   | Path                                    | What it does                                               |
| -------- | --------------------------------------- | ---------------------------------------------------------- |
| `GET`    | `{id}/sessions`                         | Lists sessions.                                            |
| `POST`   | `{id}/sessions`                         | Creates a session.                                         |
| `GET`    | `{id}/sessions/{sid}`                   | Returns one session.                                       |
| `PUT`    | `{id}/sessions/{sid}`                   | Renames a session. Body: `{"title": "..."}`, not empty.    |
| `DELETE` | `{id}/sessions/{sid}`                   | Stops what the agent is doing in a session and deletes it. |
| `GET`    | `{id}/sessions/{sid}/messages`          | The session's messages.                                    |
| `GET`    | `{id}/sessions/{sid}/messages/user`     | Only the user's messages.                                  |
| `GET`    | `{id}/sessions/{sid}/history`           | Versions of the files the agent changed.                   |
| `GET`    | `{id}/sessions/{sid}/filetracker/files` | Files the agent has read.                                  |
| `PUT`    | `{id}/sessions/{sid}/context`           | Extra folders the session reads, and its system prompt.    |
| `PUT`    | `{id}/sessions/{sid}/host`              | Makes a client read, write and run for the session.        |
| `POST`   | `{id}/host-calls/{cid}`                 | Answers what the session asked its host client to do.      |
| `POST`   | `{id}/host-calls/{cid}/output`          | Passes on the output of a command as it runs.              |
| `POST`   | `{id}/filetracker/read`                 | Records that a file was read.                              |
| `GET`    | `{id}/filetracker/lastread`             | When a file was last read. Takes `path` and `session_id`.  |

### Agent

| Method   | Path                                                 | What it does                                                                                    |
| -------- | ---------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `GET`    | `{id}/agent`                                         | Whether the agent is ready or busy, and which model it uses.                                    |
| `POST`   | `{id}/agent`                                         | Sends a prompt. Answers `202`.                                                                  |
| `POST`   | `{id}/agent/init`                                    | Sets the agent up.                                                                              |
| `POST`   | `{id}/agent/update`                                  | Reloads the agent's model settings.                                                             |
| `POST`   | `{id}/agent/main`                                    | Switches to the `coder` or `plan` agent. `400` for any other, `409` while the agent is busy.    |
| `GET`    | `{id}/agent/default-small-model`                     | The default small model for a provider. Takes `provider_id`.                                    |
| `GET`    | `{id}/agent/sessions/{sid}`                          | The session, plus whether the agent is busy in it.                                              |
| `POST`   | `{id}/agent/sessions/{sid}/model`                    | Pins the session to a model from its next turn. Other sessions keep the default.                |
| `POST`   | `{id}/agent/sessions/{sid}/small-model`              | Pins the model the session uses for titles and web pages. Other sessions keep the default.      |
| `POST`   | `{id}/agent/sessions/{sid}/cancel`                   | Cancels what the agent is doing in the session. With `client_id`, only what that client started. |
| `GET`    | `{id}/agent/sessions/{sid}/prompts/queued`           | How many prompts are waiting.                                                                   |
| `GET`    | `{id}/agent/sessions/{sid}/jobs/running`             | How many background shells the agent is running for the session.                                |
| `GET`    | `{id}/agent/sessions/{sid}/interrupted`              | The subagents and jobs cut off when Crush last closed. The next prompt resumes what it can.     |
| `GET`    | `{id}/agent/sessions/{sid}/prompts/list`             | The waiting prompts.                                                                            |
| `GET`    | `{id}/agent/sessions/{sid}/prompts/details`          | The waiting prompts and their attachments.                                                      |
| `POST`   | `{id}/agent/sessions/{sid}/prompts/clear`            | Throws the waiting prompts away.                                                                |
| `POST`   | `{id}/agent/sessions/{sid}/notes`                    | Leaves a note for the next prompt.                                                              |
| `POST`   | `{id}/agent/sessions/{sid}/summarize`                | Summarizes the session so it takes up less context.                                             |
| `DELETE` | `{id}/agent/sessions/{sid}/summarize`                | Undoes the latest summary and brings back the messages it replaced. `400` if there is none.     |
| `POST`   | `{id}/agent/sessions/{sid}/summarize/suggestion`     | Suggests what a summary should emphasize, without summarizing the session.                      |
| `POST`   | `{id}/agent/sessions/{sid}/summarize/preview`        | Writes a checkpoint to read before keeping it. `409` if cancelled, `400` if nothing to compact. |
| `POST`   | `{id}/agent/sessions/{sid}/summarize/preview/accept` | Keeps a previewed checkpoint. The body is the preview as the server returned it.                |
| `DELETE` | `{id}/agent/sessions/{sid}/summarize/preview/{cid}`  | Throws a previewed checkpoint away.                                                             |
| `POST`   | `{id}/agent/sessions/{sid}/shell`                    | Runs a shell command in the project, like `!` in the TUI, and returns its output and exit code. |
| `POST`   | `{id}/agent/sessions/{sid}/shell/record`             | Saves a shell command the user ran on their own machine as a message in the session.            |

`shell` answers once the command is done. Until then, its output so far comes in
[`shell_progress` events](/server/api/events#shell-commands).

### Permissions and prompts

| Method | Path                               | What it does                                                                                                |
| ------ | ---------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `POST` | `{id}/permissions/grant`           | Answers a permission request.                                                                               |
| `POST` | `{id}/permissions/mode`            | Sets the permission mode to `normal`, `yolo`, or `sysadmin`. Anything else returns `400`.                   |
| `POST` | `{id}/sessions/{sid}/auto-approve` | Grants every permission request the session raises from now on. Returns `404` if the session doesn't exist. |
| `POST` | `{id}/questions/answer`            | Answers a batch of questions.                                                                               |
| `POST` | `{id}/questions/cancel`            | Dismisses a batch of questions.                                                                             |
| `GET`  | `{id}/prompts/pending`             | The permission requests and question batches still waiting for an answer.                                   |
| `POST` | `{id}/pinentry/answer`             | Answers a GPG prompt.                                                                                       |
| `POST` | `{id}/pinentry/cancel`             | Declines a GPG prompt.                                                                                      |
| `POST` | `{id}/ssh/answer`                  | Answers an SSH prompt.                                                                                      |
| `POST` | `{id}/ssh/cancel`                  | Declines an SSH prompt.                                                                                     |

### Terminals

| Method | Path                           | What it does                                                                   |
| ------ | ------------------------------ | ------------------------------------------------------------------------------ |
| `GET`  | `{id}/terminals`               | Lists the terminals the server runs.                                           |
| `POST` | `{id}/terminals`               | Opens a terminal for the user, like `!!` in the TUI. `409` if one is running.  |
| `GET`  | `{id}/terminals/{tid}/screen`  | What a terminal shows. With `after` and `wait`, waits for a change first.      |
| `POST` | `{id}/terminals/{tid}/input`   | Types into a terminal. `409` if the agent has its keyboard, or it ended.       |
| `POST` | `{id}/terminals/{tid}/resize`  | Sets the size of a terminal.                                                   |
| `POST` | `{id}/terminals/{tid}/control` | Takes the keyboard from the agent, hands it back, or ends the program.         |
| `POST` | `{id}/terminal/result`         | Answers a terminal call the agent forwarded to your client. Needs `client_id`. |

See [Terminals](/server/api/prompts#terminals) for when the server runs one, and
how to show it and type into it.

### Host

| Method        | Path                | What it does                                     |
| ------------- | ------------------- | ------------------------------------------------ |
| `GET`, `POST` | `{id}/theme`        | Gets or sets the host theme.                     |
| `GET`, `POST` | `{id}/host-context` | Gets or sets what the user has open in the host. |

### Config

| Method | Path                         | What it does                                                           |
| ------ | ---------------------------- | ---------------------------------------------------------------------- |
| `POST` | `{id}/config/set`            | Sets one of the preferences listed below. Any other key returns `403`. |
| `POST` | `{id}/config/remove`         | Removes one of the keys listed below. Any other key returns `403`.     |
| `POST` | `{id}/config/model`          | Sets the preferred model.                                              |
| `POST` | `{id}/config/compact`        | Turns compact mode on or off.                                          |
| `POST` | `{id}/config/provider-key`   | Sets a provider's API key.                                             |
| `POST` | `{id}/config/import-copilot` | Imports GitHub Copilot credentials.                                    |
| `POST` | `{id}/config/refresh-oauth`  | Refreshes a provider's OAuth token. `400` if it has no login.          |

`config/set` accepts only these keys:

- `options.default_mode`
- `options.notifications`
- `options.tui.active_theme`
- `options.tui.mouse`
- `options.tui.transparent`

`config/remove` accepts those keys too, and a provider's login fields, which
is how logging out works: `providers.<id>.api_key`, `providers.<id>.oauth`,
`providers.<id>.chatgpt_models`, and `providers.<id>.grok_models`.

Anything else, such as a provider's `base_url`, headers, or usage endpoint,
MCP and LSP commands, hooks, or `env`, can send a credential somewhere or run
a command on the server, so it can only be changed in the server's own config
files.

A provider ID can hold any characters. In a `config/remove` key, put a
backslash before any `\`, `.`, `*`, `?`, `|`, `#`, or `@` in the ID, so the
key for `my.provider` is `providers.my\.provider.api_key`.
`config/provider-key` and `config/refresh-oauth` take the ID as is. An empty
one gets a `400`.

A provider has a key or a login, never both. Setting one with
`config/provider-key` removes the other.

### Project

| Method | Path                       | What it does                                          |
| ------ | -------------------------- | ----------------------------------------------------- |
| `GET`  | `{id}/files`               | Lists or searches the project's files and folders.    |
| `GET`  | `{id}/project/needs-init`  | Whether Crush should offer to initialize the project. |
| `POST` | `{id}/project/init`        | Marks the project as initialized.                     |
| `GET`  | `{id}/project/init-prompt` | The prompt Crush uses to initialize a project.        |

`files` lets you suggest files to mention, like the TUI does when you type `@`.
It returns a list of paths:

```json
["cmd/", "cmd/main.go", "README.md"]
```

Paths are relative to the project and always use forward slashes. A folder's
path ends in one. Files that `.gitignore` or `.crushignore` ignores aren't
listed, and the user's [completion limits](/configuration/options#option-ui)
apply. Outside a Git repository those are two levels and 100 paths, unless the
user set others. The paths are the ones on disk: what an editor hasn't saved yet
isn't there, and neither are the extra folders a client gave a session. Both
parameters are optional:

- `query` searches the paths the way the TUI does, best match first. Without it,
  you get all paths, sorted.
- `limit` is the most paths to return: 100 by default, and never more than
  10000. Anything but a positive number returns `400`.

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
| `POST` | `{id}/mcp/refresh-tools`     | Reloads an MCP server's tools. `409` if not connected, `500` on failure.        |
| `POST` | `{id}/mcp/refresh-prompts`   | Reloads an MCP server's prompts. `409` if not connected, `500` on failure.      |
| `POST` | `{id}/mcp/refresh-resources` | Reloads an MCP server's resources. `409` if not connected, `500` on failure.    |
| `GET`  | `{id}/mcp/resources`         | Lists MCP resources. With `session_id`, leaves out other sessions' own servers. |
| `GET`  | `{id}/mcp/prompts`           | Lists MCP prompts. With `session_id`, leaves out other sessions' own servers.   |
| `POST` | `{id}/mcp/get-prompt`        | Fetches one MCP prompt. `409` if not connected.                                 |
| `POST` | `{id}/mcp/read-resource`     | Reads an MCP resource. `409` if not connected.                                  |
| `GET`  | `{id}/mcp/pending-auth`      | MCP servers waiting for an OAuth login.                                         |
| `GET`  | `{id}/mcp/auth-url`          | The OAuth URL for an MCP server while its login is in progress. Takes `name`.   |
| `POST` | `{id}/mcp/auth`              | Runs the OAuth login for an MCP server. Doesn't return until the login is over. |
| `POST` | `{id}/mcp/finish-auth`       | Ends that login with the address a browser on another machine was sent to.      |
| `GET`  | `{id}/mcp/disabled`          | MCP servers turned off for this project.                                        |
| `POST` | `{id}/mcp/disabled`          | Turns an MCP server on or off for this project.                                 |
| `GET`  | `{id}/mcp/enabled`           | MCP servers turned off in the config but turned on for this project.            |
| `POST` | `{id}/mcp/config-disabled`   | Turns an MCP server on or off in the global config.                             |
| `POST` | `{id}/mcp/docker/enable`     | Turns on the Docker MCP server.                                                 |
| `POST` | `{id}/mcp/docker/disable`    | Turns off the Docker MCP server.                                                |
| `PUT`  | `{id}/sessions/{sid}/mcp`    | Sets the MCP servers a client added for one session. Never saved to the config. |

`mcp/resources` returns an object with a list for each connected server that has
any resources:

```json
{
  "docs": [
    {
      "uri": "file:///notes.md",
      "name": "notes",
      "title": "Project notes",
      "description": "What we decided and why",
      "mime_type": "text/markdown"
    }
  ]
}
```

`title`, `description`, and `mime_type` are left out when the server doesn't
give them. To get what's in a resource, send
`{"name": "docs", "uri": "file:///notes.md"}` to `mcp/read-resource`.

### Skills

| Method | Path                          | What it does                                                    |
| ------ | ----------------------------- | --------------------------------------------------------------- |
| `GET`  | `{id}/skills`                 | Lists the skills the agent can see.                             |
| `POST` | `{id}/skills/read`            | Returns a skill's content. `400` if the skill doesn't exist.    |
| `GET`  | `{id}/skills/disabled`        | Skills turned off for this project.                             |
| `POST` | `{id}/skills/disabled`        | Turns a skill on or off for this project.                       |
| `GET`  | `{id}/skills/enabled`         | Skills turned off in the config but turned on for this project. |
| `POST` | `{id}/skills/config-disabled` | Turns a skill on or off in the global config.                   |

### Custom commands

| Method | Path            | What it does                                        |
| ------ | --------------- | --------------------------------------------------- |
| `GET`  | `{id}/commands` | Lists the user's and the project's custom commands. |

A custom command is a prompt saved as a Markdown file. The user's are in
`~/.config/crush/commands` and `~/.crush/commands`, and the project's in the
`commands` folder of its data directory, `.crush/commands` by default. The extra
folders a client gave a session aren't searched for commands. Here's one:

```json
{
  "id": "project:git:fix",
  "content": "Fix issue $ISSUE and commit it.",
  "arguments": [{ "id": "ISSUE", "title": "ISSUE", "required": true }]
}
```

The `id` comes from the file's path: this one is `git/fix.md` in the project's
folder, and `user:review` is `review.md` in one of the user's. `arguments` has
an entry for each `$NAME` in the content, a name being capital letters, digits,
and underscores, and is left out when there are none. To run a command, replace
each `$NAME` with a value and [send the result as a prompt](/server/api/prompts).
