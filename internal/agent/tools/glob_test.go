package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGlobFilesScopedPrefixMatchesUnscoped(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mkfile := func(rel string) {
		full := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
	}
	mkfile("a/b/one.go")
	mkfile("a/b/c/two.go")
	mkfile("a/other.txt")
	mkfile("z/three.go")

	walkRoot, walkPattern := globWalkRoot("a/**/*.go", root)
	require.Equal(t, filepath.Join(root, "a"), walkRoot)
	got, _, err := globFiles(context.Background(), walkPattern, walkRoot, 100)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, p := range got {
		require.Contains(t, p, filepath.Join("a", "b"))
	}
}

func TestGlobFilesDoesNotFollowSymlinkEscape(t *testing.T) {
	t.Parallel()

	// Build a project dir with a symlink pointing outside it. With symlink
	// following disabled, the glob must not pick up files behind the link.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.go"), []byte("x"), 0o644))

	project := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(project, "in.go"), []byte("x"), 0o644))
	link := filepath.Join(project, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	got, _, err := globFiles(context.Background(), "**/*.go", project, 100)
	require.NoError(t, err)
	for _, p := range got {
		require.NotContains(t, p, "secret.go", "glob followed a symlink out of the search root")
	}
}

func TestGlobFilesCapsResultsOnLargeTree(t *testing.T) {
	t.Parallel()

	// A tree with far more matches than the limit must still return at
	// most `limit` results and report truncation, regardless of which
	// backend (ripgrep or the doublestar fallback) runs.
	root := t.TempDir()
	for i := range 500 {
		dir := filepath.Join(root, "pkg")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		name := filepath.Join(dir, "file"+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+"_"+string(rune('0'+i%10))+".go")
		require.NoError(t, os.WriteFile(name, []byte("x"), 0o644))
	}

	got, truncated, err := globFiles(context.Background(), "**/*.go", root, 10)
	require.NoError(t, err)
	require.LessOrEqual(t, len(got), 10, "must not exceed limit")
	require.True(t, truncated, "should report truncation on an over-limit tree")
}

// TestHelperProcessRgFiles is not a real test: it is the fake ripgrep
// executed by runRipgrep tests, since the real rg is disabled while testing.
// It prints a NUL-separated file list, as "rg --files -0" would.
func TestHelperProcessRgFiles(t *testing.T) {
	if os.Getenv("CRUSH_TEST_RG_HELPER") != "1" {
		return
	}
	fmt.Print("main.go\x00src/util.go\x00vendor/dep/dep.go\x00")
	os.Exit(0)
}

// fakeRg returns a command that re-executes the test binary as the fake
// ripgrep from TestHelperProcessRgFiles.
func fakeRg() *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcessRgFiles")
	cmd.Env = append(os.Environ(), "CRUSH_TEST_RG_HELPER=1")
	return cmd
}

// Ignored directory names such as "build" above the search root must not
// hide results; ignored directories inside the root still must.
func TestRunRipgrepUnderIgnoredDirNameAboveRoot(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "build", "app")
	got, err := runRipgrep(fakeRg(), root, 100)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		filepath.Join(root, "main.go"),
		filepath.Join(root, "src", "util.go"),
	}, got)
}

func TestHiddenCheckPath(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator), "work", "build", "app")
	require.Equal(t, filepath.Join("src", "util.go"), hiddenCheckPath(root, filepath.Join(root, "src", "util.go")))
	// A relative root cannot be related to an absolute path, so the path
	// is returned as is.
	abs := filepath.Join(string(filepath.Separator), "work", "x.go")
	require.Equal(t, abs, hiddenCheckPath("rel", abs))
}
