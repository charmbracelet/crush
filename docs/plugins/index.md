---
title: Plugins
summary: Change almost anything about Crush with plugins in Lua, or add providers, tools, widgets, schedules, and palette commands with a line of Bash.
description: Learn about Lua and Bash plugins, where they live, which one wins, what happens when one fails, and how to install them from GitHub, update them, share them in a project, and decide whom to trust.
tags: Plugins, Lua plugins, Provider plugins, Tool plugins, Widgets, Schedules, Palette commands, plugin install, plugin update
---

There are two kinds of plugins. Drop either into `~/.config/crush/plugins/`, or
into `.crush/plugins/` in a project, and Crush runs it on startup.

**[Lua plugins](/plugins/lua)** can change almost anything: what the agent may do,
its tools, commands, keys, models and the screen itself.

```lua
-- ~/.config/crush/plugins/hello.lua
crush.command("hello", function()
  crush.notify("Hello from Lua!")
end)
```

**Bash plugins** add providers, tools, widgets, schedules, and palette commands
with the same commands as a `crushrc`. That's all it takes for an API that speaks
a protocol Crush knows, or for a command that the agent should use:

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
Plugins run with your permissions every time Crush starts, and the widgets,
schedules, and palette commands of Bash plugins keep running commands while
Crush is open. Crush doesn't sandbox or review plugins, so only install those
you trust and read them first.
</callout>

## Which one do I need?

- [Lua plugins](/plugins/lua): everything that reacts to something, asks you
  something or shows something, and tools that need more than a command
- [Provider plugins](/plugins/providers) in Bash: add a model provider, including
  ones you sign in to with OAuth
- [Tool plugins](/plugins/tools) in Bash: give the agent new tools, backed by any
  shell command
- [Widgets](/plugins/widgets) in Bash: draw text, an animation, or a command's
  output above the prompt
- [Schedules](/plugins/schedules) in Bash: run a command or send the agent a
  prompt on an interval or a cron schedule
- [Palette commands](/plugins/palette-commands) in Bash: add your own entries to
  the command palette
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

Every `*.sh` and `*.lua` file that isn't hidden gets run, in alphabetical order,
global plugins first. Crush also looks one folder down, which is where installed
repositories end up. A folder with an `init.lua` is a single plugin. Of several
Lua plugins with the same name, only one is used: the project's rather than a
global one, and your own rather than an installed one.

When two places declare the same thing, the more specific one wins: a project's
Bash plugin beats a global one, and your project's `crushrc` beats both. What a
Lua plugin sets in
[`crush.config`](/plugins/lua/library#crushs-configuration-crushconfig) beats
all of them, until you change the same setting in Crush or turn the plugin off.
So you can always change or switch off something a plugin added without editing
the plugin.

Plugins load after your global config, so a plugin can override what your
global `crushrc` says about a provider. Tools, widgets, schedules, and palette
commands are the exception: Crush applies their settings from your global
config after the plugins, so you can tweak or turn off anything of that kind a
plugin adds from either your global or your project config.

If a Bash plugin fails, Crush won't start, same as a broken `crushrc`. That's on
purpose: you'd rather find out now than halfway through a session. A Lua plugin
that fails is left out, and Crush tells you why. `crush plugin check` finds
mistakes in both without starting Crush. Give it a path to check a Lua plugin
that isn't in one of the folders yet.

To turn a Lua plugin off, open **Plugins** in the commands (`ctrl+p`), or say so
in your configuration:

<code-group>

```bash title="crushrc"
plugin disable hello
```

```json title="crush.json"
{
  "plugins": {
    "hello": {
      "disabled": true
    }
  }
}
```

</code-group>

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

- The `.sh` and `.lua` files at the root of the repository are its plugins. If
  there is an `init.lua`, all the Lua files together are a single one. Crush
  also installs the folder `lua/`, which is for the modules of Lua plugins, and
  nothing else.
- Add `--project` to install into `.crush/plugins` instead. You can commit
  that folder so everyone on the team runs the same version.
- Crush records the exact commit it installed. `crush plugin update` tells you
  which commit it moved from and to, and deletes plugins the repository has
  removed.
- `crush plugin list --json` outputs machine-readable JSON, and `--global` and
  `--project` scope `update`, `list`, `uninstall`, and `trust` to one
  directory.
- If you edit an installed plugin, `update` leaves it alone so your changes
  don't get lost. `crush plugin update --force` throws them away.
  `crush plugin trust example/crush-plugins` accepts the files as they are, and
  the next update replaces them. To keep your version, copy it out of the
  folder.
- For a private repository, export `GITHUB_TOKEN` or `GH_TOKEN` first.

## Only install plugins you trust

A plugin is an ordinary program that runs with your permissions every time Crush
starts, whether it's Bash or Lua. The widgets, schedules, and palette commands
of a Bash plugin keep running commands while Crush is open, without asking.
Crush doesn't sign, sandbox, or review plugins. Installing one is a lot like
piping a script from the internet into your shell, so read it first.
`crush plugin install` prints the commit it fetched, so you know exactly what
to look at.

The plugins in `.crush/plugins/` run as soon as you start Crush in that project.
That's also true for a repository that you have just cloned, so look there
first.
