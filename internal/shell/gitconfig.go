package shell

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/env"
)

// Unapproved git runs with [withGitHardening], and [UntrustedGitConfig]
// sends repository config that could still run a program to the prompt.
//
// The check is best effort: it judges the config git loads for the
// repository and its populated submodules, and prompts for whatever it
// can't vouch for, but it does not model everything git can do. It needs
// git 2.31. Gits that ignore safe.bareRepository (< 2.37) still prompt for
// a nested repository, since the check finds it by plain discovery. Inline
// submodule diffs, which enter any submodule a commit names, prompt: the
// --submodule flag is denied, and so is any diff.submodule but log or short.
//
// Known gap: gits before 2.45 ignore GIT_NO_LAZY_FETCH, so a hostile config
// in a submodule git dir the check doesn't read, one that is unpopulated or
// reached through a commit, can still run core.sshCommand through a lazy
// fetch, as under `git grep --recurse-submodules <rev>`.

// gitHardeningConfig is forced through the environment, which outranks every
// config file and reaches submodules.
var gitHardeningConfig = [][2]string{
	// Runs on every index refresh: status, diff, ls-files, blame, grep.
	{"core.fsmonitor", "false"},
	// post-index-change runs when an index refresh rewrites the index.
	{"core.hooksPath", os.DevNull},
	// A committed directory holding HEAD, objects/, refs/ and config is
	// otherwise a repository with config of the committer's choosing.
	{"safe.bareRepository", "explicit"},
}

// gitHardeningVars stops a partial clone's lazy fetch, which runs
// core.sshCommand. diff.external can't be emptied without breaking git diff.
var gitHardeningVars = []string{"GIT_NO_LAZY_FETCH=1"}

// withGitHardening returns env with [gitHardeningConfig] appended to any
// GIT_CONFIG_COUNT entries already present and [gitHardeningVars] forced.
// It must run after [withNonInteractiveEnv], which drops an earlier run's
// entries and adds the pinentry wrapper's.
func withGitHardening(env []string) []string {
	count := 0
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			// A bogus count makes git refuse to start, so restarting at
			// zero loses nothing that worked.
			count, _ = strconv.Atoi(v)
			count = max(count, 0)
		}
	}
	drop := map[string]bool{"GIT_CONFIG_COUNT": true}
	for _, kv := range gitHardeningVars {
		key, _, _ := strings.Cut(kv, "=")
		drop[key] = true
	}
	for i := range gitHardeningConfig {
		drop[fmt.Sprintf("GIT_CONFIG_KEY_%d", count+i)] = true
		drop[fmt.Sprintf("GIT_CONFIG_VALUE_%d", count+i)] = true
	}
	result := make([]string, 0, len(env)+2*len(gitHardeningConfig)+len(gitHardeningVars)+1)
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); !drop[key] {
			result = append(result, kv)
		}
	}
	for i, kv := range gitHardeningConfig {
		result = append(result,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", count+i, kv[0]),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", count+i, kv[1]),
		)
	}
	result = append(result, gitHardeningVars...)
	return append(result, fmt.Sprintf("GIT_CONFIG_COUNT=%d", count+len(gitHardeningConfig)))
}

// inertGitKeys are the repository config keys, by section, that can't make
// read-only git run a program; nil admits the whole section. A name such as
// "*.url" is a key under any subsection, so "submodule" admits
// submodule.active and submodule.<name>.url but not submodule.<name>.update,
// which can name a command. The remote, branch, pull, push, init, commit and
// maintenance keys are only read by commands that prompt anyway.
var inertGitKeys = map[string][]string{
	"core": {
		"repositoryformatversion", "filemode", "bare", "logallrefupdates",
		"ignorecase", "precomposeunicode", "worktree", "symlinks",
		"autocrlf", "hookspath", "fsmonitor", "sparsecheckout",
		"sparsecheckoutcone", "untrackedcache", "splitindex",
	},
	"extensions": {"objectformat", "refstorage", "worktreeconfig", "relativeworktrees"},
	"remote":     {"*.url", "*.fetch", "*.pushurl", "*.tagopt", "*.gh-resolved"},
	"branch": {
		"*.remote", "*.merge", "*.rebase", "*.pushremote", "*.description",
		"*.vscode-merge-base",
	},
	"index": {"sparse", "version"},
	// `git clone --recurse-submodules` writes submodule.active, a pathspec.
	"submodule": {"active", "*.url", "*.active"},
	// `git maintenance start` writes auto and strategy. Maintenance tasks
	// are built in, so no key in the section names a program.
	"maintenance": {"auto", "strategy"},
	"user":        nil,
	"pull":        nil,
	"push":        nil,
	"init":        nil,
	"commit":      {"gpgsign"},
	"gpg":         {"format"},
	// Git LFS writes lfs.<url>.access after authenticating. Other lfs keys,
	// such as lfs.customtransfer.<name>.path, name programs.
	"lfs": {"repositoryformatversion", "*.access"},
}

