package chat

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// Sessions saved before view and bash kept their output once carry a copy
// in the metadata; the UI must show the same thing for both kinds.
func TestToolOutputOnce_RendersLikeMetadataCopy(t *testing.T) {
	t.Parallel()

	const redactNote = "[Crush hid 1 secret(s) in this output and replaced each with a [REDACTED:<kind>#<id>] placeholder. " +
		"The real values are unchanged on disk and in the environment; do not ask for them. " +
		"To edit text around a secret, copy its placeholder exactly and Crush writes the real value back.]\n\n"

	cases := []struct {
		name     string
		toolName string
		input    string
		content  string
		oldMeta  string
		newMeta  string
		// The rendered output must show want.
		want string
	}{
		{
			name:     "bash",
			toolName: "bash",
			input:    `{"command":"ls","description":"list"}`,
			content:  "a.go\nb.go\n\n\n<cwd>/repo</cwd>",
			oldMeta:  `{"start_time":1,"end_time":2,"output":"a.go\nb.go\n","description":"list","working_directory":"/repo"}`,
			newMeta:  `{"start_time":1,"end_time":2,"description":"list","working_directory":"/repo"}`,
			want:     "b.go",
		},
		{
			name:     "bash with stderr, redaction note and hook feedback",
			toolName: "bash",
			input:    `{"command":"make"}`,
			content:  redactNote + "token=[REDACTED:api-key#1]\nboom\nExit code 2\n\n<cwd>/repo</cwd>\nHook feedback: be careful",
			oldMeta:  `{"output":"token=[REDACTED:api-key#1]\nboom\nExit code 2","working_directory":"/repo"}`,
			newMeta:  `{"working_directory":"/repo"}`,
			want:     "boom",
		},
		{
			name:     "bash without output",
			toolName: "bash",
			input:    `{"command":"true"}`,
			content:  "no output",
			oldMeta:  `{"output":"","working_directory":"/repo"}`,
			newMeta:  `{"working_directory":"/repo"}`,
			want:     "true",
		},
		{
			name:     "view",
			toolName: "view",
			input:    `{"file_path":"/repo/main.go"}`,
			content:  "<file>\n     1|package main\n     2|\n     3|func main() { print(\"a|b\") }\n</file>\n",
			oldMeta:  `{"file_path":"/repo/main.go","content":"package main\n\nfunc main() { print(\"a|b\") }"}`,
			newMeta:  `{"file_path":"/repo/main.go"}`,
			want:     "func main",
		},
		{
			name:     "view with offset, more lines, diagnostics and redaction note",
			toolName: "view",
			input:    `{"file_path":"/repo/x.txt","offset":99998,"limit":3}`,
			content: redactNote + "<file>\n 99999|key [REDACTED:api-key#1]\n100000|  indented\n100001|\n\n" +
				"(File has more lines. Use 'offset' parameter to read beyond line 100001)\n</file>\n" +
				"<file_diagnostics>\nError: x.txt:1:1 bad\n</file_diagnostics>\n",
			oldMeta: `{"file_path":"/repo/x.txt","content":"key [REDACTED:api-key#1]\n  indented\n"}`,
			newMeta: `{"file_path":"/repo/x.txt"}`,
			want:    "indented",
		},
		{
			name:     "view of an empty file",
			toolName: "view",
			input:    `{"file_path":"/repo/empty.txt"}`,
			content:  "<file>\n\n</file>\n",
			oldMeta:  `{"file_path":"/repo/empty.txt","content":""}`,
			newMeta:  `{"file_path":"/repo/empty.txt"}`,
			want:     "empty.txt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sty := styles.CharmtonePantera()
			call := message.ToolCall{ID: "c1", Name: tc.toolName, Input: tc.input, Finished: true}
			item := func(meta string) *baseToolMessageItem {
				result := &message.ToolResult{ToolCallID: "c1", Name: tc.toolName, Content: tc.content, Metadata: meta}
				var it ToolMessageItem
				if tc.toolName == "bash" {
					it = NewBashToolMessageItem(&sty, call, result, false, "/repo")
				} else {
					it = NewViewToolMessageItem(&sty, call, result, false)
				}
				return toolItemBase(t, it)
			}
			oldItem, newItem := item(tc.oldMeta), item(tc.newMeta)

			require.Equal(t, oldItem.RawRender(100), newItem.RawRender(100))
			require.Contains(t, ansi.Strip(newItem.RawRender(100)), tc.want)
			oldItem.ToggleExpanded()
			newItem.ToggleExpanded()
			require.Equal(t, oldItem.RawRender(100), newItem.RawRender(100), "expanded")
			require.Equal(t, oldItem.formatResultForCopy(), newItem.formatResultForCopy())
		})
	}
}

func toolItemBase(t *testing.T, it ToolMessageItem) *baseToolMessageItem {
	t.Helper()
	switch v := it.(type) {
	case *BashToolMessageItem:
		return v.baseToolMessageItem
	case *baseToolMessageItem:
		return v
	}
	t.Fatalf("unexpected tool item %T", it)
	return nil
}
