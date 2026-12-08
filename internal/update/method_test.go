package update

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeSystem is a Linux machine with nothing installed, which tests then
// furnish.
func fakeSystem(exe string) system {
	return system{
		goos:     "linux",
		exe:      exe,
		home:     "/home/me",
		euid:     1000,
		getenv:   func(string) string { return "" },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		exists:   func(string) bool { return false },
		writable: func(string) bool { return true },
		output: func(context.Context, string, ...string) (string, error) {
			return "", errors.New("not owned")
		},
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	for _, tc := range []struct {
		name  string
		setup func(*system)
		exe   string
		want  Method
	}{
		{
			name: "nix",
			exe:  "/nix/store/abc-crush-0.105.0/bin/crush",
			want: Method{Name: "Nix", Manual: "Crush was installed with Nix. Update it with Nix, for example by updating your flake or channel."},
		},
		{
			name: "homebrew formula uses the brew of its prefix",
			exe:  "/opt/homebrew/Cellar/crush/0.105.0/bin/crush",
			setup: func(s *system) {
				s.exists = func(p string) bool { return filepath.ToSlash(p) == "/opt/homebrew/bin/brew" }
			},
			want: Method{Name: "Homebrew", Steps: [][]string{{"/opt/homebrew/bin/brew", "upgrade", "crush"}}},
		},
		{
			name: "homebrew cask",
			exe:  "/opt/homebrew/Caskroom/crush/0.105.0/crush",
			want: Method{Name: "Homebrew", Steps: [][]string{{"brew", "upgrade", "--cask", "crush"}}},
		},
		{
			name: "npm updates the prefix it was installed in",
			exe:  "/home/me/.nvm/versions/node/v22/lib/node_modules/@charmland/crush/bin/crush",
			want: Method{Name: "npm", Steps: [][]string{{"npm", "install", "--global", "--prefix", "/home/me/.nvm/versions/node/v22", npmPackage}}},
		},
		{
			name:  "npm in a root owned prefix needs sudo",
			exe:   "/usr/lib/node_modules/@charmland/crush/bin/crush",
			setup: func(s *system) { s.writable = func(string) bool { return false } },
			want:  Method{Name: "npm", Root: true, Steps: [][]string{{"npm", "install", "--global", "--prefix", "/usr", npmPackage}}},
		},
		{
			name: "bun",
			exe:  "/home/me/.bun/install/global/node_modules/@charmland/crush/bin/crush",
			want: Method{Name: "Bun", Steps: [][]string{{"bun", "add", "--global", npmPackage}}},
		},
		{
			name: "pnpm",
			exe:  "/home/me/.local/share/pnpm/global/5/node_modules/@charmland/crush/bin/crush",
			want: Method{Name: "pnpm", Steps: [][]string{{"pnpm", "add", "--global", npmPackage}}},
		},
		{
			name:  "scoop",
			exe:   `C:/Users/me/scoop/apps/crush/current/crush.exe`,
			setup: func(s *system) { s.goos = "windows" },
			want: Method{
				Name:   "Scoop",
				Steps:  [][]string{{"scoop", "update", "crush"}},
				Manual: "Crush was installed with Scoop, and Windows can't replace Crush while it runs. Quit Crush, then update it with: scoop update crush",
			},
		},
		{
			name:  "winget",
			exe:   `C:/Users/me/AppData/Local/Microsoft/WinGet/Packages/charmbracelet.crush_Microsoft.Winget.Source/crush.exe`,
			setup: func(s *system) { s.goos = "windows" },
			want: Method{
				Name: "Winget",
				Steps: [][]string{{
					"winget", "upgrade", "--id", "charmbracelet.crush", "--exact", "--silent",
					"--accept-package-agreements", "--accept-source-agreements",
				}},
				Manual: "Crush was installed with Winget, and Windows can't replace Crush while it runs. Quit Crush, then update it with: " +
					"winget upgrade --id charmbracelet.crush --exact --silent --accept-package-agreements --accept-source-agreements",
			},
		},
		{
			name: "go install into the default GOPATH",
			exe:  "/home/me/go/bin/crush",
			want: Method{Name: "Go", Steps: [][]string{{"go", "install", "github.com/charmbracelet/crush@latest"}}, Env: []string{"GOBIN=/home/me/go/bin"}},
		},
		{
			name: "go install into GOBIN",
			exe:  "/opt/gobin/crush",
			setup: func(s *system) {
				s.getenv = func(k string) string {
					if k == "GOBIN" {
						return "/opt/gobin"
					}
					return ""
				}
			},
			want: Method{Name: "Go", Steps: [][]string{{"go", "install", "github.com/charmbracelet/crush@latest"}}, Env: []string{"GOBIN=/opt/gobin"}},
		},
		{
			name:  "apt",
			exe:   "/usr/bin/crush",
			setup: owns("dpkg-query", "crush: /usr/bin/crush", "apt-get"),
			want: Method{Name: "APT", Root: true, Steps: [][]string{
				{"apt-get", "update"},
				{"apt-get", "install", "--only-upgrade", "--yes", "crush"},
			}},
		},
		{
			name:  "apt as root needs no sudo",
			exe:   "/usr/bin/crush",
			setup: func(s *system) { owns("dpkg-query", "crush:amd64: /usr/bin/crush", "apt-get")(s); s.euid = 0 },
			want: Method{Name: "APT", Steps: [][]string{
				{"apt-get", "update"},
				{"apt-get", "install", "--only-upgrade", "--yes", "crush:amd64"},
			}},
		},
		{
			name: "dnf",
			exe:  "/usr/bin/crush",
			setup: func(s *system) {
				owns("rpm", "crush")(s)
				s.lookPath = only("rpm", "dnf", "sudo")
			},
			want: Method{Name: "DNF", Root: true, Steps: [][]string{{"dnf", "upgrade", "--assumeyes", "--refresh", "crush"}}},
		},
		{
			name: "aur packages update with the aur helper in the terminal",
			exe:  "/usr/bin/crush",
			setup: func(s *system) {
				s.lookPath = only("pacman", "yay", "sudo")
				s.output = func(_ context.Context, name string, args ...string) (string, error) {
					return "crush-bin", nil
				}
			},
			want: Method{Name: "yay", Interactive: true, Steps: [][]string{{"yay", "-S", "--needed", "crush-bin"}}},
		},
		{
			name: "repository packages update with the system",
			exe:  "/usr/bin/crush",
			setup: func(s *system) {
				s.lookPath = only("pacman", "yay", "sudo")
				s.output = func(_ context.Context, name string, args ...string) (string, error) {
					if args[0] == "-Qqm" {
						return "", errors.New("not foreign")
					}
					return "crush", nil
				}
			},
			want: Method{Name: "pacman", Manual: "Crush was installed with pacman. Update it together with the rest of your system: sudo pacman -Syu"},
		},
		{
			name: "a downloaded binary is replaced in place",
			exe:  "/home/me/.local/bin/crush",
			want: Method{Name: "GitHub", Executable: "/home/me/.local/bin/crush"},
		},
		{
			name:  "a binary in a root owned directory needs sudo",
			exe:   "/usr/local/bin/crush",
			setup: func(s *system) { s.writable = func(string) bool { return false } },
			want:  Method{Name: "GitHub", Executable: "/usr/local/bin/crush", Root: true},
		},
		{
			name: "without sudo the user is told to update as root",
			exe:  "/usr/local/bin/crush",
			setup: func(s *system) {
				s.writable = func(string) bool { return false }
				s.lookPath = only()
			},
			want: Method{Name: "GitHub", Executable: "/usr/local/bin/crush", Root: true, Manual: "Updating Crush needs administrator rights. Run this as root: crush update"},
		},
		{
			name: "without sudo a system package is updated as root",
			exe:  "/usr/bin/crush",
			setup: func(s *system) {
				owns("dpkg-query", "crush: /usr/bin/crush", "apt-get")(s)
				s.lookPath = only("dpkg-query", "apt-get")
			},
			want: Method{
				Name: "APT", Root: true,
				Steps: [][]string{
					{"apt-get", "update"},
					{"apt-get", "install", "--only-upgrade", "--yes", "crush"},
				},
				Manual: "Updating Crush needs administrator rights. Run this as root: apt-get update && apt-get install --only-upgrade --yes crush",
			},
		},
		{
			name: "a missing package manager is reported",
			exe:  "/home/me/.local/share/pnpm/global/5/node_modules/@charmland/crush/bin/crush",
			setup: func(s *system) {
				s.lookPath = only()
			},
			want: Method{Name: "pnpm", Steps: [][]string{{"pnpm", "add", "--global", npmPackage}}, Manual: "Crush was installed with pnpm, but pnpm is not on your PATH. Update it with: pnpm add --global @charmland/crush@latest"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := fakeSystem(filepath.FromSlash(tc.exe))
			if tc.setup != nil {
				tc.setup(&s)
			}
			got := detect(ctx, s)
			if tc.want.Executable != "" {
				tc.want.Executable = filepath.FromSlash(tc.want.Executable)
			}
			for i, step := range tc.want.Steps {
				for j, arg := range step {
					if strings.HasPrefix(arg, "/") {
						tc.want.Steps[i][j] = filepath.FromSlash(arg)
					}
				}
			}
			for i, kv := range tc.want.Env {
				if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(v, "/") {
					tc.want.Env[i] = k + "=" + filepath.FromSlash(v)
				}
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// owns makes the named package manager report that it owns the executable,
// with tools also on PATH.
func owns(manager, out string, tools ...string) func(*system) {
	return func(s *system) {
		s.lookPath = only(append(tools, manager, "sudo")...)
		s.output = func(_ context.Context, name string, _ ...string) (string, error) {
			if name == manager {
				return out, nil
			}
			return "", errors.New("not owned")
		}
	}
}

// only makes these programs, and no others, available on PATH.
func only(names ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		if slices.Contains(names, name) {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
}

// TestDetectOnWindows verifies that package managers, which cannot replace
// a running Crush on Windows, say what to run once Crush has quit, while
// the release binary still updates itself.
func TestDetectOnWindows(t *testing.T) {
	t.Parallel()

	windows := func(exe string) system {
		s := fakeSystem(filepath.FromSlash(exe))
		s.goos = "windows"
		s.home = filepath.FromSlash("C:/Users/John Doe")
		return s
	}

	got := detect(t.Context(), windows("C:/Users/John Doe/AppData/Roaming/npm/node_modules/@charmland/crush/bin/crush.exe"))
	require.False(t, got.Automatic())
	require.Equal(t, "Crush was installed with npm, and Windows can't replace Crush while it runs. Quit Crush, then update it with: "+
		`npm install --global --prefix "`+filepath.FromSlash("C:/Users/John Doe/AppData/Roaming/npm")+`" @charmland/crush@latest`, got.Manual)

	// GOBIN, because the GOPATH list splits at the drive's colon on hosts
	// other than Windows.
	s := windows("C:/Users/John Doe/go/bin/crush.exe")
	s.getenv = func(key string) string {
		if key == "GOBIN" {
			return filepath.FromSlash("C:/Users/John Doe/go/bin")
		}
		return ""
	}
	got = detect(t.Context(), s)
	require.Equal(t, "Go", got.Name)
	require.Equal(t, "Crush was installed with Go, and Windows can't replace Crush while it runs. Quit Crush, then update it with: "+
		"go install github.com/charmbracelet/crush@latest", got.Manual)

	got = detect(t.Context(), windows("C:/Tools/crush.exe"))
	require.Equal(t, "GitHub", got.Name)
	require.True(t, got.Automatic(), "the release binary moves itself aside")
}

func TestMethodCommand(t *testing.T) {
	t.Parallel()

	require.Equal(t, "crush update", Method{Name: "GitHub"}.Command())
	require.Equal(t, "sudo crush update", Method{Name: "GitHub", Root: true}.Command())
	require.Equal(t,
		"sudo apt-get update && sudo apt-get install --only-upgrade --yes crush",
		Method{Root: true, Steps: [][]string{
			{"apt-get", "update"},
			{"apt-get", "install", "--only-upgrade", "--yes", "crush"},
		}}.Command(),
	)
	require.Equal(t,
		"npm install --global --prefix '/home/me/my node' @charmland/crush@latest",
		Method{Steps: [][]string{{"npm", "install", "--global", "--prefix", "/home/me/my node", npmPackage}}}.Command(),
	)
}

func TestMethodUnattended(t *testing.T) {
	t.Parallel()

	require.True(t, Method{}.Unattended(false))
	require.False(t, Method{Root: true}.Unattended(false))
	require.True(t, Method{Root: true}.Unattended(true))
	require.False(t, Method{Interactive: true}.Unattended(true))
	require.False(t, Method{Manual: "do it yourself"}.Unattended(true))
}

func TestMethodVia(t *testing.T) {
	t.Parallel()

	require.Equal(t, "from GitHub", Method{Name: "GitHub"}.Via())
	require.Equal(t, "with Homebrew", Method{Name: "Homebrew", Steps: [][]string{{"brew", "upgrade", "crush"}}}.Via())
}
