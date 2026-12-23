package diff

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParse_RoundTripsGenerateDiff(t *testing.T) {
	t.Parallel()

	cases := map[string][2]string{
		"change":             {"a\nb\nc\n", "a\nB\nc\n"},
		"new file":           {"", "one\ntwo\n"},
		"deleted":            {"one\ntwo\n", ""},
		"no final newline":   {"a\nb", "a\nc"},
		"newline added":      {"a\nb", "a\nb\n"},
		"hunks far apart":    {"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "x\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ny\n"},
		"empty lines inside": {"a\n\nb\n", "a\n\nc\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			patch, _, _ := GenerateDiff(tc[0], tc[1], "/dir/f.go")
			u, err := Parse(patch)
			require.NoError(t, err)
			u.From, u.To = "a/dir/f.go", "b/dir/f.go"
			require.Equal(t, patch, u.String())
		})
	}
}

func TestRelabel(t *testing.T) {
	t.Parallel()

	patch, _, _ := GenerateDiff("a\n", "b\n", "/repo/f.go")
	want, _, _ := GenerateDiff("a\n", "b\n", "f.go")
	require.Equal(t, want, Relabel(patch, "f.go"))
	require.Equal(t, want, Relabel(patch, "/f.go"))
}

func TestParse_RejectsMalformed(t *testing.T) {
	t.Parallel()

	for _, patch := range []string{
		"--- a/f\n+++ b/f\n+outside\n",
		"--- a/f\n+++ b/f\n@@ -x +1 @@\n",
		"--- a/f\n+++ b/f\n@@ -1 +1 @@\n?bad\n",
	} {
		_, err := Parse(patch)
		require.Error(t, err, patch)
	}
}

// A path with its working directory cut off keeps a leading separator, which
// on Windows is a backslash; headers name it the same way on every system.
func TestHeadersNameFilesWithSlashes(t *testing.T) {
	t.Parallel()
	sep := string(filepath.Separator)
	name := sep + "dir" + sep + "f.txt"
	patch, _, _ := GenerateDiff("a\n", "b\n", name)
	require.True(t, strings.HasPrefix(patch, "--- a/dir/f.txt\n+++ b/dir/f.txt\n"), patch)
	require.True(t, strings.HasPrefix(Relabel(patch, name), "--- a/dir/f.txt\n+++ b/dir/f.txt\n"))
}
