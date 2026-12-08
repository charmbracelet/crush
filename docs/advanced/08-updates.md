---
title: Updating Crush
summary: Crush offers new versions when they come out and installs them the way you installed Crush.
description: Learn how Crush offers new versions, installs them with your package manager or the release binary, asks for administrator rights, restarts into the new version, and can update automatically.
tags: updates, upgrade, install, release notes, configuration
---

When a new version of Crush is out, Crush offers it in a popup when it
starts. The popup says how Crush would install it, and gives you four
choices:

- **Update** installs the new version while you keep working. The release
  notes open, with the progress of the install under them. Once it's
  installed, **Restart** starts the new version with the session you had
  open. Until then, you keep working in the version you have.
- **Release notes** shows what changed before you decide. Press `u` there to
  update, or `esc` to go back.
- **Later** closes the popup. **Update Crush** in the commands (`ctrl+p`)
  brings it back.
- **Skip this version** stops offering this version. Crush offers the next
  one when it's out.

You can close the release notes while the update installs. The status bar
says when it's done, and **Restart to Update** in the commands restarts
Crush. Crush doesn't restart while it's working on a reply: wait for it to
finish, or cancel it first.

Only releases update. Development builds and pre-releases show a short
message in the status bar instead.

## How Crush installs updates

Crush updates itself the same way it was installed:

| Installed with                          | Update runs                                                                       |
| --------------------------------------- | --------------------------------------------------------------------------------- |
| Homebrew                                | `brew upgrade crush`, or `brew upgrade --cask crush` for the cask                 |
| npm, pnpm, Yarn, or Bun                 | The same package manager installs the latest `@charmland/crush`                   |
| APT, DNF, YUM, Zypper, or FreeBSD `pkg` | The system package manager, with `sudo`                                           |
| paru or yay, from the AUR               | The AUR helper, in the terminal, so you can answer its questions                  |
| `go install`                            | `go install github.com/charmbracelet/crush@latest`, into the same directory       |
| A binary from the GitHub release        | Crush downloads the release, checks it against its checksums, and replaces itself |

A few installs are only updated by hand, and the popup says how:

- **Scoop, Winget, and other package managers on Windows**: Windows can't
  replace a program while it runs. Quit Crush, then run the command the
  popup shows, such as `scoop update crush`. A binary from the GitHub
  release still updates itself on Windows.
- **Nix**: update your flake or channel.
- **pacman**, from the Arch repositories: update it with the rest of your
  system, `sudo pacman -Syu`. Arch doesn't support updating one package on
  its own.
- **The AUR** without paru or yay: update it with your AUR helper.

When the package manager is done, Crush checks that the new version is
installed. Sometimes a package manager gets a release a little later than
GitHub, as a Homebrew tap can. If it doesn't have the new version yet, Crush
says so, and you can try again later.

If several Crush windows install the same update at once, one installs it
and the others wait for it.

If you quit Crush during an update, a download from GitHub stops, and the
next update starts it over. A package manager finishes what it started, and
a Crush you start meanwhile waits for it.

## Administrator rights

When the update needs administrator rights, such as for a system package or a
binary in a directory you can't write to, Crush runs it with `sudo`. If sudo
needs your password, Crush hands the terminal to sudo to ask for it, then
goes back to installing the update. Crush never sees your password.

On Windows, run `crush update` in a terminal opened as administrator.

## Updating automatically

To install new versions as soon as Crush starts, without the popup, turn on
`auto-update`:

<code-group>

```bash title="crushrc"
option auto-update
```

```json title="crush.json"
{
  "options": { "auto_update": true }
}
```

</code-group>

Crush installs the update in the background and says in the status bar when
it's ready. The new version runs the next time you start Crush, or right away
with **Restart to Update** in the commands. Its release notes open when it
first starts. Updates that need your password or a terminal are still offered
in the popup.

## Turning the popup off

<code-group>

```bash title="crushrc"
option ui update-prompt false
```

```json title="crush.json"
{
  "options": { "tui": { "update_prompt": false } }
}
```

</code-group>

With the popup off, a short message in the status bar says when a new version
is out, and **Update Crush** in the commands opens the popup.

## Updating from the terminal

`crush update` installs the new version the same way, from the terminal:

```bash
# Update Crush
crush update

# Only check whether a new version is out, and how it would be installed
crush update --check
```

## GitHub rate limits

Crush asks GitHub for the latest release, and GitHub limits how often you can
ask without signing in. If you reach the limit, which is more likely behind a
shared network address, set `GITHUB_TOKEN` (or `GH_TOKEN`) to a GitHub token.
Crush only sends it to GitHub's API.
