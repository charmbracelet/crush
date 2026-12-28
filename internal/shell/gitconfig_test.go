package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// gitTestRepo creates a repository with one committed, then modified, file
// and returns its path. It skips the test when git is missing, and on
// Windows, where the canary commands below are not valid.
func gitTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	if runtime.GOOS == "windows" {
		t.Skip("canary commands use POSIX sh")
	}
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644))
	gitRun(t, dir, "add", "a.txt")
	gitRun(t, dir, "commit", "-q", "-m", "initial")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\n"), 0o644))
	return dir
}

// gitRun runs git in dir with the hooks and signing a host might configure
// switched off, failing the test on error.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{
		"-c", "user.email=test@test.com", "-c", "user.name=Test",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "protocol.file.allow=always",
	}, args...)
	cmd := exec.CommandContext(context.Background(), "git", full...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// plainGit runs git in dir the way a user's terminal would, ignoring the
// result. It proves the canary fires when nothing hardens git.
func plainGit(dir string, args ...string) {
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	_ = cmd.Run()
}

// canary returns a path that does not exist yet and a shell command that
// creates it.
func canary(t *testing.T) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "canary")
	return path, fmt.Sprintf("touch '%s'; false", path)
}

func runHardened(t *testing.T, dir, command string) {
	t.Helper()
	sh := NewShell(&Options{WorkingDir: dir, HardenGit: true})
	_, _, _ = sh.Exec(t.Context(), command)
}

func TestHardenedGitIgnoresFsmonitor(t *testing.T) {
	t.Parallel()
	dir := gitTestRepo(t)
	path, cmd := canary(t)
	gitRun(t, dir, "config", "core.fsmonitor", cmd)

	for _, command := range []string{"git status", "git diff", "git ls-files", "git blame a.txt", "git grep a"} {
		runHardened(t, dir, command)
		require.NoFileExists(t, path, "%s ran core.fsmonitor", command)
	}

	plainGit(dir, "status")
	require.FileExists(t, path, "plain git status should run core.fsmonitor, or this test proves nothing")
}

func TestHardenedGitIgnoresHooks(t *testing.T) {
	t.Parallel()

	// withHook returns a repository whose post-index-change hook creates a
	// canary. a.txt is restored to its committed content with a new mtime,
	// so the next status finds stale stat data on a clean file and must
	// rewrite the index, which is what runs the hook. A content change
	// alone only rewrites it when the timestamps happen to be racy. Each
	// run needs a repository of its own, since a status that rewrote the
	// index leaves nothing for the next one to rewrite.
	withHook := func() (string, string) {
		dir := gitTestRepo(t)
		file := filepath.Join(dir, "a.txt")
		require.NoError(t, os.WriteFile(file, []byte("a\n"), 0o644))
		later := time.Now().Add(time.Hour)
		require.NoError(t, os.Chtimes(file, later, later))
		path, cmd := canary(t)
		hook := filepath.Join(dir, ".git", "hooks", "post-index-change")
		require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
		require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\n"+cmd+"\n"), 0o755))
		return dir, path
	}

	dir, path := withHook()
	runHardened(t, dir, "git status")
	require.NoFileExists(t, path, "git status ran the post-index-change hook")

	dir, path = withHook()
	plainGit(dir, "status")
	require.FileExists(t, path, "plain git status should run the hook, or this test proves nothing")
}

func TestHardenedGitIgnoresSubmoduleFsmonitor(t *testing.T) {
	t.Parallel()
	sub := gitTestRepo(t)
	gitRun(t, sub, "commit", "-q", "-am", "second")
	dir := gitTestRepo(t)
	gitRun(t, dir, "submodule", "add", "-q", sub, "sub")
	path, cmd := canary(t)
	gitRun(t, filepath.Join(dir, "sub"), "config", "core.fsmonitor", cmd)

	runHardened(t, dir, "git status")
	require.NoFileExists(t, path, "git status ran the submodule's core.fsmonitor")

	plainGit(dir, "status")
	require.FileExists(t, path, "plain git status should recurse into the submodule, or this test proves nothing")
}

