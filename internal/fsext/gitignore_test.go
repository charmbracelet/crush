package fsext

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type goldenMatchCase struct {
	Lines  []string `json:"lines"`
	Domain []string `json:"domain,omitempty"`
	Path   []string `json:"path"`
	IsDir  bool     `json:"is_dir"`
	Match  bool     `json:"match"`
}

type goldenConfigCase struct {
	Content string `json:"content"`
	Want    string `json:"want"`
}

// TestIgnoreMatcherGolden validates the internal matcher against fixtures
// generated from go-git before the dependency was removed.
func TestIgnoreMatcherGolden(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("testdata", "gitignore_golden.json"))
	require.NoError(t, err)

	var fixture struct {
		Cases []goldenMatchCase `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)

	for _, tc := range fixture.Cases {
		tc := tc
		t.Run(strings.Join(tc.Lines, "|"), func(t *testing.T) {
			t.Parallel()
			patterns := parsePatterns(tc.Lines, tc.Domain)
			matcher := newIgnoreMatcher(patterns)
			require.Equal(t, tc.Match, matcher.Match(tc.Path, tc.IsDir),
				"lines=%q domain=%q path=%q isDir=%v", tc.Lines, tc.Domain, tc.Path, tc.IsDir)
		})
	}
}

// TestGitConfigGolden validates the git config parser against fixtures
// generated from go-git's config parser.
func TestGitConfigGolden(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("testdata", "gitconfig_golden.json"))
	require.NoError(t, err)

	var fixture struct {
		Cases []goldenConfigCase `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)

	for _, tc := range fixture.Cases {
		require.Equal(t, tc.Want, readCoreExcludesFile(strings.NewReader(tc.Content)),
			"content=%q", tc.Content)
	}
}

func TestGlobalGitConfigPathsFor(t *testing.T) {
	t.Parallel()

	require.Equal(t,
		[]string{
			filepath.Join("/xdg", "git", "config"),
			filepath.Join("/home", ".gitconfig"),
			filepath.Join("/home", ".config", "git", "config"),
		},
		globalGitConfigPathsFor("/xdg", "/home"),
	)
	require.Equal(t,
		[]string{
			filepath.Join("/home", ".gitconfig"),
			filepath.Join("/home", ".config", "git", "config"),
		},
		globalGitConfigPathsFor("", "/home"),
	)
}

func TestFirstExistingExcludes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")
	require.NoError(t, os.WriteFile(first, []byte("[core]\n\texcludesFile=/first\n"), 0o644))
	require.NoError(t, os.WriteFile(second, []byte("[core]\n\texcludesFile=/second\n"), 0o644))

	missing := filepath.Join(dir, "missing")
	require.Equal(t, "/first", firstExistingExcludes([]string{missing, first, second}))
	require.Equal(t, "", firstExistingExcludes([]string{missing}))
}
