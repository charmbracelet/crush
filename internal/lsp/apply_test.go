package lsp

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	powernap "github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"
)

// escapeFixture lays out base/x/proj (the root) and base/victim.txt outside it.
func escapeFixture(t *testing.T) (root, victim string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "x", "proj")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644))
	victim = filepath.Join(base, "victim.txt")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))
	return root, victim
}

func textEdit(uri protocol.DocumentURI, text string) protocol.DocumentChange {
	return protocol.DocumentChange{TextDocumentEdit: &protocol.TextDocumentEdit{
		TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
		},
		Edits: []protocol.Or_TextDocumentEdit_edits_Elem{{Value: protocol.TextEdit{NewText: text}}},
	}}
}

func TestServerRenameCannotEscapeRoot(t *testing.T) {
	t.Parallel()

	// moveLink moves a/b/link, which resolves to root/victim.txt, to the top,
	// where the same relative target escapes to the victim.
	moveLink := func(root string, then ...protocol.DocumentChange) protocol.WorkspaceEdit {
		require.NoError(t, os.WriteFile(filepath.Join(root, "victim.txt"), []byte("decoy\n"), 0o644))
		require.NoError(t, os.Symlink("../../victim.txt", filepath.Join(root, "a", "b", "link")))
		changes := []protocol.DocumentChange{{RenameFile: &protocol.RenameFile{
			Kind:   "rename",
			OldURI: protocol.URIFromPath(filepath.Join(root, "a", "b", "link")),
			NewURI: protocol.URIFromPath(filepath.Join(root, "link2")),
		}}}
		return protocol.WorkspaceEdit{DocumentChanges: append(changes, then...)}
	}
	tests := map[string]struct {
		edit func(root, victim string) protocol.WorkspaceEdit
		// prepareErr is part of the error Prepare refuses the edit with;
		// empty when the lexical check in PlanEdit already refuses it.
		prepareErr string
	}{
		"outside path": {
			edit: func(_, victim string) protocol.WorkspaceEdit {
				return protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
					protocol.URIFromPath(victim): {{NewText: "pwned\n"}},
				}}
			},
		},
		"move symlink": {
			edit: func(root, _ string) protocol.WorkspaceEdit {
				return moveLink(root)
			},
			prepareErr: "not a regular file",
		},
		"move symlink then edit": {
			edit: func(root, _ string) protocol.WorkspaceEdit {
				return moveLink(root, textEdit(protocol.URIFromPath(filepath.Join(root, "link2")), "pwned\n"))
			},
			prepareErr: "both renames files and edits text",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, victim := escapeFixture(t)
			data, err := json.Marshal(tt.edit(root, victim))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(root, lsptest.RenameResponse), data, 0o644))
			c := newFakeServerClient(t, root)

			edit, err := c.Rename(t.Context(), filepath.Join(root, "main.go"), 1, 1, "x")
			require.NoError(t, err)
			plan, err := c.PlanEdit(*edit)
			if tt.prepareErr == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				t.Cleanup(func() { plan.Close() })
				require.ErrorContains(t, plan.Prepare(), tt.prepareErr)
				require.ErrorContains(t, plan.Apply(), tt.prepareErr)

				target, err := os.Readlink(filepath.Join(root, "a", "b", "link"))
				require.NoError(t, err, "the source link is left in place")
				require.Equal(t, "../../victim.txt", filepath.ToSlash(target))
				_, err = os.Lstat(filepath.Join(root, "link2"))
				require.ErrorIs(t, err, fs.ErrNotExist, "the destination is never created")
			}

			content, err := os.ReadFile(victim)
			require.NoError(t, err)
			require.Equal(t, "victim\n", string(content))
		})
	}
}

