---
title: Getting Started
summary: Go from zero to your first prompt in about two minutes.
description: Install Crush, choose a model, send your first prompt, and connect your own provider in about two minutes.
tags: getting-started, setup, models, providers, terminal
---

Install [Crush](/installation) first, any method you like, then come back here :D

## 1. Pick a model

Run `crush` and the model picker shows up on first launch. The quickest way
to get started is to choose a [Hyper][hyper] model from the little model
picker. Follow the steps to authenticate and you're ready to go. You can also
press <kbd>ctrl+l</kbd> any time to bring the picker back.

![The first-run model picker](/img/crush/firsttime-model-select.png)

[Hyper](https://hyper.charm.land), from Charm, is the official model provider for Crush. It’s
built on open-weight models and is optimized for Crush, with an emphasis on
high-quality inference. There are subscription and prepaid options, including
zero data retention (ZDR). It's also GDPR compliant!

[More on Hyper](https://hyper.charm.land).

[![Charm Hyper](https://github.com/user-attachments/assets/50875289-7992-454d-9f14-9f790413fb5e)](https://hyper.charm.land)

## 2. Say hello

Type a prompt and hit <kbd>enter</kbd>. At the bottom of the screen is your
prompt box — and if you'd rather write a longer message in your editor of
choice, <kbd>ctrl+o</kbd> opens it in `$EDITOR`.

![Crush doing its thing](/img/crush/main-page.png)

Let's have Crush build something. A small CLI that uses
[Lip Gloss](http://github.com/charmbracelet/lipgloss) and gives you random
facts about pigeons:

```md
Let's design a small CLI in Go with lipgloss that has some neat facts
on pigeons and then renders a random one whenever the CLI is ran
```

### The permission popup

What you'll notice pretty quickly is the permission popup. By default, Crush
asks for your permission before running tool calls — file writes, edits, and
most commands need your consent first. Switch between the options with the
arrow keys, approve for the session or just once, or deny. (Impatient? See
[Permissions](/configuration/permissions) for auto-approving the safe
stuff.)

The `bash` tool additionally runs a small set of read-only commands (`ls`,
`pwd`, `git status`, `git log`, …) without prompting. Crush parses the command
to decide, and anything it doesn't recognize as read-only falls back to the
normal permission prompt: a redirection, a variable assignment, a command
substitution, a pipeline, or an argument that mutates state (`git branch -D`,
`git remote set-url`).

This check is best effort. It's there to stop the agent from breaking something
by accident, not to contain malicious code. If you don't trust a repository, run
Crush in a container or VM.

![Permission popup](/img/crush/permissions.png)

### Queue it up

Crush busy? No problem — write out your message and hit <kbd>enter</kbd> and
it goes into a queue, sent to Crush whenever it becomes free next:

```md
Can you make sure you use some gorgeous #0BC161 in the CLI?
It matches the plumage of some pigeons :)
```

![Queued messages](/img/crush/queued.png)

Changed your mind? Click the <kbd>✕</kbd> on a queued message to cancel it,
or press <kbd>tab</kbd> to select the last one and <kbd>x</kbd> to cancel it.
<kbd>esc</kbd> clears them all.

## Bring your own provider

Not a Hyper person? No problem. You can also use Crush with many other
providers such as Anthropic, OpenAI, Gemini, OpenRouter and so on:

1. Press <kbd>ctrl+l</kbd> to open the model picker.
2. Choose the provider of your choice.
3. Paste your API key.

Crush also automatically detects [provider API keys](/providers) from your
environment, so you have something like for your fav provider you won't be
asked to paste it:

<code-group>

```bash title="crushrc"
export HYPER_API_KEY="sk-hyper-xxxxxxxxxxxxxxxxxxxxxxxx"
```

```json title="crush.json"
{
  "env": {
    "HYPER_API_KEY": "sk-hyper-xxxxxxxxxxxxxxxxxxxxxxxx"
  }
}
```

</code-group>

See [Providers](/providers) for the full story, including
[local models](/providers/local).
