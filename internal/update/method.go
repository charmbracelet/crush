package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// npmPackage is the npm package Crush is published as.
const npmPackage = "@charmland/crush@latest"

// Method is how Crush was installed, which decides how it updates.
type Method struct {
	// Name says how Crush was installed, for messages: "Homebrew", "npm",
	// or "GitHub" when the release binary is replaced in place.
	Name string
	// Steps are the commands that update Crush, run in order. They are
	// empty for the binary method, which downloads the release itself.
	Steps [][]string
	// Env is added to the environment of the steps.
	Env []string
	// Root is true when updating needs administrator rights, which the
	// steps and the binary replacement get from sudo.
	Root bool
	// Interactive is true when the steps must own the terminal, like AUR
	// helpers that ask questions while they build.
	Interactive bool
	// Manual is set when Crush cannot update itself, and tells the user
	// how to do it instead.
	Manual string
	// Executable is the file the binary method replaces.
	Executable string
}

// Via says how the update is installed, for messages: "with Homebrew", or
// "from GitHub" for the binary method.
func (m Method) Via() string {
	if len(m.Steps) == 0 {
		return "from " + m.Name
	}
	return "with " + m.Name
}

// Target is the Crush the update replaces: the executable for the binary
// method, and otherwise the crush the user starts, which the package
// manager owns.
func (m Method) Target() string {
	if m.Executable != "" {
		return m.Executable
	}
	return Launcher()
}

// Automatic reports whether Crush can install the update itself.
func (m Method) Automatic() bool {
	return m.Manual == ""
}

// Unattended reports whether the update can run without the user: it is
// automatic and needs no terminal and no password.
func (m Method) Unattended(sudoReady bool) bool {
	return m.Automatic() && !m.Interactive && (!m.Root || sudoReady)
}

// Command is the update as a shell command line, for messages.
func (m Method) Command() string {
	if len(m.Steps) == 0 {
		if m.Root {
			return "sudo crush update"
		}
		return "crush update"
	}
	lines := make([]string, len(m.Steps))
	for i, step := range m.Steps {
		args := make([]string, len(step))
		for j, arg := range step {
			args[j] = shellQuote(arg)
		}
		lines[i] = strings.Join(args, " ")
		if m.Root {
			lines[i] = "sudo " + lines[i]
		}
	}
	return strings.Join(lines, " && ")
}