func TestUntrustedGitConfig(t *testing.T) {
	t.Parallel()

	t.Run("clean repository", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		reason, untrusted := UntrustedGitConfig(t.Context(), dir)
		require.False(t, untrusted, reason)
	})

	t.Run("not a repository", func(t *testing.T) {
		t.Parallel()
		gitTestRepo(t) // For the skips.
		reason, untrusted := UntrustedGitConfig(t.Context(), t.TempDir())
		require.False(t, untrusted, reason)
	})

	t.Run("overridable keys are left to the hardening", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		gitRun(t, dir, "config", "core.fsmonitor", "true")
		gitRun(t, dir, "config", "core.hooksPath", ".husky")
		reason, untrusted := UntrustedGitConfig(t.Context(), dir)
		require.False(t, untrusted, reason)
	})

	for _, kv := range [][2]string{
		{"diff.external", "sh evil.sh"},
		{"diff.x.textconv", "sh evil.sh"},
		{"diff.My.Driver.command", "sh evil.sh"},
		{"filter.x.clean", "sh evil.sh"},
		{"filter.x.process", "sh evil.sh"},
		{"gpg.program", "sh evil.sh"},
		{"gpg.ssh.program", "sh evil.sh"},
		{"core.sshCommand", "sh evil.sh"},
		{"core.gitProxy", "sh evil.sh"},
		{"remote.origin.uploadpack", "sh evil.sh"},
		{"remote.origin.promisor", "true"},
		{"extensions.partialClone", "origin"},
		{"alias.st", "!sh evil.sh"},
		{"submodule.x.update", "!sh evil.sh"},
		{"lfs.customtransfer.x.path", "sh evil.sh"},
		{"maintenance.x.y", "sh evil.sh"},
	} {
		t.Run(kv[0], func(t *testing.T) {
			t.Parallel()
			dir := gitTestRepo(t)
			gitRun(t, dir, "config", kv[0], kv[1])
			reason, untrusted := UntrustedGitConfig(t.Context(), dir)
			require.True(t, untrusted)
			require.Contains(t, reason, "sets ")
		})
	}

	t.Run("included file", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		inc := filepath.Join(t.TempDir(), "inc")
		require.NoError(t, os.WriteFile(inc, []byte("[diff \"x\"]\n\ttextconv = sh evil.sh\n"), 0o644))
		gitRun(t, dir, "config", "include.path", inc)
		_, untrusted := UntrustedGitConfig(t.Context(), dir)
		require.True(t, untrusted)
	})

	t.Run("submodule config", func(t *testing.T) {
		t.Parallel()
		sub := gitTestRepo(t)
		gitRun(t, sub, "commit", "-q", "-am", "second")
		dir := gitTestRepo(t)
		gitRun(t, dir, "submodule", "add", "-q", sub, "sub")
		reason, untrusted := UntrustedGitConfig(t.Context(), dir)
		require.False(t, untrusted, reason)

		gitRun(t, filepath.Join(dir, "sub"), "config", "filter.x.clean", "sh evil.sh")
		reason, untrusted = UntrustedGitConfig(t.Context(), dir)
		require.True(t, untrusted)
		require.Contains(t, reason, "filter.x.clean")
	})

	t.Run("cache sees a config change", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		var cache gitConfigCache
		reason, untrusted := cache.check(t.Context(), dir)
		require.False(t, untrusted, reason)
		gitRun(t, dir, "config", "filter.x.clean", "sh evil.sh")
		_, untrusted = cache.check(t.Context(), dir)
		require.True(t, untrusted)
	})

	for name, kvs := range map[string][][2]string{
		"tracking": {
			{"branch.main.pushRemote", "origin"},
			{"remote.origin.gh-resolved", "base"},
			{"branch.main.vscode-merge-base", "origin/main"},
		},
		"submodules": {
			{"submodule.active", "."},
			{"submodule.sub.url", "https://example.invalid/sub"},
			{"submodule.sub.active", "true"},
		},
		"maintenance": {
			{"maintenance.auto", "false"},
			{"maintenance.strategy", "incremental"},
		},
		"lfs": {
			{"lfs.repositoryformatversion", "0"},
			{"lfs.https://example.invalid/x.git/info/lfs.access", "basic"},
		},
	} {
		t.Run("inert "+name+" keys", func(t *testing.T) {
			t.Parallel()
			dir := gitTestRepo(t)
			for _, kv := range kvs {
				gitRun(t, dir, "config", kv[0], kv[1])
			}
			reason, untrusted := UntrustedGitConfig(t.Context(), dir)
			require.False(t, untrusted, reason)
		})
	}

	t.Run("clone with submodules and maintenance", func(t *testing.T) {
		t.Parallel()
		sub := gitTestRepo(t)
		gitRun(t, sub, "commit", "-q", "-am", "second")
		super := gitTestRepo(t)
		gitRun(t, super, "submodule", "add", "-q", sub, "sub")
		gitRun(t, super, "commit", "-q", "-am", "add sub")
		dir := filepath.Join(t.TempDir(), "clone")
		gitRun(t, super, "clone", "-q", "--recurse-submodules", super, dir)
		require.Contains(t, gitOutput(t, dir, "config", "--local", "--list"), "submodule.active=")
		// What `git maintenance start` writes, without its scheduler.
		gitRun(t, dir, "config", "maintenance.auto", "false")
		gitRun(t, dir, "config", "maintenance.strategy", "incremental")
		reason, untrusted := UntrustedGitConfig(t.Context(), dir)
		require.False(t, untrusted, reason)
	})

	t.Run("cache sees .git repointed at another gitdir", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		gitRun(t, dir, "worktree", "add", "-q", "-b", "wt", "wt")
		wt := filepath.Join(dir, "wt")
		var cache gitConfigCache
		reason, untrusted := cache.check(t.Context(), wt)
		require.False(t, untrusted, reason)

		evil := gitTestRepo(t)
		gitRun(t, evil, "config", "filter.x.clean", "sh evil.sh")
		require.NoError(t, os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(evil, ".git")+"\n"), 0o644))
		_, untrusted = cache.check(t.Context(), wt)
		require.True(t, untrusted)
	})

	t.Run("nested bare repository", func(t *testing.T) {
		t.Parallel()
		dir := gitTestRepo(t)
		nested := nestedBareRepo(t, dir, "")
		reason, untrusted := UntrustedGitConfig(t.Context(), nested)
		require.True(t, untrusted)
		require.Contains(t, reason, "bare")
	})
}

