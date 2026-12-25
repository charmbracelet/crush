---
title: Themes
summary: Preview, select, edit, and create the terminal palette that feels right.
description: Switch Crush themes from the command palette, edit colors live, save user themes globally, configure active_theme, use custom JSON palettes, and find all built-in theme identifiers.
tags: Themes, Switching Themes, Editing Themes, Built-In Themes
---

Crush ships with built-in color themes.

#### Switching Themes

Open the command palette with `ctrl+p`, select **Themes**, and browse the
list. The UI previews each theme as you navigate, and pressing `enter`
confirms the selection. Press `esc` to cancel and revert.

![The command palette](/img/crush/themes-modal.png)

#### Editing Themes

Open **Themes**, highlight the theme to customize, and press `ctrl+e`.
Changes preview live as you type. Press `enter` or `ctrl+s` to save, or `esc`
to cancel and revert. User themes are stored globally in the Crush config
directory under `themes/`.

You can also select a theme directly in your config with `active_theme`:

```json
{
  "$schema": "https://charm.land/crush.json",
  "options": {
    "tui": {
      "active_theme": "gruvbox-dark"
    }
  }
}
```

Custom theme palettes are stored as JSON files in the global theme directory.
For example, `~/.config/crush/themes/my-theme.json`:

```json
{
  "base": "gruvbox-dark",
  "primary": "#ff6b6b",
  "bg_base": "#1a1a2e"
}
```

Select it by setting `active_theme` to `my-theme` or from the **Themes**
dialog.

And you can create a new theme directly from the **Themes** dialog too!

![New theme](/img/crush/custom-theme-ui.png)

#### Built-In Themes

| Theme             | Name                          |
| ----------------- | ----------------------------- |
| Charmtone Pantera | `charmtone-panther` (default) |
| Gruvbox Dark      | `gruvbox-dark`                |
| Keanu             | `keanu`                       |
| Rosé Pine         | `rose-pine`                   |
| Rosé Pine Moon    | `rose-pine-moon`              |
| Rosé Pine Dawn    | `rose-pine-dawn`              |
| KITT              | `kitt`                        |
| Cyberpunk         | `cyberpunk`                   |
| TVA               | `tva`                         |