// windowsCommand is steps as a command line that PowerShell and cmd.exe
// both run: backslashes are not special in either, and double quotes work
// alike in both.
func windowsCommand(steps [][]string) string {
	lines := make([]string, len(steps))
	for i, step := range steps {
		args := make([]string, len(step))
		for j, arg := range step {
			if arg == "" || strings.ContainsAny(arg, " \t&|<>^;,()'") {
				arg = `"` + arg + `"`
			}
			args[j] = arg
		}
		lines[i] = strings.Join(args, " ")
	}
	return strings.Join(lines, " && ")
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`*?[]{}()<>|&;#~!") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// system is what DetectMethod looks at, so tests can fake it.
type system struct {
	goos string
	// exe is the running executable with links resolved.
	exe  string
	home string
	euid int

	getenv   func(string) string
	lookPath func(string) (string, error)
	exists   func(string) bool
	writable func(dir string) bool
	// output runs a command and returns its trimmed standard output.
	output func(ctx context.Context, name string, args ...string) (string, error)
}

// DetectMethod finds out how the running Crush was installed.
func DetectMethod(ctx context.Context) Method {
	exe, err := os.Executable()
	if err != nil {
		return Method{Name: "an unknown method", Manual: "Crush could not find its own executable to update it."}
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	home, _ := os.UserHomeDir()
	return detect(ctx, system{
		goos:     runtime.GOOS,
		exe:      exe,
		home:     home,
		euid:     os.Geteuid(),
		getenv:   os.Getenv,
		lookPath: exec.LookPath,
		exists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		writable: writable,
		output: func(ctx context.Context, name string, args ...string) (string, error) {
			out, err := exec.CommandContext(ctx, name, args...).Output()
			return strings.TrimSpace(string(out)), err
		},
	})
}

// writable reports whether files can be created in dir.
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".crush-write-test-*")
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(f.Name())
	return true
}

func detect(ctx context.Context, s system) Method {
	return finish(s, method(ctx, s))
}

func method(ctx context.Context, s system) Method {
	slashed := filepath.ToSlash(s.exe)
	lower := strings.ToLower(slashed)
	switch {
	case strings.Contains(lower, "/nix/store/"):
		return Method{Name: "Nix", Manual: "Crush was installed with Nix. Update it with Nix, for example by updating your flake or channel."}
	case strings.Contains(slashed, "/Cellar/crush/"):
		return Method{Name: "Homebrew", Steps: [][]string{{brew(s, slashed, "/Cellar/"), "upgrade", "crush"}}}
	case strings.Contains(slashed, "/Caskroom/crush/"):
		return Method{Name: "Homebrew", Steps: [][]string{{brew(s, slashed, "/Caskroom/"), "upgrade", "--cask", "crush"}}}
	case strings.Contains(lower, "/node_modules/@charmland/crush/"):
		return jsMethod(s, slashed, lower)
	case s.goos == "windows" && strings.Contains(lower, "/scoop/apps/crush/"):
		return Method{Name: "Scoop", Steps: [][]string{{"scoop", "update", "crush"}}}
	case s.goos == "windows" && strings.Contains(lower, "/winget/"):
		return Method{Name: "Winget", Steps: [][]string{{
			"winget", "upgrade", "--id", "charmbracelet.crush", "--exact", "--silent",
			"--accept-package-agreements", "--accept-source-agreements",
		}}}
	}
	if m, ok := goMethod(s); ok {
		return m
	}
	if m, ok := systemPackage(ctx, s); ok {
		return m
	}
	return Method{Name: "GitHub", Executable: s.exe, Root: s.euid != 0 && !s.writable(filepath.Dir(s.exe))}
}

// finish turns a method Crush cannot run into instructions: its program is
// missing, or it needs administrator rights there is no sudo for.
func finish(s system, m Method) Method {
	if !m.Automatic() {
		return m
	}
	if s.goos == "windows" && len(m.Steps) > 0 {
		// Windows cannot replace the files of a program while it runs, so
		// package managers fail to update a running Crush, and Scoop
		// refuses to try. The release binary can move itself aside.
		m.Manual = fmt.Sprintf("Crush was installed with %s, and Windows can't replace Crush while it runs. Quit Crush, then update it with: %s", m.Name, windowsCommand(m.Steps))
		return m
	}
	if len(m.Steps) > 0 {
		if _, err := s.lookPath(m.Steps[0][0]); err != nil {
			m.Manual = fmt.Sprintf("Crush was installed with %s, but %s is not on your PATH. Update it with: %s", m.Name, m.Steps[0][0], m.Command())
			return m
		}
	}
	if !m.Root {
		return m
	}
	if s.goos == "windows" {
		m.Manual = "Updating Crush needs administrator rights. Run crush update in a terminal opened as administrator."
		return m
	}
	if _, err := s.lookPath("sudo"); err != nil {
		asRoot := m
		asRoot.Root = false
		m.Manual = "Updating Crush needs administrator rights. Run this as root: " + asRoot.Command()
	}
	return m
}

// brew returns the brew of the Homebrew prefix the executable lives in,
// falling back to the one on PATH.
func brew(s system, exe, marker string) string {
	prefix, _, _ := strings.Cut(exe, marker)
	if path := filepath.Join(filepath.FromSlash(prefix), "bin", "brew"); s.exists(path) {
		return path
	}
	return "brew"
}

// jsMethod picks the JavaScript package manager that owns the
// node_modules the executable lives in.
func jsMethod(s system, exe, lower string) Method {
	switch {
	case strings.Contains(lower, "/.bun/"):
		return Method{Name: "Bun", Steps: [][]string{{"bun", "add", "--global", npmPackage}}}
	case strings.Contains(lower, "/pnpm/"):
		return Method{Name: "pnpm", Steps: [][]string{{"pnpm", "add", "--global", npmPackage}}}
	case strings.Contains(lower, "/yarn/"):
		return Method{Name: "Yarn", Steps: [][]string{{"yarn", "global", "add", npmPackage}}}
	}
	// npm keeps global packages in <prefix>/lib/node_modules, or in
	// <prefix>/node_modules on Windows. Naming the prefix updates this
	// install even when npm's configured prefix has changed since.
	modules, _, _ := strings.Cut(exe, "/@charmland/crush/")
	prefix := strings.TrimSuffix(modules, "/node_modules")
	if s.goos != "windows" {
		prefix = strings.TrimSuffix(prefix, "/lib")
	}
	return Method{
		Name:  "npm",
		Steps: [][]string{{"npm", "install", "--global", "--prefix", filepath.FromSlash(prefix), npmPackage}},
		Root:  s.euid != 0 && !s.writable(filepath.FromSlash(modules)),
	}
}

// goMethod reports a Crush installed with go install, which lives in GOBIN
// or in the bin directory of a GOPATH entry.
func goMethod(s system) (Method, bool) {
	dir := filepath.Dir(s.exe)
	var bins []string
	if gobin := s.getenv("GOBIN"); gobin != "" {
		bins = append(bins, gobin)
	}
	gopath := s.getenv("GOPATH")
	if gopath == "" && s.home != "" {
		gopath = filepath.Join(s.home, "go")
	}
	for _, p := range filepath.SplitList(gopath) {
		bins = append(bins, filepath.Join(p, "bin"))
	}
	for _, bin := range bins {
		if samePath(s.goos, bin, dir) {
			return Method{
				Name:  "Go",
				Steps: [][]string{{"go", "install", "github.com/charmbracelet/crush@latest"}},
				Env:   []string{"GOBIN=" + dir},
			}, true
		}
	}
	return Method{}, false
}

func samePath(goos, a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if goos == "windows" || goos == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// systemPackage asks the system package managers whether one of them owns
// the executable.
func systemPackage(ctx context.Context, s system) (Method, bool) {
	if s.goos == "windows" || s.goos == "darwin" {
		return Method{}, false
	}
	// Package managers install into system directories, never into home.
	if s.home != "" && strings.HasPrefix(s.exe, s.home+string(filepath.Separator)) {
		return Method{}, false
	}
	root := s.euid != 0
	if pkg := owner(ctx, s, "dpkg-query", "-S", s.exe); pkg != "" {
		// dpkg-query prints "package: /path", where package can carry an
		// architecture: "crush:amd64: /path".
		if i := strings.LastIndex(pkg, ": "); i >= 0 {
			pkg = pkg[:i]
		}
		return Method{Name: "APT", Root: root, Steps: [][]string{
			{"apt-get", "update"},
			{"apt-get", "install", "--only-upgrade", "--yes", pkg},
		}}, true
	}
	if pkg := owner(ctx, s, "rpm", "-qf", "--queryformat", "%{NAME}", s.exe); pkg != "" {
		switch {
		case s.has("dnf"):
			return Method{Name: "DNF", Root: root, Steps: [][]string{{"dnf", "upgrade", "--assumeyes", "--refresh", pkg}}}, true
		case s.has("zypper"):
			return Method{Name: "Zypper", Root: root, Steps: [][]string{{"zypper", "--non-interactive", "update", pkg}}}, true
		default:
			return Method{Name: "YUM", Root: root, Steps: [][]string{{"yum", "update", "--assumeyes", pkg}}}, true
		}
	}
	if pkg := owner(ctx, s, "pacman", "-Qqo", s.exe); pkg != "" {
		if _, err := s.output(ctx, "pacman", "-Qqm", pkg); err != nil {
			// Packages from the sync repositories only update together
			// with the rest of the system: updating one alone is a
			// partial upgrade, which Arch does not support.
			return Method{Name: "pacman", Manual: "Crush was installed with pacman. Update it together with the rest of your system: sudo pacman -Syu"}, true
		}
		// A foreign package came from the AUR, which only AUR helpers
		// update. They ask questions and run sudo themselves.
		for _, helper := range []string{"paru", "yay"} {
			if s.has(helper) {
				return Method{Name: helper, Interactive: true, Steps: [][]string{{helper, "-S", "--needed", pkg}}}, true
			}
		}
		return Method{Name: "the AUR", Manual: "Crush was installed from the AUR. Update it with your AUR helper, for example: yay -S " + pkg}, true
	}
	if pkg := owner(ctx, s, "pkg", "which", "-q", s.exe); pkg != "" {
		return Method{Name: "pkg", Root: root, Steps: [][]string{{"pkg", "upgrade", "--yes", "crush"}}}, true
	}
	return Method{}, false
}

// owner asks a package manager which package owns the executable, and
// returns "" when it is missing or the file is not packaged.
func owner(ctx context.Context, s system, name string, args ...string) string {
	if !s.has(name) {
		return ""
	}
	out, err := s.output(ctx, name, args...)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(out, "\n")
	return strings.TrimSpace(line)
}

func (s system) has(name string) bool {
	_, err := s.lookPath(name)
	return err == nil
}