// inertGitKey reports whether a key, as `git config --list` prints it with
// section and name lowercased, is in [inertGitKeys].
func inertGitKey(key string) bool {
	section, rest, ok := strings.Cut(key, ".")
	names, known := inertGitKeys[section]
	if !ok || !known {
		return false
	}
	if names == nil {
		return true
	}
	name := rest
	if i := strings.LastIndex(rest, "."); i >= 0 {
		name = "*." + rest[i+1:]
	}
	return slices.Contains(names, name)
}

// UntrustedGitConfig reports whether git in dir, or in a populated
// submodule, would read repository config outside [inertGitKeys], or the
// check could not finish; reason says why. User config is not judged. It
// judges git as a command run under ctx (see [BaseEnv]).
// Verdicts are cached until a file they were read from changes.
func UntrustedGitConfig(ctx context.Context, dir string) (reason string, untrusted bool) {
	return gitConfigVerdicts.check(ctx, dir)
}

// checkGitConfig is the uncached check, also returning the files whose
// change could change the verdict.
func checkGitConfig(ctx context.Context, dir string) (string, bool, []string) {
	environ := BaseEnv(ctx, os.Environ)
	vars := env.Parse(environ)
	for _, name := range gitLocationVars {
		if _, ok := env.Lookup(vars, name); ok {
			// Not cached: no file stamps a variable.
			return fmt.Sprintf("%s is set, so git may load config the check did not read", name), true, nil
		}
	}
	base := withNonInteractiveEnv(withoutEnv(environ, probeUnsetVars...))
	c := gitChecker{base: base, env: withGitHardening(base), seen: map[string]bool{}}
	reason, untrusted := c.check(ctx, dir)
	if c.failed {
		return reason, untrusted, nil // Not cached, so the check is retried.
	}
	return reason, untrusted, c.stamps
}

// userGitConfigFiles returns the global and system config files git reads
// with environ, existing or not, so that creating one changes a stamp. The
// default system file's path is built into git, so it is only stamped from
// the config listing, once it exists.
func userGitConfigFiles(environ []string) []string {
	vars := env.Parse(environ)
	get := func(name string) string {
		v, _ := env.Lookup(vars, name)
		return v
	}
	var files []string
	if path, ok := env.Lookup(vars, "GIT_CONFIG_GLOBAL"); ok {
		files = append(files, path)
	} else {
		home := get("HOME")
		xdg := cmp.Or(get("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
		files = append(files, filepath.Join(xdg, "git", "config"), filepath.Join(home, ".gitconfig"))
	}
	if path := get("GIT_CONFIG_SYSTEM"); path != "" {
		files = append(files, path)
	}
	return files
}

// gitConfigFileVar names a file that `git config` reads in place of every
// other config file. Only `git config` honors it, so the probe must not:
// it would judge that file while other git commands load the repository's.
// The other variables that choose config, such as GIT_CONFIG_GLOBAL and
// GIT_CONFIG_PARAMETERS, are the user's and apply to the probe and the real
// run alike.
const gitConfigFileVar = "GIT_CONFIG"

// gitLocationVars choose the repository, work tree or index git uses in
// place of the ones found from its directory. Combinations can make git
// load a repository other than the one the probe finds, so rather than
// model them, the check fails closed when any is set. GIT_INDEX_FILE is
// here because the index decides which submodules git enters. The object
// directory variables are not: objects don't choose config or the index,
// and inline submodule diffs, which read gitlinks from objects, prompt.
var gitLocationVars = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE"}

// probeUnsetVars are left out of every probe: [gitConfigFileVar], and the
// pathspec modes, which could make the submodule listing's `:/` match
// nothing while git still enters every submodule.
var probeUnsetVars = []string{
	gitConfigFileVar,
	"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
}

// submoduleUnsetVars are the variables git unsets before running in a
// submodule: its local_repo_env, less GIT_CONFIG_PARAMETERS and
// GIT_CONFIG_COUNT, which carry command-line config, and the hardening,
// into submodules.
var submoduleUnsetVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", gitConfigFileVar, "GIT_OBJECT_DIRECTORY",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE",
	"GIT_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

// submoduleEnv returns env as git passes it to a command it runs inside a
// submodule, whose working directory holds the submodule's .git.
func submoduleEnv(env []string) []string {
	return append(withoutEnv(env, submoduleUnsetVars...), "GIT_DIR=.git")
}

// withoutEnv returns a copy of env without the named variables.
func withoutEnv(env []string, names ...string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains(names, key)
	})
}