func TestApplyWorkspaceEditFileOperations(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) (string, func(string) protocol.DocumentURI) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("a\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.go"), []byte("b\n"), 0o644))
		return root, func(name string) protocol.DocumentURI { return protocol.URIFromPath(filepath.Join(root, name)) }
	}
	apply := func(root string, changes ...protocol.DocumentChange) error {
		return applyEdit(root, protocol.WorkspaceEdit{DocumentChanges: changes})
	}
	read := func(t *testing.T, root, name string) string {
		data, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		return string(data)
	}
	create := func(uri protocol.DocumentURI, opts *protocol.CreateFileOptions) protocol.DocumentChange {
		return protocol.DocumentChange{CreateFile: &protocol.CreateFile{Kind: "create", URI: uri, Options: opts}}
	}
	rename := func(from, to protocol.DocumentURI, opts *protocol.RenameFileOptions) protocol.DocumentChange {
		return protocol.DocumentChange{RenameFile: &protocol.RenameFile{Kind: "rename", OldURI: from, NewURI: to, Options: opts}}
	}

	t.Run("create does not truncate an existing file", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.Error(t, apply(root, create(uri("a.go"), nil)))
		require.NoError(t, apply(root, create(uri("a.go"), &protocol.CreateFileOptions{IgnoreIfExists: true})))
		require.Equal(t, "a\n", read(t, root, "a.go"))
		require.NoError(t, apply(root, create(uri("a.go"), &protocol.CreateFileOptions{Overwrite: true})))
		require.Empty(t, read(t, root, "a.go"))
		require.NoError(t, apply(root, create(uri("new.go"), nil)))
		require.Empty(t, read(t, root, "new.go"))
	})

	t.Run("rename does not clobber an existing file", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.Error(t, apply(root, rename(uri("a.go"), uri("b.go"), nil)))
		require.NoError(t, apply(root, rename(uri("a.go"), uri("b.go"), &protocol.RenameFileOptions{IgnoreIfExists: true})))
		require.Equal(t, "a\n", read(t, root, "a.go"))
		require.Equal(t, "b\n", read(t, root, "b.go"))
		require.NoError(t, apply(root, rename(uri("a.go"), uri("c.go"), nil)))
		require.Equal(t, "a\n", read(t, root, "c.go"))
		require.NoError(t, apply(root, rename(uri("c.go"), uri("b.go"), &protocol.RenameFileOptions{Overwrite: true})))
		require.Equal(t, "a\n", read(t, root, "b.go"))
	})

	t.Run("delete is refused", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		del := protocol.DocumentChange{DeleteFile: &protocol.DeleteFile{Kind: "delete", URI: uri("a.go")}}
		// The text edit comes first, but the pre-check refuses the whole edit.
		require.Error(t, apply(root, textEdit(uri("b.go"), "x"), del))
		require.Equal(t, "a\n", read(t, root, "a.go"))
		require.Equal(t, "b\n", read(t, root, "b.go"))
	})

	t.Run("text edit applies", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.NoError(t, apply(root, textEdit(uri("a.go"), "x")))
		require.Equal(t, "xa\n", read(t, root, "a.go"))
	})

	t.Run("edits follow creates", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.NoError(t, apply(root,
			textEdit(uri("a.go"), "x"),
			create(uri("new.go"), nil),
			textEdit(uri("new.go"), "z"),
		))
		require.Equal(t, "xa\n", read(t, root, "a.go"))
		require.Equal(t, "z", read(t, root, "new.go"))
	})

	t.Run("standalone file moves apply", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.NoError(t, apply(root, rename(uri("a.go"), uri("c.go"), nil), rename(uri("b.go"), uri("d.go"), nil)))
		require.NoFileExists(t, filepath.Join(root, "a.go"))
		require.NoFileExists(t, filepath.Join(root, "b.go"))
		require.Equal(t, "a\n", read(t, root, "c.go"))
		require.Equal(t, "b\n", read(t, root, "d.go"))
	})

	t.Run("moves the plan cannot compute exactly are refused", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		require.NoError(t, os.Mkdir(filepath.Join(root, "pkg"), 0o755))
		for name, tc := range map[string]struct {
			changes []protocol.DocumentChange
			err     string
		}{
			"edit then move": {
				[]protocol.DocumentChange{textEdit(uri("a.go"), "x"), rename(uri("a.go"), uri("c.go"), nil)},
				"both renames files and edits text",
			},
			"move then edit": {
				[]protocol.DocumentChange{rename(uri("a.go"), uri("c.go"), nil), textEdit(uri("c.go"), "x")},
				"both renames files and edits text",
			},
			// The write of b.go would wait until after the move either way.
			"move next to an unrelated edit": {
				[]protocol.DocumentChange{textEdit(uri("b.go"), "x"), rename(uri("a.go"), uri("c.go"), nil)},
				"both renames files and edits text",
			},
			"chained moves": {
				[]protocol.DocumentChange{rename(uri("a.go"), uri("c.go"), nil), rename(uri("c.go"), uri("d.go"), nil)},
				"more than once",
			},
			"move onto a created file": {
				[]protocol.DocumentChange{create(uri("c.go"), nil), rename(uri("a.go"), uri("c.go"), &protocol.RenameFileOptions{Overwrite: true})},
				"more than once",
			},
			"directory move": {
				[]protocol.DocumentChange{rename(uri("pkg"), uri("lib"), nil)},
				"not a regular file",
			},
			"create over a directory": {
				[]protocol.DocumentChange{create(uri("pkg"), &protocol.CreateFileOptions{IgnoreIfExists: true})},
				"not a regular file",
			},
		} {
			require.ErrorContains(t, apply(root, tc.changes...), tc.err, name)
		}
		require.Equal(t, "a\n", read(t, root, "a.go"))
		require.Equal(t, "b\n", read(t, root, "b.go"))
		require.DirExists(t, filepath.Join(root, "pkg"))
		for _, name := range []string{"c.go", "d.go", "lib"} {
			require.NoFileExists(t, filepath.Join(root, name))
		}
	})

	t.Run("a bad edit writes nothing", func(t *testing.T) {
		t.Parallel()
		root, uri := setup(t)
		bad := protocol.TextEdit{Range: protocol.Range{Start: protocol.Position{Line: 9}, End: protocol.Position{Line: 9}}, NewText: "x"}
		err := applyEdit(root, protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
			uri("a.go"): {{NewText: "x"}},
			uri("b.go"): {bad},
		}})
		require.Error(t, err)
		require.Equal(t, "a\n", read(t, root, "a.go"))
		require.Equal(t, "b\n", read(t, root, "b.go"))
	})
}

