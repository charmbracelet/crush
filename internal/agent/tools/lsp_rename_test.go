package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"
)

// fakeLSPManager returns a manager whose only client is the fake server,
// handling .fake files in root.
func fakeLSPManager(t *testing.T, root string) *lsp.Manager {
	t.Helper()
	return fakeLSPManagerFor(t, root, lsptest.Config(t, "fake"))
}

// fakeLSPManagerFor is [fakeLSPManager] with the server configured by cfg.
func fakeLSPManagerFor(t *testing.T, root string, cfg config.LSPConfig) *lsp.Manager {
	t.Helper()
	resolver := config.NewShellVariableResolver(env.NewFromMap(map[string]string{}))
	client, err := lsp.New("fake", cfg, func() config.VariableResolver { return resolver }, os.Environ, root, false)
	require.NoError(t, err)
	t.Cleanup(client.Shutdown)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = client.Initialize(ctx, root)
	require.NoError(t, err)
	require.NoError(t, client.WaitForServerReady(ctx))

	mgr := lsp.NewManager(config.NewTestStore(&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}))
	mgr.Clients().Set("fake", client)
	return mgr
}

// runRename runs lsp_rename on Foo in root against the fake server, which returns edit.
func runRename(t *testing.T, root string, edit protocol.WorkspaceEdit, perms permission.Service, sessionID string) (fantasy.ToolResponse, error) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.fake"), []byte("Foo\n"), 0o644))
	data, err := json.Marshal(edit)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, lsptest.RenameResponse), data, 0o644))

	tool := NewRenameTool(fakeLSPManager(t, root), perms, nil, nil, root)
	input, err := json.Marshal(RenameParams{Symbol: "Foo", NewName: "Bar"})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, sessionID)
	return tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: RenameToolName, Input: string(input)})
}

func TestRenameRefusesEditsOutsideRoot(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "proj")
	require.NoError(t, os.Mkdir(root, 0o755))
	victim := filepath.Join(base, "victim.txt")
	require.NoError(t, os.WriteFile(victim, []byte("victim\n"), 0o644))

	perms := testutil.NewRecordingPermissionService(true)
	resp, err := runRename(t, root, protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
		protocol.URIFromPath(victim): {{NewText: "pwned\n"}},
	}}, perms, "session")
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "outside the working directory")
	require.Empty(t, perms.Requests(), "outside edits are refused without prompting")

	content, err := os.ReadFile(victim)
	require.NoError(t, err)
	require.Equal(t, "victim\n", string(content))
}

func TestRenameAsksWithAffectedFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	physicalRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	physical := filepath.Join(physicalRoot, "main.fake")
	perms := testutil.NewRecordingPermissionService(true)
	// The server reports the physical path, as /private/var on macOS.
	resp, err := runRename(t, root, protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
		protocol.URIFromPath(physical): {{Range: protocol.Range{End: protocol.Position{Character: 3}}, NewText: "Bar"}},
	}}, perms, "session")
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	reqs := perms.Requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "write", reqs[0].Action)
	require.Equal(t, "call", reqs[0].ToolCallID)
	require.Equal(t, root, reqs[0].Path)
	require.Nil(t, reqs[0].Params)
	require.Equal(t, "Rename 'Foo' to 'Bar' in 1 file(s):\n  main.fake", reqs[0].Description)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "Bar\n", string(content))
}

// writeRenameFiles writes each root-relative file, and the fake server's
// rename response next to each, since it reads the one beside the document
// it renames and the symbol may be found in any of them.
func writeRenameFiles(t *testing.T, root string, edit protocol.WorkspaceEdit, files map[string]string) {
	t.Helper()
	data, err := json.Marshal(edit)
	require.NoError(t, err)
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), lsptest.RenameResponse), data, 0o644))
	}
}

