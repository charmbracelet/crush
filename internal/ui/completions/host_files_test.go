package completions

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadFilesListsHostOpenFilesFirst(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	open := []string{filepath.Join(dir, "c.go"), filepath.Join(dir, "gone.go"), "b.go", filepath.Join(filepath.Dir(dir), "outside.go")}
	files := loadFiles([]string{"a.go", "b.go", "c.go", "docs/"}, open)

	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	require.Equal(t, []string{"c.go", "b.go", "a.go", "docs"}, paths)
}