func TestPlanEditNamesFilesRelativeToRoot(t *testing.T) {
	t.Parallel()

	physical, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(physical, "a.go"), []byte("a\n"), 0o644))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(physical, link))

	// The server reports the physical path; the plan names it from the root.
	plan, err := planEdit(fsext.NewRoot(link), protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
		protocol.URIFromPath(filepath.Join(physical, "a.go")): {{NewText: "x"}},
	}}, powernap.UTF16)
	require.NoError(t, err)
	t.Cleanup(func() { plan.Close() })
	require.Equal(t, []string{"a.go"}, plan.Files())
	require.Equal(t, filepath.Join(link, "a.go"), plan.Path("a.go"))
	content, err := plan.Read("a.go")
	require.NoError(t, err)
	require.Equal(t, "a\n", string(content))
}

// applyEdit plans and applies edit inside root.
func applyEdit(root string, edit protocol.WorkspaceEdit) error {
	plan, err := planEdit(fsext.NewRoot(root), edit, powernap.UTF16)
	if err != nil {
		return err
	}
	defer plan.Close()
	return plan.Apply()
}

// rewrite replaces a file's content but keeps its modification time, so
// only a content comparison can tell it changed.
func rewrite(t *testing.T, path, content string) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
}

func TestEditPlanAppliesWhatContentShowed(t *testing.T) {
	t.Parallel()

	type uriFunc = func(string) protocol.DocumentURI
	setup := func(t *testing.T, changes func(uri uriFunc) []protocol.DocumentChange) (string, *EditPlan) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("a\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "b.go"), []byte("b\n"), 0o644))
		uri := func(name string) protocol.DocumentURI { return protocol.URIFromPath(filepath.Join(root, name)) }
		plan, err := planEdit(fsext.NewRoot(root), protocol.WorkspaceEdit{DocumentChanges: changes(uri)}, powernap.UTF16)
		require.NoError(t, err)
		t.Cleanup(func() { plan.Close() })
		return root, plan
	}
	read := func(t *testing.T, root, name string) string {
		data, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		return string(data)
	}
	create := func(uri protocol.DocumentURI, opts *protocol.CreateFileOptions) protocol.DocumentChange {
		return protocol.DocumentChange{CreateFile: &protocol.CreateFile{Kind: "create", URI: uri, Options: opts}}
	}
	rename := func(from, to protocol.DocumentURI, opts *protocol.RenameFileOptions) protocol.DocumentChange {
		return protocol.DocumentChange{RenameFile: &protocol.RenameFile{Kind: "rename", OldURI: from, NewURI: to, Options: opts}}
	}
	overwrite := &protocol.RenameFileOptions{Overwrite: true}

	t.Run("unchanged file gets the shown content", func(t *testing.T) {
		t.Parallel()
		root, plan := setup(t, func(uri uriFunc) []protocol.DocumentChange {
			return []protocol.DocumentChange{textEdit(uri("a.go"), "x")}
		})
		content, err := plan.Content("a.go")
		require.NoError(t, err)
		require.Equal(t, "xa\n", string(content))
		require.NoError(t, plan.Apply())
		require.Equal(t, "xa\n", read(t, root, "a.go"))
	})

	t.Run("edit after create starts from empty", func(t *testing.T) {
		t.Parallel()
		root, plan := setup(t, func(uri uriFunc) []protocol.DocumentChange {
			return []protocol.DocumentChange{
				textEdit(uri("a.go"), "x"),
				create(uri("a.go"), &protocol.CreateFileOptions{Overwrite: true}),
				textEdit(uri("a.go"), "z"),
			}
		})
		require.NoError(t, plan.Apply())
		require.Equal(t, "z", read(t, root, "a.go"))
	})

	stale := map[string]struct {
		changes func(uri uriFunc) []protocol.DocumentChange
		// changed is the file modified while the prompt is open.
		changed string
	}{
		"text edit source": {
			changes: func(uri uriFunc) []protocol.DocumentChange {
				return []protocol.DocumentChange{textEdit(uri("a.go"), "x")}
			},
			changed: "a.go",
		},
		"overwriting create target": {
			changes: func(uri uriFunc) []protocol.DocumentChange {
				return []protocol.DocumentChange{create(uri("a.go"), &protocol.CreateFileOptions{Overwrite: true})}
			},
			changed: "a.go",
		},
		"rename source": {
			changes: func(uri uriFunc) []protocol.DocumentChange {
				return []protocol.DocumentChange{rename(uri("a.go"), uri("c.go"), nil)}
			},
			changed: "a.go",
		},
		"overwriting rename target": {
			changes: func(uri uriFunc) []protocol.DocumentChange {
				return []protocol.DocumentChange{rename(uri("a.go"), uri("b.go"), overwrite)}
			},
			changed: "b.go",
		},
	}
	for name, tt := range stale {
		t.Run("changed "+name+" is refused and left alone", func(t *testing.T) {
			t.Parallel()
			root, plan := setup(t, tt.changes)
			require.NoError(t, plan.Prepare())
			original := read(t, root, tt.changed)
			// Same size and modification time, so only the content differs.
			rewrite(t, filepath.Join(root, tt.changed), "z\n")
			require.ErrorIs(t, plan.Apply(), ErrFileChanged)
			want := map[string]string{"a.go": "a\n", "b.go": "b\n"}
			want[tt.changed] = "z\n"
			for name, content := range want {
				require.Equal(t, content, read(t, root, name), "nothing was created, moved or written")
			}
			require.NoFileExists(t, filepath.Join(root, "c.go"))
			got, err := plan.Read(tt.changed)
			require.NoError(t, err)
			require.Equal(t, original, string(got), "Read returns what the edit was computed from")
		})
	}

	t.Run("file appearing at a create target is refused", func(t *testing.T) {
		t.Parallel()
		root, plan := setup(t, func(uri uriFunc) []protocol.DocumentChange {
			return []protocol.DocumentChange{
				create(uri("new.go"), &protocol.CreateFileOptions{Overwrite: true}),
				textEdit(uri("new.go"), "new"),
			}
		})
		require.NoError(t, plan.Prepare())
		require.NoError(t, os.WriteFile(filepath.Join(root, "new.go"), []byte("theirs\n"), 0o644))
		require.ErrorIs(t, plan.Apply(), ErrFileChanged)
		require.Equal(t, "theirs\n", read(t, root, "new.go"))
	})
}
