//go:build unix

package lsp

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"
)

func TestEditPlanRefusesFIFOsWithoutOpeningThem(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("a\n"), 0o644))
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, "fifo"), 0o644))
	uri := func(name string) protocol.DocumentURI { return protocol.URIFromPath(filepath.Join(root, name)) }

	// Opening a FIFO for reading would block until a writer appears, hanging
	// the test, so each refusal also shows it was never opened.
	for name, change := range map[string]protocol.DocumentChange{
		"rename source": {RenameFile: &protocol.RenameFile{Kind: "rename", OldURI: uri("fifo"), NewURI: uri("c.go")}},
		"ignored rename target": {RenameFile: &protocol.RenameFile{
			Kind: "rename", OldURI: uri("a.go"), NewURI: uri("fifo"),
			Options: &protocol.RenameFileOptions{IgnoreIfExists: true},
		}},
		"ignored create": {CreateFile: &protocol.CreateFile{
			Kind: "create", URI: uri("fifo"),
			Options: &protocol.CreateFileOptions{IgnoreIfExists: true},
		}},
		"text edit": textEdit(uri("fifo"), "x"),
	} {
		err := applyEdit(root, protocol.WorkspaceEdit{DocumentChanges: []protocol.DocumentChange{change}})
		require.ErrorContains(t, err, "not a regular file", name)
	}

	content, err := os.ReadFile(filepath.Join(root, "a.go"))
	require.NoError(t, err)
	require.Equal(t, "a\n", string(content))
	info, err := os.Lstat(filepath.Join(root, "fifo"))
	require.NoError(t, err)
	require.Equal(t, os.ModeNamedPipe, info.Mode().Type())
}
