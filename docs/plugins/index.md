---
title: Plugins
summary: Extend Crush with Bash plugins for providers, custom tools, widgets, schedules, and palette commands, without writing Go.
description: Discover what plugins can add, plugin locations, precedence, startup failures, GitHub installation, updates, project-local installs, trust controls, and the security risks of running third-party Bash.
tags: Plugins, Provider plugins, Tool plugins, Widgets, Schedules, Palette commands, plugin install, plugin update
---

A plugin is a Bash script that adds providers, tools, widgets, schedules, or
palette commands to Crush, using the same commands as a `crushrc`. Drop it
into `~/.config/crush/plugins/` (or `.crush/plugins/` in a project) and Crush
runs it on startup:

<code-group>

```bash title="crushrc"
# ~/.config/crush/plugins/example.sh
provider add example \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --api-key "$EXAMPLE_API_KEY"
model add example/code-1 --name "Code 1"
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "type": "completions",
      "base_url": "https://api.example.com/v1",
      "api_key": "$EXAMPLE_API_KEY",
      "models": [
        {
          "id": "code-1",
          "name": "Code 1"
        }
      ]
    }
  }
}
```

</code-group>

Providers you sign in to work too. Declare the OAuth server with the
`--oauth-*` flags and `crush login example` takes care of the rest, including
refreshing tokens. Plugins can also report how much of a plan's quota is left,
which `crush usage` and the sidebar show.

Plugins can give the agent new tools too. Each tool is backed by a shell
command, so the agent can talk to your issue tracker, an internal API, or any
CLI you already use:

<code-group>

```bash title="crushrc"
tool add jira_search \
  --description "Search Jira issues with a JQL query" \
  --param jql "The JQL query" --required jql \
  --command 'jira issue list --jql "$jql"'
```

```json title="crush.json"
{
  "custom_tools": {
    "jira_search": {
      "description": "Search Jira issues with a JQL query",
      "params": {
        "jql": "The JQL query"
      },
      "required": [
        "jql"
      ],
      "command": "jira issue list --jql \"$jql\""
    }
  }
}
```

</code-group>

Plugins published on GitHub install with one command:

```bash
crush plugin install example/crush-plugins
crush plugin update
```

<callout type="warn">
Plugins run as regular Bash with your permissions every time Crush starts,
and their widgets, schedules, and palette commands keep running commands while
Crush is open. Crush doesn't sandbox or review them, so only install plugins
you trust and read them first.
</callout>

See [Plugins](/plugins) for installing, writing, and
publishing plugins.

A plugin is a Bash script that extends Crush: it can add model providers and
agent tools, draw text above the prompt, run jobs on a timer, and put entries
in the command palette. You write it with the same commands you'd use in a
`crushrc` (`provider add`, `tool add`, `widget add`, and so on), drop it in a
plugins folder, and Crush picks it up the next time it starts. You don't need
any Go code or a new Crush release.

- [Provider plugins](/plugins/providers): add a model provider, including ones you
  sign in to with OAuth
- [Tool plugins](/plugins/tools): give the agent new tools, backed by any shell
  command
- [Widgets](/plugins/widgets): draw text, an animation, or a command's output
  above the prompt
- [Schedules](/plugins/schedules): run a command or send the agent a prompt
  on an interval or a cron schedule
- [Palette commands](/plugins/palette-commands): add your own entries to the
  command palette
- [Plugin jobs](/plugins/jobs): how widgets, schedules, and palette commands
  run their commands, and how they call back into Crush

When you need every flag, see the
[Provider Plugin Reference](/plugins/provider-reference), the
[Tool Reference](/plugins/tool-reference), and the
[Widget, Schedule & Palette Reference](/plugins/widget-schedule-palette-reference).

## Where plugins live

Crush looks in two places:

- `~/.config/crush/plugins/` for plugins you want everywhere (or
  `$XDG_CONFIG_HOME/crush/plugins/` if you've set that, or
  `$CRUSH_GLOBAL_CONFIG/plugins/` if you've moved Crush's global config)
- `.crush/plugins/` inside a project, for plugins that only belong there

Every `*.sh` file that isn't hidden gets run, in alphabetical order, global
plugins first. Crush also looks one folder down, which is where installed
repositories end up.

When two places declare the same thing, the more specific one wins: a project
plugin beats a global one, and your own `crushrc` beats both. That means you
can always change or switch off something a plugin added without editing the
plugin.

Plugins load after your global config, so a plugin can override what your
global `crushrc` says about a provider. Tools, widgets, schedules, and palette
commands are the exception: Crush applies their settings from your global
config after the plugins, so you can tweak or turn off anything of that kind a
plugin adds from either your global or your project config.

If a plugin fails, Crush won't start, same as a broken `crushrc`. That's on
purpose: you'd rather find out now than halfway through a session.

## Installing plugins from GitHub

You don't have to copy files around by hand. If someone publishes plugins in
a GitHub repository, install them with:

```bash
crush plugin install example/crush-plugins
```

The rest of the commands do what you'd expect:

```bash
crush plugin install example/crush-plugins@v1.2.3  # a branch, tag, or commit
crush plugin update example/crush-plugins          # update one repository
crush plugin update                                # update everything
crush plugin list                                  # what's installed, and at which commit
crush plugin uninstall example/crush-plugins
```

A few things worth knowing:

- Only the `.sh` files at the root of the repository count as plugins.
  Everything else in the repo is ignored.
- Add `--project` to install into `.crush/plugins` instead. You can commit
  that folder so everyone on the team runs the same version.
- Crush records the exact commit it installed. `crush plugin update` tells you
  which commit it moved from and to, and deletes plugins the repository has
  removed.
- `crush plugin list --json` outputs machine-readable JSON, and `--global` and
  `--project` scope `update`, `list`, `uninstall`, and `trust` to one
  directory.
- If you edit an installed plugin, `update` leaves it alone so your changes
  don't get lost. Run `crush plugin trust example/crush-plugins` to keep your
  edits, or `crush plugin update --force` to throw them away.
- For a private repository, export `GITHUB_TOKEN` or `GH_TOKEN` first.

## Only install plugins you trust

A plugin is ordinary Bash that runs with your permissions every time Crush
starts, and its widgets, schedules, and palette commands keep running commands
while Crush is open, without asking. Crush doesn't sign, sandbox, or review
plugins. Installing one is a lot like piping a script from the internet into
your shell, so read it first. `crush plugin install` prints the commit it
fetched, so you know exactly what to look at.
