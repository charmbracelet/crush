---
title: Installation
summary: Crush ships as a single binary and installs on macOS, Linux, Windows, FreeBSD, and more.
description: Install Crush with npm, Homebrew, Nix, apt, dnf, Winget, Scoop, pkg, or from source with Go.
tags: installation, setup, npm, homebrew, nix, windows
---

Pick your poison:

| Platform | Jump to |
|----------|---------|
| Anywhere with Node | [npm](#npm) |
| macOS | [Homebrew](#macos) |
| Linux | [Arch](#arch-linux-btw), [Nix](#nix), [Debian/Ubuntu](#debianubuntu), [Fedora/RHEL](#fedorarhel) |
| Windows | [Winget](#windows), [Scoop](#windows) |
| FreeBSD | [pkg](#freebsd) |
| Anywhere with Go | [From source](#from-source) |

## npm

The easiest option, and it works anywhere and everywhere Node runs — macOS,
Linux, Windows:

```bash
npm install -g @charmland/crush
```

## macOS

```bash
brew install charmbracelet/tap/crush
```

## Linux

### Arch Linux (btw)

```bash
yay -S crush
```

### Nix

```bash
nix run github:numtide/nix-ai-tools#crush
```

#### Nix (NUR)

Crush is available via the official Charm [NUR](https://github.com/nix-community/NUR) in `nur.repos.charmbracelet.crush`, which is the most up-to-date way to get Crush in Nix.

You can also try out Crush via the NUR with `nix-shell`:

```bash
# Add the NUR channel.
nix-channel --add https://github.com/nix-community/NUR/archive/main.tar.gz nur
nix-channel --update

# Get Crush in a Nix shell.
nix-shell -p '(import <nur> { pkgs = import <nixpkgs> {}; }).repos.charmbracelet.crush'
```

##### NixOS & Home Manager Module Usage via NUR

Crush provides NixOS and Home Manager modules via NUR.
You can use these modules directly in your flake by importing them from NUR. Since it auto detects whether it's a home manager or nixos context you can use the import the exact same way :)

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    nur.url = "github:nix-community/NUR";
  };

  outputs = { self, nixpkgs, nur, ... }: {
    nixosConfigurations.your-hostname = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        nur.modules.nixos.default
        nur.repos.charmbracelet.modules.crush
        {
          programs.crush = {
            enable = true;
            settings = {
              providers = {
                openai = {
                  id = "openai";
                  name = "OpenAI";
                  base_url = "https://api.openai.com/v1";
                  type = "openai";
                  api_key = "sk-fake123456789abcdef...";
                  models = [
                    {
                      id = "gpt-5.6-sol";
                      name = "GPT-5.6 Sol";
                    }
                  ];
                };
              };
              lsp = {
                go = { command = "gopls"; enabled = true; };
                nix = { command = "nil"; enabled = true; };
              };
              options = {
                context_paths = [ "/etc/nixos/configuration.nix" ];
                tui = { compact_mode = true; };
                debug = false;
              };
            };
          };
        }
      ];
    };
  };
}
```

### Debian/Ubuntu

```bash
sudo mkdir -p /etc/apt/keyrings
curl -fsSL https://repo.charm.sh/apt/gpg.key | sudo gpg --dearmor -o /etc/apt/keyrings/charm.gpg
echo "deb [signed-by=/etc/apt/keyrings/charm.gpg] https://repo.charm.sh/apt/ * *" | sudo tee /etc/apt/sources.list.d/charm.list
sudo apt update && sudo apt install crush
```

### Fedora/RHEL

```bash
echo '[charm]
name=Charm
baseurl=https://repo.charm.sh/yum/
enabled=1
gpgcheck=1
gpgkey=https://repo.charm.sh/yum/gpg.key' | sudo tee /etc/yum.repos.d/charm.repo
sudo yum install crush
```

## Windows

```bash
# Winget
winget install charmbracelet.crush

# Scoop
scoop bucket add charm https://github.com/charmbracelet/scoop-bucket.git
scoop install crush
```

## FreeBSD

```bash
pkg install crush
```

## From source

Or just install it with Go:

```
go install github.com/charmbracelet/crush@latest
```

On illumos (OpenIndiana, OmniOS), the command above works as-is. Only native
OS notifications are unavailable there; terminal-based notifications (OSC) and
the terminal bell still work. On Oracle Solaris, add `-tags sqlite3_dotlk` so
the local database uses dot-file locking:

```
go install -tags sqlite3_dotlk github.com/charmbracelet/crush@latest
```

## Binaries

Or, download it:

- [Packages][releases] are available in Debian and RPM formats
- [Binaries][releases] are available for Linux, macOS, Windows, FreeBSD, OpenBSD, and NetBSD

## Updating

Crush offers new versions when they come out, and installs them the same way
you installed Crush. You can also run `crush update`. See
[Updating Crush](/advanced/updates).

[releases]: https://github.com/charmbracelet/crush/releases