// renameFoo is the text edit renaming Foo at the start of line 0.
var renameFoo = protocol.TextEdit{Range: protocol.Range{End: protocol.Position{Character: 3}}, NewText: "Bar"}

func TestRenameEditsFilesInSeveralFolders(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	names := []string{"main.fake", filepath.Join("a", "one.fake"), filepath.Join("b", "c", "two.fake")}
	changes := map[protocol.DocumentURI][]protocol.TextEdit{}
	files := map[string]string{}
	for i, name := range names {
		changes[protocol.URIFromPath(filepath.Join(root, name))] = []protocol.TextEdit{renameFoo}
		files[name] = fmt.Sprintf("Foo %d\n", i)
	}
	edit := protocol.WorkspaceEdit{Changes: changes}
	writeRenameFiles(t, root, edit, files)

	perms := testutil.NewRecordingPermissionService(true)
	tool := NewRenameTool(fakeLSPManager(t, root), perms, nil, nil, root)
	input, err := json.Marshal(RenameParams{Symbol: "Foo", NewName: "Bar"})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: RenameToolName, Input: string(input)})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	reqs := perms.Requests()
	require.Len(t, reqs, 1, "one prompt covers every file")
	// The Changes map has no order, so neither does the list.
	lines := strings.Split(reqs[0].Description, "\n")
	require.Equal(t, "Rename 'Foo' to 'Bar' in 3 file(s):", lines[0])
	require.ElementsMatch(t, []string{"  " + names[0], "  " + names[1], "  " + names[2]}, lines[1:])

	for i, name := range names {
		content, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("Bar %d\n", i), string(content), name)
	}
}

func TestRenameRequiresSession(t *testing.T) {
	t.Parallel()

	tool := NewRenameTool(nil, testutil.NewRecordingPermissionService(true), nil, nil, t.TempDir())
	input, err := json.Marshal(RenameParams{Symbol: "Foo", NewName: "Bar"})
	require.NoError(t, err)
	_, err = tool.Run(t.Context(), fantasy.ToolCall{ID: "call", Name: RenameToolName, Input: string(input)})
	require.ErrorContains(t, err, "session ID is required")
}

func TestLSPSymbolSearchStaysInsideRoot(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "proj")
	require.NoError(t, os.Mkdir(root, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "secret.fake"), []byte("Foo\n"), 0o644))
	require.NoError(t, os.Symlink(base, filepath.Join(root, "link")))

	for _, path := range []string{base, filepath.Join(root, "link"), ".."} {
		_, err := resolveSymbolResults(t.Context(), nil, fsext.NewRoot(root), "Foo", path)
		require.ErrorContains(t, err, "outside the working directory", path)
	}
}

// runReplaceSymbol performs action on Foo in filePath, with Bar as the
// replacement, through the fake server.
func runReplaceSymbol(t *testing.T, root, filePath, action string, perms permission.Service) fantasy.ToolResponse {
	t.Helper()
	tool := NewReplaceSymbolTool(fakeLSPManager(t, root), perms, nil, nil, root)
	input, err := json.Marshal(ReplaceSymbolParams{Symbol: "Foo", FilePath: filePath, Replacement: "Bar", Action: action})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: ReplaceSymbolToolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func TestReplaceSymbolRefusesWritesThroughSymlinks(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "ws")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.Mkdir(root, 0o755))
	require.NoError(t, os.Mkdir(outside, 0o755))
	victim := filepath.Join(outside, "victim.fake")
	require.NoError(t, os.WriteFile(victim, []byte("Foo\n"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "link")))

	perms := testutil.NewRecordingPermissionService(true)
	resp := runReplaceSymbol(t, root, filepath.Join("link", "victim.fake"), "replace", perms)
	require.True(t, resp.IsError, resp.Content)
	// Refused before the server is asked, since opening the file would send it the contents.
	require.Contains(t, resp.Content, "outside the working directory")
	require.Empty(t, perms.Requests(), "escaping edits are refused without prompting")

	content, err := os.ReadFile(victim)
	require.NoError(t, err)
	require.Equal(t, "Foo\n", string(content))
}

