package gitutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

const originConfig = "[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = https://github.com/other/fork.git\n[remote \"origin\"]\n\turl = git@github.com:charmbracelet/crush.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"

func TestRepoIdentity(t *testing.T) {
	t.Parallel()

	t.Run("plain clone uses origin", func(t *testing.T) {
		t.Parallel()
		root := filepath.Join(t.TempDir(), "my-checkout")
		writeFile(t, filepath.Join(root, ".git", "config"), originConfig)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "internal", "ui"), 0o755))

		id, gotRoot := RepoIdentity(filepath.Join(root, "internal", "ui"))
		require.Equal(t, "github.com/charmbracelet/crush", id)
		require.Equal(t, root, gotRoot)
	})

	t.Run("git worktree shares the main repo identity", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		main := filepath.Join(base, "crush")
		writeFile(t, filepath.Join(main, ".git", "config"), originConfig)
		wtGit := filepath.Join(main, ".git", "worktrees", "feature")
		writeFile(t, filepath.Join(wtGit, "commondir"), "../..\n")
		wt := filepath.Join(base, "crush-feature")
		writeFile(t, filepath.Join(wt, ".git"), "gitdir: ../crush/.git/worktrees/feature\n")

		id, root := RepoIdentity(wt)
		require.Equal(t, "github.com/charmbracelet/crush", id)
		require.Equal(t, wt, root)
	})

	t.Run("jj workspace follows repo pointer to git target", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		main := filepath.Join(base, "crush")
		writeFile(t, filepath.Join(main, ".git", "config"), originConfig)
		writeFile(t, filepath.Join(main, ".jj", "repo", "store", "git_target"), "../../../.git\n")
		ws := filepath.Join(base, "workspaces", "tn-thing")
		writeFile(t, filepath.Join(ws, ".jj", "repo"), filepath.Join(main, ".jj", "repo"))

		id, root := RepoIdentity(ws)
		require.Equal(t, "github.com/charmbracelet/crush", id)
		require.Equal(t, ws, root)
	})

	t.Run("no remote falls back to main working copy name", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		main := filepath.Join(base, "scratch")
		writeFile(t, filepath.Join(main, ".git", "config"), "[core]\n\tbare = false\n")
		wtGit := filepath.Join(main, ".git", "worktrees", "x")
		writeFile(t, filepath.Join(wtGit, "commondir"), "../..\n")
		wt := filepath.Join(base, "scratch-x")
		writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+wtGit+"\n")

		id, _ := RepoIdentity(wt)
		require.Equal(t, "scratch", id)
	})

	t.Run("outside a repository", func(t *testing.T) {
		t.Parallel()
		id, root := RepoIdentity(t.TempDir())
		// The temp dir may sit under a repository on some machines;
		// only assert consistency of the pair.
		require.Equal(t, id == "", root == "")
	})
}

func TestNormalizeRemote(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"git@github.com:charmbracelet/crush.git":          "github.com/charmbracelet/crush",
		"https://github.com/charmbracelet/crush":          "github.com/charmbracelet/crush",
		"https://github.com/charmbracelet/crush.git/":     "github.com/charmbracelet/crush",
		"ssh://git@github.com/charmbracelet/crush.git":    "github.com/charmbracelet/crush",
		"https://user:ghp_secret@github.com/Charm/Crush":  "github.com/charm/crush",
		"ssh://git@git.example.com:2222/team/project.git": "git.example.com:2222/team/project",
	} {
		require.Equal(t, want, normalizeRemote(in), in)
	}
}
