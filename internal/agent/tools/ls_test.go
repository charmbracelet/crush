package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestListDirectoryTreeLabelsWithShownPath(t *testing.T) {
	t.Parallel()

	realPath := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(realPath, "file.txt"), []byte("x"), 0o644))
	shownPath := filepath.Join(t.TempDir(), "requested")

	output, metadata, err := ListDirectoryTree(realPath, shownPath, LSParams{}, config.ToolLs{})
	require.NoError(t, err)
	require.Equal(t, 1, metadata.NumberOfFiles)
	require.Contains(t, output, "- "+filepath.ToSlash(shownPath)+"/\n")
	require.Contains(t, output, "file.txt")
	require.False(t, strings.Contains(output, filepath.ToSlash(realPath)), "header must not show the real path")

	// The listing comes from realPath, so a missing realPath fails even if shownPath exists.
	_, _, err = ListDirectoryTree(filepath.Join(realPath, "missing"), realPath, LSParams{}, config.ToolLs{})
	require.Error(t, err)
}
