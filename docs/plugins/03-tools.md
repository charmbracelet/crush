---
title: Tool plugins
summary: Give the agent new shell-backed tools with your own parameters, permissions, actions, and readable call summaries.
description: Build tool plugins with command parameters, environment injection, per-action permissions, template titles, timeouts, overrides, and full tool add/action/remove references.
tags: Tool plugins, tool add, tool action, permissions, templates, JSON Schema
---

A tool plugin gives the agent a new tool it can call, like `bash` or `grep`,
except what it does is up to you. Behind every tool is a shell command, so
anything you can script, the agent can use: your issue tracker, an internal
API, a deploy script, a CLI you use every day.

This page covers the common cases. Every flag is listed in the
[`tool` reference](/plugins/tool-reference).

## A first tool

```bash
# ~/.config/crush/plugins/jira.sh
tool add jira_search \
  --description "Search Jira issues with a JQL query" \
  --param jql "The JQL query" --required jql \
  --command 'curl -fsS -G -H "Authorization: Bearer $JIRA_TOKEN" \
    --data-urlencode "jql=$jql" https://jira.example.com/rest/api/2/search'
```

Restart Crush and ask it to find your open bugs. It'll call `jira_search` with
a JQL query, and whatever the command prints is what it gets back.

The pieces:

- `--description` is what the model reads to decide when to use the tool.
  Write it for the model: say what the tool does and when it's useful.
- `--param NAME DESC` declares a parameter. Add as many as you need, and mark
  the ones the model can't skip with `--required`.
- `--command` is the script that runs on every call.

## How the command runs

When the agent calls your tool:

- The command runs in the project folder.
- Each parameter becomes a shell variable with the same name, so `jql` is
  `$jql`. If the model leaves a parameter out, the variable is empty. Values
  are passed as data, never run as code, so you don't have to worry about
  the model sneaking a command in through a parameter.
- The full input is also on stdin as JSON, if you'd rather parse it yourself
  with `jq`.
- Whatever goes to stdout is the result. Very long output gets cut down the
  same way the built-in `bash` tool does it.
- If the command exits with a non-zero code, the agent sees it as an error,
  along with the exit code, stderr, and stdout. That's usually enough for it
  to figure out what went wrong and try again.
- Calls time out after 60 seconds. Change that with `--timeout`.

A few environment variables are set too, which helps when the command is a
longer script: `CRUSH_TOOL_NAME`, `CRUSH_TOOL_INPUT` (the JSON input),
`CRUSH_SESSION_ID`, `CRUSH_PROJECT_DIR`, and `CRUSH_VERSION`. When the tool
comes from a plugin, `CRUSH_PLUGIN_FILE` and `CRUSH_PLUGIN_DIR` point at it,
so you can ship a helper script next to the plugin and call it:

```bash
tool add deploy \
  --description "Deploy the current branch to staging" \
  --command '"$CRUSH_PLUGIN_DIR/scripts/deploy.sh"'
```

Use `--env KEY VALUE` to give the command extra environment variables.

Only the main coding agent gets custom tools. The read-only helper agents
don't, since a tool could do anything.

## Permissions

Custom tools ask before they run, like MCP tools do. The prompt shows the
parameters, values included, and the exact command, so you know what you're
approving.

If a tool only reads things and you don't want to be asked every time, add
`--skip-permission true`. You can also decide from your own `crushrc`:

```bash
permissions allow jira_search   # never ask for this tool
permissions deny deploy         # hide it from the agent entirely
```

Hooks run for custom tools the same as for built-in ones.

## One tool, many actions

Wrapping a whole CLI as ten separate tools gets messy. Actions let one tool
cover a set of related commands. The model picks one with an `action`
parameter, and Crush lists the actions and their parameters in the tool's
description for you.

```bash
tool add GitHub --description "Work with GitHub through the gh CLI" \
  --param repo "OWNER/REPO; defaults to the project's repository"

tool action GitHub pr_view --description "Show a pull request" \
  --param number "Pull request number" --required number \
  --skip-permission true \
  --command 'gh pr view "$number" ${repo:+-R "$repo"}'

tool action GitHub pr_comment --description "Comment on a pull request" \
  --param number "Pull request number" --required number \
  --param body "The comment" --required body \
  --command 'printf "%s" "$body" | gh pr comment "$number" ${repo:+-R "$repo"} -F -'
```

