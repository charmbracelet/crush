package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// Sessions saved before edits kept just their diff carry the whole file
// before and after; the UI must show the same thing for both kinds.
func TestEditDiffMetadata_RendersLikeWholeFiles(t *testing.T) {
	t.Parallel()

	var big strings.Builder
	big.WriteString("package main\n\nimport \"fmt\"\n\n")
	for i := range 2000 {
		fmt.Fprintf(&big, "func f%d() {\n\tfmt.Println(%d)\n}\n", i, i)
	}
	bigFile := big.String()
	lines := strings.SplitAfter(bigFile, "\n")
	edited := func(at ...int) string {
		out := append([]string(nil), lines...)
		for _, i := range at {
			out[i] = "\t// Edited.\n" + strings.ToUpper(out[i]) + "\textra()\n"
		}
		return strings.Join(out, "")
	}

	cases := []struct {
		name     string
		file     string
		old, new string
		failed   bool
		isError  bool
	}{
		{name: "middle of a large file", file: "/repo/main.go", old: bigFile, new: edited(3001)},
		{name: "hunks far apart", file: "/repo/main.go", old: bigFile, new: edited(5, 2500, 5990)},
		{name: "hunks close together", file: "/repo/main.go", old: bigFile, new: edited(100, 104, 109)},
		{name: "first and last lines", file: "/repo/main.go", old: bigFile, new: edited(0, len(lines)-2)},
		{name: "no newline at the end", file: "/repo/a.py", old: "a = 1\nb = 2\nc = 3", new: "a = 1\nb = 20\nc = 30"},
		{name: "newline added at the end", file: "/repo/a.py", old: "a = 1\nb = 2", new: "a = 1\nb = 2\n"},
		{name: "new file", file: "/repo/new.go", old: "", new: "package main\n\nfunc main() {\n\tprintln(1)\n}\n"},
		{name: "everything deleted", file: "/repo/gone.txt", old: "one\ntwo\nthree\n", new: ""},
		{name: "no extension", file: "/repo/script", old: "#!/bin/sh\necho a\necho b\n", new: "#!/bin/sh\necho a\necho c\n"},
		{name: "denied", file: "/repo/main.go", old: bigFile, new: edited(40), isError: true},
		{name: "some edits failed", file: "/repo/main.go", old: bigFile, new: edited(40), failed: true},
	}

	for _, tc := range cases {
		for _, toolName := range []string{tools.EditToolName, tools.MultiEditToolName, tools.ReplaceSymbolToolName} {
			if toolName == tools.ReplaceSymbolToolName && (tc.isError || tc.failed) {
				// Replacements report errors without a diff.
				continue
			}
			t.Run(toolName+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				// The producers label the diff with the path relative to
				// the working directory; the UI must not depend on it.
				patch, additions, removals := diff.GenerateDiff(tc.old, tc.new, strings.TrimPrefix(tc.file, "/repo"))
				var failed []tools.FailedEdit
				if tc.failed {
					failed = []tools.FailedEdit{{Index: 2, Error: "not found"}}
				}
				var oldMeta, newMeta any
				input := fmt.Sprintf(`{"file_path":%q,"old_string":"x","new_string":"y"}`, tc.file)
				switch toolName {
				case tools.EditToolName:
					oldMeta = tools.EditResponseMetadata{Additions: additions, Removals: removals, OldContent: tc.old, NewContent: tc.new}
					newMeta = tools.EditResponseMetadata{Additions: additions, Removals: removals, Diff: patch}
				case tools.ReplaceSymbolToolName:
					oldMeta = tools.ReplaceSymbolResponseMetadata{FilePath: tc.file, Action: "replace", OldContent: tc.old, NewContent: tc.new}
					newMeta = tools.ReplaceSymbolResponseMetadata{FilePath: tc.file, Action: "replace", Diff: patch}
					input = fmt.Sprintf(`{"file_path":%q,"symbol":"f1","replacement":"y"}`, tc.file)
				default:
					oldMeta = tools.MultiEditResponseMetadata{Additions: additions, Removals: removals, EditsApplied: 1, EditsFailed: failed, OldContent: tc.old, NewContent: tc.new}
					newMeta = tools.MultiEditResponseMetadata{Additions: additions, Removals: removals, EditsApplied: 1, EditsFailed: failed, Diff: patch}
					input = fmt.Sprintf(`{"file_path":%q,"edits":[{"old_string":"x","new_string":"y"},{"old_string":"z","new_string":"w"}]}`, tc.file)
				}

				sty := styles.CharmtonePantera()
				item := func(meta any) *baseToolMessageItem {
					raw, err := json.Marshal(meta)
					require.NoError(t, err)
					call := message.ToolCall{ID: "c1", Name: toolName, Input: input, Finished: true}
					result := &message.ToolResult{ToolCallID: "c1", Name: toolName, Content: "done", Metadata: string(raw), IsError: tc.isError}
					switch toolName {
					case tools.EditToolName:
						return NewEditToolMessageItem(&sty, call, result, false).(*baseToolMessageItem)
					case tools.ReplaceSymbolToolName:
						return NewReplaceSymbolToolMessageItem(&sty, call, result, false).(*baseToolMessageItem)
					}
					return NewMultiEditToolMessageItem(&sty, call, result, false).(*baseToolMessageItem)
				}
				oldItem, newItem := item(oldMeta), item(newMeta)

				// Wider than maxTextWidth renders a split diff; narrower, a
				// unified one.
				for _, width := range []int{100, 180} {
					require.Equal(t, oldItem.RawRender(width), newItem.RawRender(width), "collapsed at width %d", width)
				}
				oldItem.ToggleExpanded()
				newItem.ToggleExpanded()
				for _, width := range []int{100, 180} {
					require.Equal(t, oldItem.RawRender(width), newItem.RawRender(width), "expanded at width %d", width)
				}
				require.Contains(t, stripANSI(newItem.RawRender(100)), "@@", "a diff is drawn")
				require.Equal(t, oldItem.formatResultForCopy(), newItem.formatResultForCopy())
			})
		}
	}
}
