package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/stretchr/testify/require"
)

func TestEditToolsPreserveLineEndings(t *testing.T) {
	t.Parallel()

	// The file is always one/two/three/four, ending in the given line
	// endings. majority is the ending that lines added to it must take.
	files := []struct {
		name     string
		endings  [4]string
		majority string
	}{
		{"pure LF", [4]string{"\n", "\n", "\n", "\n"}, "\n"},
		{"pure CRLF", [4]string{"\r\n", "\r\n", "\r\n", "\r\n"}, "\r\n"},
		{"LF with one stray CRLF", [4]string{"\n", "\n", "\r\n", "\n"}, "\n"},
		{"CRLF with one stray LF", [4]string{"\r\n", "\r\n", "\n", "\r\n"}, "\r\n"},
	}

	// The model never sees a CR, so old and new are LF only.
	edits := []struct {
		name     string
		old, new string
		want     func(n [4]string, majority string) string
	}{
		{
			name: "single line",
			old:  "wo", new: "WO",
			want: func(n [4]string, _ string) string {
				return "one" + n[0] + "tWO" + n[1] + "three" + n[2] + "four" + n[3]
			},
		},
		{
			name: "multi line",
			old:  "wo\nthr", new: "WO\nTHR",
			want: func(n [4]string, _ string) string {
				return "one" + n[0] + "tWO" + n[1] + "THRee" + n[2] + "four" + n[3]
			},
		},
		{
			name: "added line",
			old:  "two\n", new: "two\nextra\n",
			want: func(n [4]string, majority string) string {
				return "one" + n[0] + "two" + n[1] + "extra" + majority + "three" + n[2] + "four" + n[3]
			},
		},
		{
			name: "single line deletion",
			old:  "wo", new: "",
			want: func(n [4]string, _ string) string {
				return "one" + n[0] + "t" + n[1] + "three" + n[2] + "four" + n[3]
			},
		},
		{
			name: "multi line deletion",
			old:  "wo\nthr", new: "",
			want: func(n [4]string, _ string) string {
				return "one" + n[0] + "tee" + n[1] + "four" + n[3]
			},
		},
	}

	setup := func(t *testing.T, content string) (editContext, string) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "test.txt")
		require.NoError(t, os.WriteFile(filePath, []byte(content), 0o644))
		return editContext{
			ctx:         context.WithValue(t.Context(), SessionIDContextKey, "session"),
			permissions: &mockPermissionService{},
			files:       &mockHistoryService{},
			filetracker: &mockEditFileTracker{lastRead: time.Now().Add(time.Second)},
			workingDir:  dir,
			root:        fsext.NewRoot(dir),
		}, filePath
	}
	toLF := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	call := fantasy.ToolCall{ID: "call"}

	for _, f := range files {
		initial := "one" + f.endings[0] + "two" + f.endings[1] + "three" + f.endings[2] + "four" + f.endings[3]

		for _, e := range edits {
			want := e.want(f.endings, f.majority)
			check := func(t *testing.T, filePath string, resp fantasy.ToolResponse, metaDiff string) {
				t.Helper()
				require.False(t, resp.IsError, resp.Content)

				got, err := os.ReadFile(filePath)
				require.NoError(t, err)
				require.Equal(t, want, string(got))
				wantDiff, _, _ := diff.GenerateDiff(toLF(initial), toLF(want), "test.txt")
				require.Equal(t, wantDiff, metaDiff, "metadata old and new must share an encoding")
				require.NotContains(t, resp.Metadata, "_content", "the whole file is not kept, only its diff")
			}
			name := f.name + "/" + e.name

			t.Run("edit/"+name, func(t *testing.T) {
				t.Parallel()
				edit, filePath := setup(t, initial)
				resp, err := replaceContent(edit, filePath, e.old, e.new, false, call)
				require.NoError(t, err)
				var meta EditResponseMetadata
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
				check(t, filePath, resp, meta.Diff)
			})

			t.Run("multiedit/"+name, func(t *testing.T) {
				t.Parallel()
				edit, filePath := setup(t, initial)
				resp, err := processMultiEditExistingFile(edit, MultiEditParams{
					FilePath: filePath,
					Edits:    []MultiEditOperation{{OldString: e.old, NewString: e.new}},
				}, call)
				require.NoError(t, err)
				var meta MultiEditResponseMetadata
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
				check(t, filePath, resp, meta.Diff)
			})

			if e.new != "" {
				continue
			}
			t.Run("delete/"+name, func(t *testing.T) {
				t.Parallel()
				edit, filePath := setup(t, initial)
				resp, err := deleteContent(edit, filePath, e.old, false, call)
				require.NoError(t, err)
				var meta EditResponseMetadata
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
				check(t, filePath, resp, meta.Diff)
			})
		}
	}
}
