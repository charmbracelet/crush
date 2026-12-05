---
title: Remember your first Crush?
summary: Your terminal, your tools, and your favorite model, working together.
description: Discover Crush, the open-source terminal coding agent with multi-model sessions, LSP context, MCP integrations, channels, and first-class support across macOS, Linux, Windows, and BSD.
tags: Crush, Features, Multi-Model, LSP-Enhanced
---

<callout type="note">
This document was designed for both humans and agents' [llms.txt](/llms.txt)/[llms-full.txt](/llms-full.txt).
</callout>

[![Latest Release](https://img.shields.io/github/release/charmbracelet/crush)](https://github.com/charmbracelet/crush/releases)
[![Build Status](https://github.com/charmbracelet/crush/actions/workflows/build.yml/badge.svg)](https://github.com/charmbracelet/crush/actions)

Your new coding bestie, now available in your favourite terminal.
Your tools, your code, and your workflows, wired into your LLM of choice. This is artificial intelligence made glamourous.

终端里的编程新搭档，
无缝接入你的工具、代码与工作流，全面兼容主流 LLM 模型。

![Crush Demo](https://github.com/user-attachments/assets/58280caf-851b-470a-b6f7-d5c4ea8a1968)

## Features

- **Multi-Model:** choose from a wide range of LLMs or add your own via OpenAI- or Anthropic-compatible APIs
- **Flexible:** switch LLMs mid-session while preserving context
- **Session-Based:** maintain multiple work sessions and contexts per project
- **LSP-Enhanced:** Crush uses LSPs for additional context, just like you do
- **Extensible:** add capabilities via MCPs (`http`, `stdio`, and `sse`)
- **Channel-Ready:** MCP servers can push real-time events into your session via [Claude Channels](https://code.claude.com/docs/en/channels-reference) — CI failures, webhooks, and more, acting on them without you typing a thing
- **Works Everywhere:** first-class support in every terminal on macOS, Linux, Windows (PowerShell and WSL), Android, FreeBSD, OpenBSD, and NetBSD
- **Industrial Grade:** built on the Charm ecosystem, powering 25k+ applications, from leading open source projects to business-critical infrastructure

<callout type="note" title="Want to bring your ideas in?">
Cheack the [contributing guide](https://github.com/charmbracelet/crush?tab=contributing-ov-file#contributing).
</callout>

## Installation

Crush ships as a single binary and installs just about everywhere. brew,
npm, winget, Nix, FreeBSD, you name it. Pick your poison in
[Installation](/installation), then run `crush` and pick your provider.

## Whatcha think?

We'd love to hear your thoughts on this project. Need help? We gotchu. You can find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

## License

Crush is released under the [FSL-1.1-MIT](https://github.com/charmbracelet/crush/raw/main/LICENSE.md) license.