Parameters on the tool (`repo` here) are shared by every action. Parameters
on an action only belong to that action.

Each action has its own permission, which is the nice part: reading a pull
request can skip the prompt while commenting still asks. In the permission
prompt, "Allow for Session" only approves that one action. To pre-approve a
single action from your `crushrc`, use `permissions allow GitHub:pr_view`.

## Making calls readable in the chat

By default a call shows up in the chat as the tool's name plus its raw JSON
input. That's fine for debugging but not great to read. `--title` and
`--summary` let you describe a call in plain words, using Go
[templates](https://pkg.go.dev/text/template):

```bash
tool action GitHub pr_list --description "List pull requests" \
  --param limit "How many to show" \
  --title 'List PRs' \
  --summary 'Latest {{plural .limit 20 "pull request"}}{{with .repo}} in {{.}}{{end}}' \
  --command 'gh pr list --limit "${limit:-20}" ${repo:+-R "$repo"}'
```

Now a call shows as **List PRs** · Latest 5 pull requests in
charmbracelet/crush.

Every parameter is available as `.name`. There are two helpers:

- `plural COUNT DEFAULT WORD` gives "1 pull request" or "5 pull requests",
  and uses `DEFAULT` when the count is empty.
- `truncate N TEXT` cuts text down to one line of at most `N` characters,
  handy for previewing something like a comment body.

You can set these on the tool, or on an action to override the tool's.

## Rules and gotchas

- Tool names start with a letter or `_`, then use letters, numbers, `_` and
  `-`, up to 64 characters. They can't reuse a built-in tool's name or start with `mcp_`.
- Parameter names have to be valid lowercase shell variable names, like
  `issue_id`.
- `--param` covers string parameters. If you need numbers, arrays, or nested
  objects, pass a full JSON Schema with `--schema` instead. Its top-level
  properties still become shell variables; anything that isn't a string
  arrives as JSON, ready for `jq`.
- A mistake in a tool declaration stops Crush from starting and names the
  tool, so you find out right away rather than in the middle of a task.
- You can tweak a plugin's tool from your own `crushrc`, global or project,
  without copying it: `tool add jira_search --timeout 120`. To switch one
  off, use `tool add jira_search --disabled true`.
- If a plugin skips the permission prompt for an action and you'd rather it
  didn't, declare that action again in your `crushrc` with
  `--skip-permission false`.

### tool

Manage custom agent tools: tools the model can call whose implementation is a
shell command. This is how a plugin ships a tool, the same way it ships a
provider.

```text
Usage:
  tool [command]

Available Commands:
  add       Add or update a tool
  remove    Remove a tool
  rm        Alias for remove
```

#### `tool add`

```text
Usage:
  tool add <name> --description <text> --command <command> [flags]

Flags:
      --description string       what the tool does, shown to the model (required)
      --command string           shell command run on every call (required
                                 unless every action has its own)
      --param NAME DESC          a string parameter (repeatable)
      --schema JSON              a full JSON Schema object instead of --param
      --required string          a parameter the model must supply (repeatable)
      --timeout int              timeout in seconds (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --skip-permission bool     run calls without asking
      --title TEMPLATE           name a call is shown with in the chat
      --summary TEMPLATE         one-line description a call is shown with
      --disabled bool            hide the tool from agents
```

```bash
tool add jira_search \
  --description "Search Jira issues with a JQL query" \
  --param jql "The JQL query" --required jql \
  --command 'curl -fsS -G -H "Authorization: Bearer $JIRA_TOKEN" \
    --data-urlencode "jql=$jql" https://jira.example.com/rest/api/2/search'
```

When the agent calls the tool:

- The command runs in the embedded shell, in the project directory. Every
  declared parameter is a shell variable of the same name (`$jql`), empty when
  the model leaves it out. Values are quoted, so input is never run as code.
  The raw JSON input is also on stdin.
- The environment carries `CRUSH_TOOL_NAME`, `CRUSH_TOOL_ACTION` (with
  actions), `CRUSH_TOOL_INPUT` (the JSON), `CRUSH_SESSION_ID`,
  `CRUSH_PROJECT_DIR`, `CRUSH_VERSION`, and, when a plugin declared it,
  `CRUSH_PLUGIN_FILE` and `CRUSH_PLUGIN_DIR`.
- Stdout is the result. A non-zero exit is reported to the model as an error
  with the exit code, stderr, and stdout. A call past its timeout is stopped.
- Calls ask for permission, like an MCP tool, unless the tool or action says
  `--skip-permission true`. `permissions allow <name>` pre-approves the whole
  tool, `permissions allow <name>:<action>` one action, and
  `permissions deny <name>` hides it. PreToolUse hooks run for it like any
  other tool.
- The permission prompt leads with the call's title and summary (see below)
  and the action's description, then lists the parameters, full values
  included, and the command that will run. "Allow for Session" approves that
  one action for the rest of the session, not the whole tool.
- Only the coder agent gets custom tools; the read-only task and plan agents
  do not.

Parameter names must be lowercase shell identifiers. Each `--schema` property
must be an object named like `^[a-zA-Z0-9_.-]{1,64}$`, and its `type`, if set,
a JSON Schema type. A tool name must match `^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`,
must not be a built-in tool's, and must not start with `mcp_`. A broken
declaration fails the load, naming the tool. A later config can tweak a
plugin's tool (`tool add jira_search --timeout 120`) or turn it off
(`--disabled true`) without repeating it. Such settings for a tool nothing
declares, say after its plugin is removed, are ignored with a warning.

#### `tool action`

Give a tool named operations. The model picks one with an `action`
parameter, and Crush writes the list of actions and their parameters into the
tool's description, so one tool can cover a whole CLI. Each action has its
own command and its own permission: reads can skip the prompt while writes
still ask.

```text
Usage:
  tool action <tool> <action> --description <text> [flags]

Flags:
      --description string       what the action does (required)
      --command string           shell command for this action (default: the
                                 tool's command, with $action set)
      --param NAME DESC          a parameter only this action uses (repeatable)
      --required string          a parameter this action needs (repeatable)
      --skip-permission bool     run this action without asking
      --title TEMPLATE           overrides the tool's --title for this action
      --summary TEMPLATE         overrides the tool's --summary for this action
```

```bash
tool add GitHub --description "Work with GitHub through the gh CLI" \
  --param repo "OWNER/REPO; defaults to the project's repository"

tool action GitHub pr_view --description "Show a pull request" \
  --param number "Pull request number" --required number \
  --skip-permission true \
  --command 'gh pr view "$number" ${repo:+-R "$repo"}'

tool action GitHub pr_comment --description "Comment on a pull request" \
  --param number "Pull request number" --required number \
  --param body "The comment" --required body \
  --command 'printf "%s" "$body" | gh pr comment "$number" ${repo:+-R "$repo"} -F -'
```

The tool's own `--param`s are shared by every action. A plugin is trusted
code already, so skipping a prompt grants it nothing new; to overrule a
plugin, re-declare the action in your crushrc with `--skip-permission false`.

#### How calls look in the chat

By default a call shows the tool's name and its raw JSON input. `--title` and
`--summary` replace that with a name and a one-line description built from the
call's parameters, using Go [text/template](https://pkg.go.dev/text/template)
syntax. Every declared parameter is available as `.name`, as an empty string
when the call left it out, and `plural COUNT DEFAULT WORD` renders "1 pull
request" or "5 pull requests", using `DEFAULT` when the count is empty, and
`truncate N TEXT` shortens text to one line of at most `N` characters for
previews like a comment body:

```bash
tool action GitHub pr_list --description "List pull requests" \
  --title 'List PRs' \
  --summary 'Latest {{plural .limit 20 "pull request"}}{{with .repo}} in {{.}}{{end}}' \
  ...
```

A call to `{"action":"pr_list","limit":"1","repo":"charmbracelet/crush"}` then
shows as **List PRs** · Latest 1 pull request in charmbracelet/crush. A
template that does not parse fails the load. While the input is still
streaming, or when nothing is declared, the call renders the default way.

#### `tool remove`

Remove a tool declared earlier in the same file. To turn off a tool another
file declares, use `tool add <name> --disabled true` or `permissions deny`.

```text
Usage:
  tool remove <name>
  tool rm <name>
```