func TestReplaceSymbolAsksAndWrites(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte("Foo\nrest\n"), 0o644))

	perms := testutil.NewRecordingPermissionService(true)
	resp := runReplaceSymbol(t, root, "main.fake", "replace", perms)
	require.False(t, resp.IsError, resp.Content)

	reqs := perms.Requests()
	require.Len(t, reqs, 1)
	require.Equal(t, path, reqs[0].Path, "the grant is keyed on the file, not the project")
	require.Empty(t, reqs[0].GrantKey)
	require.Equal(t, "write", reqs[0].Action)
	require.Equal(t, "replace symbol 'Foo' in main.fake", reqs[0].Description)
	params, ok := reqs[0].Params.(ReplaceSymbolPermissionsParams)
	require.True(t, ok)
	require.Equal(t, path, params.FilePath)
	require.Equal(t, "Bar\nrest\n", params.NewContent)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "Bar\nrest\n", string(content))

	// The result keeps the diff, not the whole file before and after.
	var meta ReplaceSymbolResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	want, _, _ := diff.GenerateDiff("Foo\nrest\n", "Bar\nrest\n", "/main.fake")
	require.Equal(t, want, meta.Diff)
	require.Empty(t, meta.OldContent)
	require.Empty(t, meta.NewContent)
}

func TestReplaceSymbolActions(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"add_before": "Bar\nFoo\nrest\n",
		"add_after":  "Foo\nBar\nrest\n",
		"delete":     "rest\n",
	}
	for action, want := range tests {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, "main.fake")
			require.NoError(t, os.WriteFile(path, []byte("Foo\nrest\n"), 0o644))

			resp := runReplaceSymbol(t, root, path, action, testutil.NewRecordingPermissionService(true))
			require.False(t, resp.IsError, resp.Content)
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, want, string(content))
		})
	}
}

// TestReplaceSymbolSessionGrantCoversOnlyTheFileFolder checks that "allow for
// session" on one replace approves later replaces in the same folder only,
// as it did before replaces were confined to the project.
func TestReplaceSymbolSessionGrantCoversOnlyTheFileFolder(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0o755))
	for _, name := range []string{"sub/a.fake", "sub/b.fake", "main.fake"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("Foo\n"), 0o644))
	}

	svc := permission.NewPermissionService(root, nil, nil)
	events := svc.Subscribe(t.Context())
	prompts := make(chan permission.PermissionRequest, 8)
	go func() {
		for ev := range events {
			prompts <- ev.Payload
			svc.GrantPersistent(ev.Payload)
		}
	}()

	tool := NewReplaceSymbolTool(fakeLSPManager(t, root), svc, nil, nil, root)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	replace := func(name string) {
		t.Helper()
		input, err := json.Marshal(ReplaceSymbolParams{Symbol: "Foo", FilePath: name, Replacement: "Bar", Action: "replace"})
		require.NoError(t, err)
		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: name, Name: ReplaceSymbolToolName, Input: string(input)})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
	}

	replace("sub/a.fake")
	require.Len(t, prompts, 1)
	require.Equal(t, filepath.Join(root, "sub"), (<-prompts).Path)

	replace("sub/b.fake")
	require.Empty(t, prompts, "the grant covers the same folder")

	replace("main.fake")
	require.Len(t, prompts, 1, "the grant does not cover the rest of the project")
	require.Equal(t, root, (<-prompts).Path)
}

// changingPermissionService runs change while the prompt is open, then
// grants, as if the file were edited before the user answered.
type changingPermissionService struct {
	*testutil.RecordingPermissionService
	change func()
}

func (s changingPermissionService) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	s.change()
	return s.RecordingPermissionService.Request(ctx, req)
}

