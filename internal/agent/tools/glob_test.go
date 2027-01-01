package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/fsext"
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
// It prints a NUL-separated file list, as "rg --files --null" would.
func TestHelperProcessRgFiles(t *testing.T) {
	files := os.Getenv("CRUSH_TEST_RG_FILES")
	if files == "" {
		return
	}
	fmt.Print(strings.ReplaceAll(files, "\n", "\x00") + "\x00")
	os.Exit(0)
}

// fakeRg returns a command that re-executes the test binary as the fake
// ripgrep from TestHelperProcessRgFiles, printing files.
func fakeRg(t *testing.T, files ...string) *exec.Cmd {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperProcessRgFiles$")
	cmd.Env = append(os.Environ(), "CRUSH_TEST_RG_FILES="+strings.Join(files, "\n"))
	return cmd
}

// Ignored directory names such as "build" must only hide results below the
// walk root, with ripgrep and with the fallback alike.
func TestGlobSkipsIgnoredDirsOnlyBelowWalkRoot(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "build", "app")
	for _, file := range []string{
		"main.go",
		"src/util.go",
		"src/build/gen.go",
		"vendor/dep/dep.go",
		"vendor/dep/vendor/nested.go",
	} {
		full := filepath.Join(root, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
	}

	tests := []struct {
		name    string
		pattern string
		rgFiles []string // What rg prints, relative to the walk root.
		want    []string
	}{
		{
			name:    "root under an ignored name",
			pattern: "**/*.go",
			rgFiles: []string{
				"main.go",
				"src/util.go",
				"src/build/gen.go",
				"vendor/dep/dep.go",
				"vendor/dep/vendor/nested.go",
			},
			want: []string{"main.go", "src/util.go"},
		},
		{
			name:    "pattern names an ignored directory",
			pattern: "vendor/**/*.go",
			rgFiles: []string{"dep/dep.go", "dep/vendor/nested.go"},
			want:    []string{"vendor/dep/dep.go"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var want []string
			for _, file := range tt.want {
				want = append(want, filepath.Join(root, file))
			}
			walkRoot, walkPattern := globWalkRoot(tt.pattern, root)

			got, err := runRipgrep(fakeRg(t, tt.rgFiles...), walkRoot, 100)
			require.NoError(t, err)
			require.ElementsMatch(t, want, got, "ripgrep")

			got, _, err = fsext.GlobGitignoreAwareCtx(t.Context(), walkPattern, walkRoot, 100)
			require.NoError(t, err)
			require.ElementsMatch(t, want, got, "fallback")
		})
	}
}
