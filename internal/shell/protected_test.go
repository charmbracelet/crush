package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/stretchr/testify/require"
)

// TestProtectedFilesRefused verifies that no command can read, write, or
// redirect to a protected file, however the path reaches the command, and
// that the guard holds with no block list at all, as in sysadmin mode.
func TestProtectedFilesRefused(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := filepath.Join(root, "home")
	work := filepath.Join(root, "work")
	data := filepath.Join(home, ".local", "share", "crush")
	require.NoError(t, os.MkdirAll(data, 0o755))
	require.NoError(t, os.MkdirAll(work, 0o755))
	creds := filepath.Join(data, "crush.json")
	const secret = `{"api_key":"secret"}`
	require.NoError(t, os.WriteFile(creds, []byte(secret), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(work, "notes.txt"), []byte("hello\n"), 0o644))
	require.NoError(t, os.Symlink(creds, filepath.Join(work, "link.json")))
	require.NoError(t, os.WriteFile(filepath.Join(work, "leak.sh"), []byte("cat "+filepath.ToSlash(creds)+"\n"), 0o755))

	protected := fsext.NewPathSet(creds).Contains
	newShell := func() *Shell {
		return NewShell(&Options{
			WorkingDir: work,
			Env:        []string{"HOME=" + filepath.ToSlash(home), "PATH=" + os.Getenv("PATH"), "CREDS=" + filepath.ToSlash(creds)},
			Protected:  protected,
		})
	}

	sh := filepath.ToSlash
	refused := []string{
		"cat " + sh(creds),
		"cat ~/.local/share/crush/crush.json",
		"cat $HOME/.local/share/crush/crush.json",
		"cat $CREDS",
		"cat " + sh(data) + "/*.json",
		"cat link.json",
		"cat ../home/.local/share/crush/crush.json",
		"sed -i s/secret/x/ " + sh(creds),
		"jq --from-file=" + sh(creds),
		"cat < " + sh(creds),
		"echo '{}' > " + sh(creds),
		"echo '{}' >> link.json",
		"./leak.sh",
		"echo x; cat " + sh(creds),
	}
	for _, cmd := range refused {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			stdout, stderr, err := newShell().Exec(t.Context(), cmd)
			require.Error(t, err, "stdout=%q stderr=%q", stdout, stderr)
			require.Contains(t, err.Error()+stderr, "holds the user's logins")
			require.NotContains(t, stdout, "secret")
		})
	}

	got, err := os.ReadFile(creds)
	require.NoError(t, err)
	require.Equal(t, secret, string(got), "the protected file is untouched")

	allowed := []string{"cat notes.txt", "echo ok > out.txt", "ls " + sh(data), "wc -l < notes.txt"}
	for _, cmd := range allowed {
		_, stderr, err := newShell().Exec(t.Context(), cmd)
		require.NoError(t, err, "%s: %s", cmd, stderr)
	}
}