// rewriteKeepingModTime replaces a file's content but keeps its modification
// time, so only a content comparison can tell it changed.
func rewriteKeepingModTime(t *testing.T, path, content string) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
}

func TestReplaceSymbolRefusesFileChangedWhilePrompting(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	require.NoError(t, os.WriteFile(path, []byte("Foo\nrest\n"), 0o644))

	// Same length and modification time, so only the content tells the change apart.
	const changed = "Foo\nREST\n"
	perms := changingPermissionService{
		RecordingPermissionService: testutil.NewRecordingPermissionService(true),
		change:                     func() { rewriteKeepingModTime(t, path, changed) },
	}
	resp := runReplaceSymbol(t, root, "main.fake", "replace", perms)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "no longer matches what was approved")
	require.Contains(t, resp.Content, "Nothing was written")
	require.Contains(t, resp.Content, "Run "+ReplaceSymbolToolName+" again")

	reqs := perms.Requests()
	require.Len(t, reqs, 1)
	params, ok := reqs[0].Params.(ReplaceSymbolPermissionsParams)
	require.True(t, ok)
	require.Equal(t, "Foo\nrest\n", params.OldContent)
	require.Equal(t, "Bar\nrest\n", params.NewContent)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, changed, string(content), "nothing is written over the change")
}

func TestRenameRefusesFileChangedWhilePrompting(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	path := filepath.Join(root, "main.fake")
	const changed = "Fox\n"
	perms := changingPermissionService{
		RecordingPermissionService: testutil.NewRecordingPermissionService(true),
		change:                     func() { rewriteKeepingModTime(t, path, changed) },
	}
	resp, err := runRename(t, root, protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
		protocol.URIFromPath(path): {{Range: protocol.Range{End: protocol.Position{Character: 3}}, NewText: "Bar"}},
	}}, perms, "session")
	require.NoError(t, err)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "no longer matches what was approved")
	require.Contains(t, resp.Content, "Nothing was written")
	require.Len(t, perms.Requests(), 1)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, changed, string(content), "nothing is written over the change")
}

func TestRenameRefusesOrderedEditWhenALaterFileChanged(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	a, b := filepath.Join(root, "a", "a.fake"), filepath.Join(root, "b", "b.fake")
	textEdit := func(path string) protocol.DocumentChange {
		return protocol.DocumentChange{TextDocumentEdit: &protocol.TextDocumentEdit{
			TextDocument: protocol.OptionalVersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: protocol.URIFromPath(path)},
			},
			Edits: []protocol.Or_TextDocumentEdit_edits_Elem{{Value: renameFoo}},
		}}
	}
	// Ordered: a is edited first, so a write of a before b is checked would show.
	edit := protocol.WorkspaceEdit{DocumentChanges: []protocol.DocumentChange{textEdit(a), textEdit(b)}}
	writeRenameFiles(t, root, edit, map[string]string{"a/a.fake": "Foo a\n", "b/b.fake": "Foo b\n"})
	before, err := os.ReadFile(a)
	require.NoError(t, err)

	const changed = "Foo B\n"
	perms := changingPermissionService{
		RecordingPermissionService: testutil.NewRecordingPermissionService(true),
		change:                     func() { rewriteKeepingModTime(t, b, changed) },
	}
	tool := NewRenameTool(fakeLSPManager(t, root), perms, nil, nil, root)
	input, err := json.Marshal(RenameParams{Symbol: "Foo", NewName: "Bar"})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: RenameToolName, Input: string(input)})
	require.NoError(t, err)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "no longer matches what was approved")
	require.Contains(t, resp.Content, "Nothing was written")
	require.Len(t, perms.Requests(), 1)

	after, err := os.ReadFile(a)
	require.NoError(t, err)
	require.Equal(t, before, after, "a is byte-identical")
	content, err := os.ReadFile(b)
	require.NoError(t, err)
	require.Equal(t, changed, string(content))
}
