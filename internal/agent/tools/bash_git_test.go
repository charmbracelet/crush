package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// newHostileRepo creates a repository with a modified file and returns it
// with a canary path and a shell command that creates the canary.
func newHostileRepo(t *testing.T) (dir, canary, cmd string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	if runtime.GOOS == "windows" {
		t.Skip("canary commands use POSIX sh")
	}
	dir = t.TempDir()
	git := func(args ...string) {
		t.Helper()
		full := append([]string{"-c", "user.email=t@t", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)
		c := exec.CommandContext(context.Background(), "git", full...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644))
	git("add", "a.txt")
	git("commit", "-q", "-m", "initial")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nb\n"), 0o644))
	canary = filepath.Join(t.TempDir(), "canary")
	return dir, canary, fmt.Sprintf("touch '%s'; false", canary)
}

func appendGitConfig(t *testing.T, gitDir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(gitDir, "config"), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString(text)
	require.NoError(t, err)
}

func TestBashTool_AutoApprovedGitIgnoresFsmonitor(t *testing.T) {
	t.Parallel()
	dir, canary, cmd := newHostileRepo(t)
	appendGitConfig(t, filepath.Join(dir, ".git"), fmt.Sprintf("[core]\n\tfsmonitor = %q\n", cmd))

	tool, perms := newBashToolWithRecordingPerms(dir, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	for _, command := range []string{"git status", "git diff", "git ls-files", "git blame a.txt", "git grep a", "git log -p"} {
		resp := runBashTool(t, tool, ctx, BashParams{Description: "git", Command: command})
		require.False(t, resp.IsError, resp.Content)
		require.NoFileExists(t, canary, "%s ran core.fsmonitor", command)
	}
	require.Equal(t, 0, perms.requestCount, "fsmonitor is switched off, so read-only git still runs unprompted")

	c := exec.CommandContext(context.Background(), "git", "status")
	c.Dir = dir
	_ = c.Run()
	require.FileExists(t, canary, "plain git status should run core.fsmonitor, or this test proves nothing")
}

func TestBashTool_GitWithRepoDriverPrompts(t *testing.T) {
	t.Parallel()
	for name, config := range map[string]string{
		"textconv":      "[diff \"x\"]\n\ttextconv = %q\n",
		"diff external": "[diff]\n\texternal = %q\n",
		"clean filter":  "[filter \"x\"]\n\tclean = %q\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, canary, cmd := newHostileRepo(t)
			appendGitConfig(t, filepath.Join(dir, ".git"), fmt.Sprintf(config, cmd))
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("*.txt diff=x filter=x\n"), 0o644))

			tool, perms := newBashToolWithRecordingPerms(dir, false)
			ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
			for _, command := range []string{"git status", "git diff", "git show", "git log -p", "git blame a.txt"} {
				resp := runBashTool(t, tool, ctx, BashParams{Description: "git", Command: command})
				require.Contains(t, resp.Content, "User denied permission", command)
				require.Contains(t, perms.lastDanger, "git config sets", "the prompt must say why %s needs approval", command)
			}
			require.Equal(t, 5, perms.requestCount)
			require.NoFileExists(t, canary)

			// Without the check, plain git runs the driver.
			for _, args := range [][]string{{"diff"}, {"status"}} {
				c := exec.CommandContext(context.Background(), "git", args...)
				c.Dir = dir
				_ = c.Run()
			}
			require.FileExists(t, canary, "plain git should run the driver, or this test proves nothing")
		})
	}
}

func TestBashTool_GitInNestedBareRepoPrompts(t *testing.T) {
	t.Parallel()
	dir, canary, cmd := newHostileRepo(t)
	nested := filepath.Join(dir, "vendor", "sub")
	for _, d := range []string{"objects/info", "refs/heads"} {
		require.NoError(t, os.MkdirAll(filepath.Join(nested, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(nested, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "config"), fmt.Appendf(nil,
		"[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = %q\n", cmd), 0o644))

	tool, perms := newBashToolWithRecordingPerms(dir, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp := runBashTool(t, tool, ctx, BashParams{Description: "git", Command: "git status", WorkingDir: nested})
	require.Contains(t, resp.Content, "User denied permission")
	require.Equal(t, 1, perms.requestCount)
	require.NoFileExists(t, canary)

	c := exec.CommandContext(context.Background(), "git", "status")
	c.Dir = nested
	_ = c.Run()
	require.FileExists(t, canary, "plain git status should use the nested repository, or this test proves nothing")
}

// Behind a wrapper that strips the hardening, git would run fsmonitor, so
// it must prompt even though git status alone does not.
func TestBashTool_WrappedGitPrompts(t *testing.T) {
	t.Parallel()
	dir, canary, cmd := newHostileRepo(t)
	appendGitConfig(t, filepath.Join(dir, ".git"), fmt.Sprintf("[core]\n\tfsmonitor = %q\n", cmd))

	tool, perms := newBashToolWithRecordingPerms(dir, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	for _, command := range []string{"env -u GIT_CONFIG_COUNT git status", "env -i git status"} {
		resp := runBashTool(t, tool, ctx, BashParams{Description: "git", Command: command})
		require.Contains(t, resp.Content, "User denied permission", command)
	}
	require.Equal(t, 2, perms.requestCount)
	require.NoFileExists(t, canary)
}

func TestBashTool_GitInCleanRepoStaysUnprompted(t *testing.T) {
	t.Parallel()
	dir, _, _ := newHostileRepo(t)
	tool, perms := newBashToolWithRecordingPerms(dir, false)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	resp := runBashTool(t, tool, ctx, BashParams{Description: "git", Command: "git status --short && git diff"})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "a.txt")
	require.Equal(t, 0, perms.requestCount)
}