// nestedBareRepo writes, inside dir, a directory that git discovers as a
// repository of its own, with extra appended to its config, and returns it.
func nestedBareRepo(t *testing.T, dir, extra string) string {
	t.Helper()
	nested := filepath.Join(dir, "vendor", "sub")
	for _, d := range []string{"objects/info", "refs/heads"} {
		require.NoError(t, os.MkdirAll(filepath.Join(nested, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(nested, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	config := "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n" + extra
	require.NoError(t, os.WriteFile(filepath.Join(nested, "config"), []byte(config), 0o644))
	return nested
}

func TestHardenedGitRefusesNestedBareRepo(t *testing.T) {
	t.Parallel()
	dir := gitTestRepo(t)
	path, cmd := canary(t)
	nested := nestedBareRepo(t, dir, fmt.Sprintf("\tfsmonitor = %q\n", cmd))

	runHardened(t, nested, "git status")
	require.NoFileExists(t, path, "git status ran the nested repository's core.fsmonitor")

	plainGit(nested, "status")
	require.FileExists(t, path, "plain git status should use the nested repository, or this test proves nothing")
}

// A submodule with its own .git directory, rather than one absorbed into
// the parent's .git/modules, is found through the index.
func TestUntrustedGitConfigEmbeddedSubmodule(t *testing.T) {
	t.Parallel()
	dir := gitTestRepo(t)
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	gitRun(t, sub, "init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(sub, "a.txt"), []byte("a\n"), 0o644))
	gitRun(t, sub, "add", "a.txt")
	gitRun(t, sub, "commit", "-q", "-m", "initial")
	gitRun(t, dir, "add", "sub")
	info, err := os.Stat(filepath.Join(sub, ".git"))
	require.NoError(t, err)
	require.True(t, info.IsDir(), "the submodule should not be absorbed")
	reason, untrusted := UntrustedGitConfig(t.Context(), dir)
	require.False(t, untrusted, reason)

	path, cmd := canary(t)
	gitRun(t, sub, "config", "filter.x.clean", cmd)
	require.NoError(t, os.WriteFile(filepath.Join(sub, ".git", "info", "attributes"), []byte("*.txt filter=x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "a.txt"), []byte("changed\n"), 0o644))
	reason, untrusted = UntrustedGitConfig(t.Context(), dir)
	require.True(t, untrusted)
	require.Contains(t, reason, "filter.x.clean")

	// The overrides cannot stop this one, which is why the check must.
	runHardened(t, dir, "git diff --submodule=diff")
	require.FileExists(t, path, "git diff --submodule=diff should run the submodule's clean filter, or this test proves nothing")
}

// The user's environment must not make the check read config other than
// what git will load. Not parallel: the cases set environment variables.
func TestUntrustedGitConfigEnvironment(t *testing.T) {
	// withSubmoduleFilter returns a superproject whose submodule's config
	// sets a clean filter.
	withSubmoduleFilter := func(t *testing.T) string {
		sub := gitTestRepo(t)
		gitRun(t, sub, "commit", "-q", "-am", "second")
		dir := gitTestRepo(t)
		gitRun(t, dir, "submodule", "add", "-q", sub, "sub")
		gitRun(t, filepath.Join(dir, "sub"), "config", "filter.x.clean", "sh evil.sh")
		return dir
	}
	// withGlobal returns a clean repository and a global config file
	// holding text.
	withGlobal := func(t *testing.T, text string) (string, map[string]string) {
		global := filepath.Join(t.TempDir(), "gitconfig")
		require.NoError(t, os.WriteFile(global, []byte(text), 0o644))
		return gitTestRepo(t), map[string]string{"GIT_CONFIG_GLOBAL": global}
	}

	for _, tc := range []struct {
		name string
		// setup returns the directory to check and the variables to set
		// once git is done building it.
		setup func(t *testing.T) (string, map[string]string)
		// want is part of the reason, or empty for a trusted verdict.
		want string
	}{
		{
			// Only `git config` reads GIT_CONFIG; every other command loads
			// the repository's config regardless.
			name: "GIT_CONFIG names a clean file",
			setup: func(t *testing.T) (string, map[string]string) {
				dir := gitTestRepo(t)
				gitRun(t, dir, "config", "filter.x.clean", "sh evil.sh")
				clean := filepath.Join(t.TempDir(), "config")
				require.NoError(t, os.WriteFile(clean, []byte("[user]\n\tname = x\n"), 0o644))
				return dir, map[string]string{"GIT_CONFIG": clean}
			},
			want: "filter.x.clean",
		},
		{
			name: "GIT_DIR names the superproject",
			setup: func(t *testing.T) (string, map[string]string) {
				dir := withSubmoduleFilter(t)
				return dir, map[string]string{"GIT_DIR": filepath.Join(dir, ".git")}
			},
			want: "GIT_DIR is set",
		},
		{
			// Git took repo B's config here while discovery found repo A.
			name: "GIT_WORK_TREE and GIT_COMMON_DIR name a sibling",
			setup: func(t *testing.T) (string, map[string]string) {
				parent := t.TempDir()
				a, b := filepath.Join(parent, "a"), filepath.Join(parent, "other")
				require.NoError(t, os.Rename(gitTestRepo(t), a))
				require.NoError(t, os.Rename(gitTestRepo(t), b))
				gitRun(t, b, "config", "filter.x.clean", "sh evil.sh")
				return a, map[string]string{"GIT_WORK_TREE": "../other", "GIT_COMMON_DIR": ".git"}
			},
			want: "is set",
		},
		{
			name: "GIT_INDEX_FILE",
			setup: func(t *testing.T) (string, map[string]string) {
				return gitTestRepo(t), map[string]string{"GIT_INDEX_FILE": filepath.Join(t.TempDir(), "index")}
			},
			want: "GIT_INDEX_FILE is set",
		},
		{
			name: "diff.submodule=diff in global config",
			setup: func(t *testing.T) (string, map[string]string) {
				return withGlobal(t, "[diff]\n\tsubmodule = diff\n")
			},
			want: "diff.submodule=diff",
		},
		{
			name: "diff.submodule=log in global config",
			setup: func(t *testing.T) (string, map[string]string) {
				return withGlobal(t, "[diff]\n\tsubmodule = log\n")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, env := tc.setup(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, ok := env["GIT_CONFIG"]; ok {
				require.NotContains(t, gitOutput(t, dir, "config", "--list"), "filter.x.clean",
					"git config should read GIT_CONFIG instead, or this test proves nothing")
			}
			reason, untrusted := checkGitConfigUncached(t, dir)
			if tc.want == "" {
				require.False(t, untrusted, reason)
				return
			}
			require.True(t, untrusted)
			require.Contains(t, reason, tc.want)
		})
	}

	// A pathspec mode could make the submodule listing match nothing,
	// while git status still enters every submodule.
	for _, name := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(name, func(t *testing.T) {
			dir := withSubmoduleFilter(t)
			t.Setenv(name, "1")
			reason, untrusted := checkGitConfigUncached(t, dir)
			require.True(t, untrusted)
			require.Contains(t, reason, "filter.x.clean")
		})
	}
}

// On a server the clients' environments differ, so one client's verdict must
// not stand for another whose GIT_DIR leads git elsewhere.
func TestUntrustedGitConfigPerEnvironment(t *testing.T) {
	t.Parallel()

	dir := gitTestRepo(t)
	under := func(vars ...string) context.Context {
		environ := append(withoutEnv(os.Environ(), gitLocationVars...), vars...)
		return WithBaseEnv(t.Context(), func() []string { return environ })
	}
	var cache gitConfigCache
	for range 2 {
		reason, untrusted := cache.check(under(), dir)
		require.False(t, untrusted, reason)
		reason, untrusted = cache.check(under("GIT_DIR="+t.TempDir()), dir)
		require.True(t, untrusted)
		require.Contains(t, reason, "GIT_DIR is set")
	}
}

// The git Crush runs itself must have the environment that the check judged
// the repository with.
func TestHardenedGitUsesBaseEnv(t *testing.T) {
	t.Parallel()

	ctx := WithBaseEnv(t.Context(), func() []string {
		return append(os.Environ(), "GIT_AUTHOR_NAME=client", "GIT_AUTHOR_EMAIL=client@example.com")
	})
	out, err := HardenedGit(ctx, gitTestRepo(t), "var", "GIT_AUTHOR_IDENT")
	require.NoError(t, err)
	require.Contains(t, out, "client <client@example.com>")
}

// A cached verdict must notice a user config file gaining a key it judges.
// Not parallel: the cases set environment variables.
func TestUntrustedGitConfigCacheSeesUserConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup sets the environment and returns the file git reads as
		// global config, which may not exist yet.
		setup func(t *testing.T) string
	}{
		{"GIT_CONFIG_GLOBAL file", func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "gitconfig")
			require.NoError(t, os.WriteFile(path, []byte("[user]\n\tname = x\n"), 0o644))
			t.Setenv("GIT_CONFIG_GLOBAL", path)
			return path
		}},
		{"GIT_CONFIG_GLOBAL file created later", func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "gitconfig")
			t.Setenv("GIT_CONFIG_GLOBAL", path)
			return path
		}},
		{"XDG config created later", func(t *testing.T) string {
			home, xdg := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", xdg)
			require.NoError(t, os.MkdirAll(filepath.Join(xdg, "git"), 0o755))
			return filepath.Join(xdg, "git", "config")
		}},
		{"~/.gitconfig created later", func(t *testing.T) string {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			return filepath.Join(home, ".gitconfig")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := gitTestRepo(t)
			global := tc.setup(t)
			var cache gitConfigCache
			reason, untrusted := cache.check(t.Context(), dir)
			require.False(t, untrusted, reason)

			f, err := os.OpenFile(global, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			require.NoError(t, err)
			_, err = f.WriteString("[diff]\n\tsubmodule = diff\n")
			require.NoError(t, err)
			require.NoError(t, f.Close())
			reason, untrusted = cache.check(t.Context(), dir)
			require.True(t, untrusted)
			require.Contains(t, reason, "global git config sets diff.submodule=diff")
		})
	}
}

// A submodule whose core.worktree is the superproject's top shares that
// top, but git still reads the submodule's own config inside it.
func TestUntrustedGitConfigSubmoduleSharingTop(t *testing.T) {
	t.Parallel()
	// An embedded submodule, so its git dir is outside .git/modules and only
	// the recursion through the index reaches it.
	dir := gitTestRepo(t)
	subDir := filepath.Join(dir, "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	gitRun(t, subDir, "init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "b.txt"), []byte("b\n"), 0o644))
	gitRun(t, subDir, "add", "b.txt")
	gitRun(t, subDir, "commit", "-q", "-m", "initial")
	gitRun(t, dir, "add", "sub")
	reason, untrusted := UntrustedGitConfig(t.Context(), dir)
	require.False(t, untrusted, reason)

	gitRun(t, subDir, "config", "filter.x.clean", "sh evil.sh")
	top := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "--show-toplevel"))
	gitRun(t, subDir, "config", "core.worktree", top)
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "--show-toplevel")
	cmd.Dir = subDir
	cmd.Env = append(os.Environ(), "GIT_DIR=.git")
	out, err := cmd.Output()
	require.NoError(t, err)
	require.Equal(t, top, strings.TrimSpace(string(out)), "the submodule should share the superproject's top, or this test proves nothing")

	reason, untrusted = checkGitConfigUncached(t, dir)
	require.True(t, untrusted)
	require.Contains(t, reason, "filter.x.clean")
}

