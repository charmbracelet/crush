package fsext

import (
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/stretchr/testify/require"
)

func TestPrettyPathIn(t *testing.T) {
	t.Parallel()

	wd := filepath.Join(home.Dir(), "Developer", "project")

	t.Run("path inside the working dir becomes relative", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(wd, "internal", "ui", "chat", "tools.go")
		require.Equal(t, filepath.Join("internal", "ui", "chat", "tools.go"), PrettyPathIn(p, wd))
	})

	t.Run("the working dir itself is a dot", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, ".", PrettyPathIn(wd, wd))
	})

	t.Run("path outside the working dir falls back to tilde", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(home.Dir(), "other", "file.txt")
		require.Equal(t, filepath.Join("~", "other", "file.txt"), PrettyPathIn(p, wd))
	})

	t.Run("path above the working dir never renders as a traversal", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(home.Dir(), "sibling.txt")
		require.Equal(t, filepath.Join("~", "sibling.txt"), PrettyPathIn(p, wd))
	})

	t.Run("empty working dir keeps the tilde form", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(home.Dir(), "file.txt")
		require.Equal(t, filepath.Join("~", "file.txt"), PrettyPathIn(p, ""))
	})

	t.Run("already relative paths are untouched", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, filepath.Join("src", "main.go"), PrettyPathIn(filepath.Join("src", "main.go"), wd))
		require.Equal(t, ".", PrettyPathIn(".", wd))
	})
}
