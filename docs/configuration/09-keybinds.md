---
title: Keybinds
summary: Rebind any key, everywhere at once or in just one place.
description: Rebind Crush keys with the keybind builtin or the keybinds config, override an action in one category, unbind keys, list keybinds with crush keybinds, and check a config with crush keybinds check.
tags: Keybinds, Keybindings, Shortcuts, keys, rebind
---

Every key in Crush can be rebound. Handy when a default clashes with your
terminal, your multiplexer, or your fingers.

## Names

Each keybind is named `category.action`, like `models.accept` or
`chat.copy`. The category is the place the key works in (the chat, the
models dialog, the sessions dialog, and so on) and the action is what it
does there.

An action has the same default keys in every category, so `accept` is
`enter` and `ctrl+y` wherever it appears. That makes rebinding an action
predictable.

Run `crush keybinds` to see every name:

```bash
crush keybinds                     # every keybind, its keys and its defaults
crush keybinds --category models   # just the models dialog
crush keybinds --action accept     # accept, in every category
crush keybinds --changed           # only what your config changed
crush keybinds --json              # for scripts
```

## Rebinding

Name an action to rebind it everywhere, or a `category.action` to override
it in one place. The keys you give replace the defaults rather than adding
to them, and `none` unbinds.

<code-group>

```bash title="crushrc"
# crushrc
keybind accept e                  # accept with e, everywhere
keybind models.accept l enter     # but l or enter in the models dialog
keybind chat.copy none            # never copy from the chat
```

```json title="crush.json"
{
  "$schema": "https://charm.land/crush.json",
  "keybinds": {
    "accept": "e",
    "models.accept": ["l", "enter"],
    "chat.copy": "none"
  }
}
```

</code-group>

A `category.action` always wins over its bare action. When several config
files set the same keybind, the last one loaded wins, so a project config
overrides your global one.

The help bar shows the keys you picked, so with the config above it reads
`e confirm` instead of `enter confirm`.

## Conflicts

Two keybinds in one category can't share a key. Crush checks this when it
starts and refuses to run with a list of what to fix. A rebind that applies
everywhere is checked in every category it lands in: `keybind close d` clashes
with `permissions.deny`, and the error suggests setting `permissions.close`
on its own.

Unknown names are errors too, with a suggestion when there's a close match.
Check a config without starting Crush:

```bash
crush keybinds check
```

Editors that read the [JSON schema](https://charm.land/crush.json)
autocomplete keybind names and flag typos.

## Keys

Keys use the names Crush receives from the terminal: letters and symbols as
typed (`a`, `A`, `@`), named keys (`enter`, `esc`, `tab`, `space`, `up`,
`pgdown`, `f1`), and modifiers joined with `+` (`ctrl+p`, `alt+enter`,
`shift+tab`, `ctrl+shift+u`). Uppercase letters mean shift is held.

Not every key reaches Crush in every terminal. If a rebind doesn't seem to
work, try it in another terminal or pick a different key.