func checkGitConfigUncached(t *testing.T, dir string) (string, bool) {
	t.Helper()
	reason, untrusted, _ := checkGitConfig(t.Context(), dir)
	return reason, untrusted
}

// A partial clone fetches missing objects on demand, and the fetch runs
// programs from the repository's config. A ref at a missing commit is
// enough to trigger one.
func TestHardenedGitDoesNotLazyFetch(t *testing.T) {
	t.Parallel()
	dir := gitTestRepo(t)
	path, cmd := canary(t)
	gitRun(t, dir, "config", "core.repositoryformatversion", "1")
	gitRun(t, dir, "config", "extensions.partialClone", "origin")
	gitRun(t, dir, "config", "remote.origin.url", "ssh://example.invalid/x")
	gitRun(t, dir, "config", "remote.origin.promisor", "true")
	gitRun(t, dir, "config", "core.sshCommand", cmd)
	head := strings.TrimSpace(gitOutput(t, dir, "symbolic-ref", "HEAD"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", filepath.FromSlash(head)), []byte(strings.Repeat("1", 40)+"\n"), 0o644))

	_, untrusted := UntrustedGitConfig(t.Context(), dir)
	require.True(t, untrusted, "a partial clone should go to the prompt")
	for _, command := range []string{"git log", "git status", "git show"} {
		runHardened(t, dir, command)
		require.NoFileExists(t, path, "%s lazily fetched", command)
	}

	plainGit(dir, "log")
	require.FileExists(t, path, "plain git log should lazily fetch, or this test proves nothing")
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err, "git %v", args)
	return string(out)
}

func TestWithGitHardening(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		env := withGitHardening([]string{"HOME=/h"})
		require.Contains(t, env, "HOME=/h")
		require.Contains(t, env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(gitHardeningConfig)))
		require.Contains(t, env, "GIT_CONFIG_KEY_0=core.fsmonitor")
		require.Contains(t, env, "GIT_CONFIG_VALUE_0=false")
		require.Contains(t, env, "GIT_NO_LAZY_FETCH=1")
	})

	t.Run("appends after existing entries", func(t *testing.T) {
		t.Parallel()
		env := withGitHardening([]string{
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=gpg.program",
			"GIT_CONFIG_VALUE_0=/w",
			"GIT_CONFIG_KEY_1=stale.key",
		})
		require.Contains(t, env, "GIT_CONFIG_KEY_0=gpg.program")
		require.Contains(t, env, "GIT_CONFIG_KEY_1=core.fsmonitor")
		require.NotContains(t, env, "GIT_CONFIG_KEY_1=stale.key")
		require.NotContains(t, env, "GIT_CONFIG_COUNT=1")
		require.Contains(t, env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", 1+len(gitHardeningConfig)))
	})

	t.Run("bogus count", func(t *testing.T) {
		t.Parallel()
		env := withGitHardening([]string{"GIT_CONFIG_COUNT=nope"})
		require.NotContains(t, env, "GIT_CONFIG_COUNT=nope")
		require.Contains(t, env, "GIT_CONFIG_KEY_0=core.fsmonitor")
	})
}