type gitChecker struct {
	base, env []string
	seen      map[string]bool
	stamps    []string
	failed    bool // The check could not finish, so its verdict is not cached.
}

// fail records an unfinished check, which counts as untrusted.
func (c *gitChecker) fail(reason string) (string, bool) {
	c.failed = true
	return reason, true
}

func (c *gitChecker) check(ctx context.Context, dir string) (string, bool) {
	out, err := probeGit(ctx, dir, c.env, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--absolute-git-dir", "--git-common-dir", "--git-path", "index")
	if err != nil {
		if !isExitError(err) {
			return c.fail(fmt.Sprintf("could not check the git config: %v", err))
		}
		// No work tree under hardened discovery. If plain discovery still
		// finds a repository, it is bare, or one only discovery finds.
		if _, err := probeGit(ctx, dir, c.base, "rev-parse", "--git-dir"); err == nil || !isExitError(err) {
			return "the directory is in a bare repository or one found by discovery", true
		}
		return "", false
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 || slices.ContainsFunc(lines, func(l string) bool { return !filepath.IsAbs(l) }) {
		return c.fail("could not locate the git directory")
	}
	top, gitDir, commonDir, index := lines[0], lines[1], lines[2], lines[3]
	// The git dir holds the config, and a submodule's core.worktree can
	// share its superproject's top, so both name what has been checked.
	// Both paths are canonical, so the recursion visits each pair once.
	seen := gitDir + "\x00" + top
	if c.seen[seen] {
		return "", false
	}
	c.seen[seen] = true
	c.stamps = append(c.stamps, filepath.Join(top, ".git"), filepath.Join(gitDir, "config"),
		filepath.Join(gitDir, "config.worktree"), filepath.Join(commonDir, "config"), index)

	// Probes start in dir, as the real command does, so discovery finds the
	// same repository. Listing every scope, rather than --local or --file,
	// reads what other commands read, worktree config and includes with
	// their conditions included; each entry keeps the scope of the file
	// that included it.
	out, err = probeGit(ctx, dir, c.env, "config", "--list", "--show-scope", "--show-origin", "-z")
	if err != nil {
		return c.fail(fmt.Sprintf("could not read the git config: %v", err))
	}
	// User config is not judged, except diff.submodule, which is at every
	// scope, so its files are stamped too.
	c.stamps = append(c.stamps, userGitConfigFiles(c.base)...)
	// Each entry is "scope NUL origin NUL key LF value NUL". Each origin
	// is stamped before its entry is judged, so a verdict notices a
	// change to any file it rests on, includes among them.
	fields := strings.Split(out, "\x00")
	for i := 0; i+2 < len(fields); i += 3 {
		scope := fields[i]
		if origin, ok := strings.CutPrefix(fields[i+1], "file:"); ok {
			if !filepath.IsAbs(origin) {
				origin = filepath.Join(dir, origin)
			}
			c.stamps = append(c.stamps, origin)
		}
		key, value, _ := strings.Cut(fields[i+2], "\n")
		if scope != "system" && scope != "global" && scope != "command" && !inertGitKey(key) {
			return fmt.Sprintf("%s: %s git config sets %s", top, scope, key), true
		}
		// Inline submodule diffs enter submodules named by any commit, not
		// just the populated ones in the index that are checked below.
		if key == "diff.submodule" && value != "log" && value != "short" {
			return fmt.Sprintf("%s: %s git config sets %s=%s", top, scope, key, value), true
		}
	}

	// Git runs inside populated submodules on behalf of commands such as
	// `git status`, under each submodule's own config.
	out, err = probeGit(ctx, dir, c.env, "ls-files", "-z", "--stage", "--full-name", "--", ":/")
	if err != nil {
		return c.fail(fmt.Sprintf("could not list submodules: %v", err))
	}
	// Git leaves this repository's variables, such as GIT_DIR, behind when
	// it runs in a submodule, so the probes must too. Nested submodules
	// inherit the change, as they do from git.
	c.env, c.base = submoduleEnv(c.env), submoduleEnv(c.base)
	for entry := range strings.SplitSeq(out, "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		sub := filepath.Join(top, filepath.FromSlash(path))
		c.stamps = append(c.stamps, filepath.Join(sub, ".git"))
		if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
			continue
		}
		if reason, untrusted := c.check(ctx, sub); untrusted {
			return reason, true
		}
	}
	return "", false
}

// gitConfigVerdicts caches [UntrustedGitConfig] per directory.
var gitConfigVerdicts gitConfigCache

type gitConfigCache struct {
	mu      sync.Mutex
	entries map[string]gitConfigVerdict
}

type gitConfigVerdict struct {
	reason    string
	untrusted bool
	stamps    map[string]string
	environ   []string // What it was reached with: it holds for no other.
}

func (c *gitConfigCache) check(ctx context.Context, dir string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	environ := BaseEnv(ctx, os.Environ)
	if v, ok := c.entries[dir]; ok && v.stamps != nil && slices.Equal(v.environ, environ) && stampsCurrent(v.stamps) {
		return v.reason, v.untrusted
	}
	reason, untrusted, files := checkGitConfig(ctx, dir)
	if untrusted {
		slog.Debug("Repository git config is not known to be inert", "reason", reason, "dir", dir)
	}
	v := gitConfigVerdict{reason: reason, untrusted: untrusted, environ: environ}
	// A directory outside any repository has nothing to stamp, so it is
	// checked again next time in case a repository appears.
	if len(files) > 0 {
		v.stamps = make(map[string]string, len(files))
		for _, f := range files {
			v.stamps[f] = stamp(f)
		}
	}
	if c.entries == nil {
		c.entries = map[string]gitConfigVerdict{}
	}
	c.entries[dir] = v
	return reason, untrusted
}

func stampsCurrent(stamps map[string]string) bool {
	for f, s := range stamps {
		if stamp(f) != s {
			return false
		}
	}
	return true
}

// stamp identifies a file's current version, including its absence.
func stamp(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

// gitProbeTimeout bounds each git process the check starts.
const gitProbeTimeout = 5 * time.Second

// HardenedGit runs git with args in dir straight from os/exec, with the
// environment and hardening an unapproved shell command gets, and returns
// its standard output. It is for read-only git Crush runs on its own, after
// [UntrustedGitConfig] has cleared the repository.
func HardenedGit(ctx context.Context, dir string, args ...string) (string, error) {
	env := append(withoutHerdrEnv(BaseEnv(ctx, os.Environ)), CrushEnvMarkers()...)
	// Background reads must not take index.lock from under the user's git.
	env = append(env, "GIT_OPTIONAL_LOCKS=0")
	return probeGit(ctx, dir, withGitHardening(withNonInteractiveEnv(env)), args...)
}

// gitProbeKillTimeout is how long an interrupted git gets before SIGKILL.
const gitProbeKillTimeout = 500 * time.Millisecond

// probeGit runs git with args in dir and returns its standard output. On
// timeout it kills git's whole process group, as the shell does.
func probeGit(ctx context.Context, dir string, environ []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitProbeTimeout)
	defer cancel()
	path, err := env.LookPath(environ, "git")
	if err != nil {
		return "", err
	}
	var stdout bytes.Buffer
	cmd := &exec.Cmd{
		Path:   path,
		Args:   append([]string{"git"}, args...),
		Dir:    dir,
		Env:    environ,
		Stdout: &stdout,
	}
	if err := runProcessGroup(ctx, cmd, gitProbeKillTimeout); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	return stdout.String(), nil
}

// isExitError reports whether git ran and exited non-zero, as opposed to
// not starting or being cut off.
func isExitError(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}
