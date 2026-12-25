# Crush

<p align="center">
    <a href="https://stuff.charm.sh/crush/charm-crush.png"><img width="450" alt="Charm Crush Logo" src="https://github.com/user-attachments/assets/cf8ca3ce-8b02-43f0-9d0f-5a331488da4b" /></a><br />
    <a href="https://github.com/charmbracelet/crush/releases"><img src="https://img.shields.io/github/release/charmbracelet/crush" alt="Latest Release"></a>
    <a href="https://github.com/charmbracelet/crush/actions"><img src="https://github.com/charmbracelet/crush/actions/workflows/build.yml/badge.svg" alt="Build Status"></a>
</p>

<p align="center">Your new coding bestie, now available in your favourite terminal.<br />Your tools, your code, and your workflows, wired into your LLM of choice.</p>
<p align="center">终端里的编程新搭档，<br />无缝接入你的工具、代码与工作流，全面兼容主流 LLM 模型。</p>

<p align="center"><img width="800" alt="Crush Demo" src="https://github.com/user-attachments/assets/58280caf-851b-470a-b6f7-d5c4ea8a1968" /></p>


## Features

- **Multi-Model:** choose from a wide range of LLMs or add your own via OpenAI-
  or Anthropic-compatible APIs
- **Flexible:** switch LLMs mid-session while preserving context
- **Session-Based:** maintain multiple work sessions and contexts per project
- **LSP-Enhanced:** Crush uses LSPs for additional context, just like you do
- **Extensible:** add capabilities via MCPs (`http`, `stdio`, and `sse`)
- **Channel-Ready:** MCP servers can push real-time events into your session via
  [Claude Channels](https://code.claude.com/docs/en/channels-reference) — CI
  failures, webhooks, and more, acting on them without you typing a thing
- **Works Everywhere:** first-class support in every terminal on macOS, Linux,
  Windows (PowerShell and WSL), Android, FreeBSD, OpenBSD, and NetBSD
- **Industrial Grade:** built on the Charm ecosystem, powering 40k+
  applications, from leading open source projects to business-critical
  infrastructure

## Installation

```bash
# Homebrew
brew install charmbracelet/tap/crush

# NPM (macOS, Linux, and Windows)
npm install -g @charmland/crush

# Arch Linux (btw)
yay -S crush

# Windows (Winget)
winget install charmbracelet.crush

# FreeBSD
pkg install crush

# Go
go install github.com/charmbracelet/crush@latest
```

Nix, Debian/Ubuntu, Fedora/RHEL, Scoop, FreeBSD, binaries, and more are covered
in the [installation guide](https://crush.charm.land/installation).

> [!WARNING]
> Productivity may increase when using Crush and you may find
> yourself nerd sniped when first using the application. If the symptoms
> persist, join the [Slack][slack] or [Discord][discord] and nerd snipe the rest
> of us.

## Getting Started

The quickest way to get started is to choose a [Hyper][hyper] model from the
little model picker. Follow the steps to authenticate and you're ready to go.

<p><a href="https://hyper.charm.land"><img width="340" height="200" alt="Charm Hyper" src="https://github.com/user-attachments/assets/50875289-7992-454d-9f14-9f790413fb5e" /></a></p>

[Hyper][hyper], from Charm, is the official model provider for Crush. It’s built
on open-weight models and is optimized for Crush, with an emphasis on
high-quality inference. There are subscription and prepaid options, including
zero data retention (ZDR). It's also GDPR compliant!

You can also use Crush with Anthropic, OpenAI, Gemini, OpenRouter, Bedrock,
local models, and many more. Press <kbd>ctrl+l</kbd> to open the model picker
and paste your API key, or see
[Providers](https://crush.charm.land/providers/index).

[hyper]: https://hyper.charm.land

## Use Crush in Your Editor (ACP)

Crush speaks the [Agent Client Protocol][acp], so editors such as Zed and
JetBrains IDEs can use it as their agent. They start `crush acp` and talk to it
over stdin and stdout. Each thread is a Crush session of the open project, with
Crush’s tools, permissions, and history.

In Zed, add Crush to your `settings.json`:

```json
{
  "agent_servers": {
    "Crush": {
      "type": "custom",
      "command": "crush",
      "args": ["acp"]
    }
  }
}
```

In JetBrains IDEs, add it to `~/.jetbrains/acp.json`, with the full path that
`which crush` prints:

```json
{
  "agent_servers": {
    "Crush": {
      "command": "/usr/local/bin/crush",
      "args": ["acp"]
    }
  }
}
```

A few things to know:

- Sign in with `crush login`, a provider API key, or from the editor, in
  editors that can run Crush in a terminal.
- In editors that offer it, Crush reads and searches your open files with
  their unsaved changes, writes through the editor, and runs the commands you
  approve in its terminal, background jobs included. Commands in Auto or Yolo
  mode, and ones the shell rewrites, run in Crush, which blocks what it must.
- Editors that support them also show how full the context window is and
  what the thread cost, compactions, notices, a subagent's tool calls, and
  sign-in links for MCP servers.
- The mode you pick (Ask, Auto, Yolo, or Sysadmin) applies to every thread of
  the project.
- Crush only asks you questions in editors that can show forms.
- In client/server mode, the editor works through the Crush server, so its
  threads share the project with your TUI windows.

[acp]: https://agentclientprotocol.com

## Documentation

Everything else lives at [crush.charm.land](https://crush.charm.land):

- [Configuration](https://crush.charm.land/configuration/index): `crushrc`,
  permissions, themes, notifications, and options
- [Providers](https://crush.charm.land/providers/index): API keys, custom
  providers, Bedrock, Vertex AI, and local models
- [Integrations](https://crush.charm.land/integrations/mcps): MCPs, LSPs,
  skills, and [hooks](https://crush.charm.land/integrations/hooks/index)
- [Plugins](https://crush.charm.land/plugins/index): change almost anything in
  Lua, or add providers, tools, widgets, scheduled jobs, and command palette
  entries with a Bash script
- [Advanced](https://crush.charm.land/advanced/sessions): sessions, logging,
  metrics, provider updates, and secret redaction
- [Server](https://crush.charm.land/server): client/server mode and its
  HTTP API
- [Reference](https://crush.charm.land/reference/cli): CLI and environment
  variables

Crush also ships with a builtin skill for configuring itself, so most of the
time you can just tell it what you want.

### By the Way

Is there a provider you’d like to see in Crush? Is there an existing model that
needs an update?

Crush’s default model listing is managed in
[Catwalk](https://github.com/charmbracelet/catwalk), a community-supported, open
source repository of Crush-compatible models, and you’re welcome to contribute.
You can browse the catalog online on [catwalk.charm.land](https://catwalk.charm.land/).

<a href="https://github.com/charmbracelet/catwalk"><img width="174" height="174" alt="Catwalk Badge" src="https://github.com/user-attachments/assets/9e5bb360-218d-4f87-905c-3d8515fcab0a" /></a>

## Contributing

See the
[contributing guide](https://github.com/charmbracelet/crush?tab=contributing-ov-file#contributing).

## Whatcha think?

We’d love to hear your thoughts on this project. Need help? We gotchu. You can
find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack][slack]
- [Discord][discord]
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

[slack]: https://charm.land/slack
[discord]: https://charm.land/discord

## License

[FSL-1.1-MIT](https://github.com/charmbracelet/crush/raw/main/LICENSE.md)

---

Part of [Charm](https://charm.land).

<a href="https://charm.land/"><img alt="The Charm logo" width="400" src="https://stuff.charm.sh/charm-banner-softy.jpg" /></a>

<!--prettier-ignore-->
Charm热爱开源 • Charm loves open source
