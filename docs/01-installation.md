---
title: Installation
summary: Install Crush with your preferred package manager, binary release, or Go toolchain.
description: Follow Crush installation for macOS, Linux, Windows, and BSD, including Homebrew, npm, Nix, Debian, Fedora, Winget, Scoop, FreeBSD pkg, binaries, and Go source installs.
tags: Installation, Homebrew, NPM, Nix, Winget, Scoop
---

<callout type="warn">
Productivity may increase when using Crush and you may find yourself nerd
sniped when first using the application. If the symptoms persist, join the
[Slack](https://charm.land/slack) or [Discord](https://charm.land/discord) and nerd snipe the rest of us.
</callout>

Use a package manager:

<code-group>

```bash title="Homebrew"
# Homebrew
brew install charmbracelet/tap/crush
```

```bash title="NPM"
# NPM (macOS, Linux, and Windows)
npm install -g @charmland/crush
```

```bash title="Arch Linux (btw)"
# Arch Linux (btw)
yay -S crush
```

```bash title="Nix"
# Nix
nix run github:numtide/nix-ai-tools#crush
```

```bash title="FreeBSD"
# FreeBSD
pkg install crush
```

</code-group>

Windows users:

<code-group>

```bash title="Winget"
# Winget
winget install charmbracelet.crush
```

```bash title="Scoop"
# Scoop
scoop bucket add charm https://github.com/charmbracelet/scoop-bucket.git
scoop install crush
```

</code-group>

### Nix (NUR)

Crush is available via the official Charm [NUR](https://github.com/nix-community/NUR) in `nur.repos.charmbracelet.crush`, which is the most up-to-date way to get Crush in Nix.

You can also try out Crush via the NUR with `nix-shell`:

```bash
# Add the NUR channel.
nix-channel --add https://github.com/nix-community/NUR/archive/main.tar.gz nur
nix-channel --update

# Get Crush in a Nix shell.
nix-shell -p '(import <nur> { pkgs = import <nixpkgs> {}; }).repos.charmbracelet.crush'
```

### NixOS & Home Manager Module Usage via NUR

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

Or, download it:

- [Packages][releases] are available in Debian and RPM formats
- [Binaries][releases] are available for Linux, macOS, Windows, FreeBSD, OpenBSD, NetBSD, and Android (arm64 only)

[releases]: https://github.com/charmbracelet/crush/releases

### Android

Crush releases only support arm64 on Android. Download
[`crush_<version>_Android_arm64.tar.gz`][releases] for your device.
Go requires external (cgo) linking for native `android/amd64` builds, so
we skip that target when building releases with `CGO_ENABLED=0`.

Running the arm64 binary through ARM translation on an x86_64 emulator
currently crashes in the Go runtime before `main` runs
([crush#4433](https://github.com/charmbracelet/crush/issues/4433)).
The runtime fix tracked in [golang/go#83280](https://github.com/golang/go/issues/83280)
addresses this translation crash. It doesn't add native `android/amd64` support.

### Install with Go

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
