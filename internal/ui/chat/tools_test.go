package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestPartialJSONFields guards the recovery of complete top-level fields
// from a JSON object that is cut off mid-stream.
func TestPartialJSONFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  map[string]any
	}{
		{name: "empty", input: "", want: map[string]any{}},
		{name: "object open only", input: "{", want: map[string]any{}},
		{name: "key without value", input: `{"pattern"`, want: map[string]any{}},
		{name: "colon but no value start", input: `{"pattern":`, want: map[string]any{}},
		{
			name:  "string value streams live",
			input: `{"pattern":"fo`,
			want:  map[string]any{"pattern": "fo"},
		},
		{
			name:  "string value streams live with whitespace",
			input: `{"pattern" :  "fo`,
			want:  map[string]any{"pattern": "fo"},
		},
		{name: "partial key is ignored", input: `{"pattern":"foo","pa`, want: map[string]any{"pattern": "foo"}},
		{
			name:  "value closed, object not",
			input: `{"pattern":"fo"`,
			want:  map[string]any{"pattern": "fo"},
		},
		{
			name:  "several complete fields",
			input: `{"pattern":"foo","path":".","literal_text":true`,
			want:  map[string]any{"pattern": "foo", "path": ".", "literal_text": true},
		},
		{
			name:  "duplicate key overwrites",
			input: `{"pattern":"a","pattern":"b"`,
			want:  map[string]any{"pattern": "b"},
		},
		{
			name:  "trailing garbage after complete object",
			input: `{"pattern":"foo"} extra`,
			want:  map[string]any{"pattern": "foo"},
		},
		{
			name:  "cut unicode escape is trimmed",
			input: `{"pattern":"a\u00`,
			want:  map[string]any{"pattern": "a"},
		},
		{
			name:  "lone trailing backslash is trimmed",
			input: `{"pattern":"a\`,
			want:  map[string]any{"pattern": "a"},
		},
		{
			name:  "escaped quote survives unescaping",
			input: `{"pattern":"a\"b`,
			want:  map[string]any{"pattern": `a"b`},
		},
		{
			name:  "JSON slash escape survives",
			input: `{"pattern":"a\/`,
			want:  map[string]any{"pattern": "a/"},
		},
		{
			name:  "partial bool is ignored",
			input: `{"pattern":"foo","literal_text":tr`,
			want:  map[string]any{"pattern": "foo"},
		},
		{
			name:  "in-flight nested value is ignored",
			input: `{"pattern":"foo","meta":{"a":"x`,
			want:  map[string]any{"pattern": "foo"},
		},
		{
			name:  "numbers are recovered",
			input: `{"count":42,"ratio":1.5`,
			want:  map[string]any{"count": float64(42), "ratio": 1.5},
		},
		{
			name:  "nested values are skipped",
			input: `{"pattern":"foo","meta":{"a":"x","b":true},"include":"*.go"`,
			want:  map[string]any{"pattern": "foo", "include": "*.go"},
		},
		{
			name:  "scalar input yields nothing",
			input: `"garbage"`,
			want:  map[string]any{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := partialJSONFields(tt.input)
			require.Equal(t, tt.want, got)
		})
	}
}

// An expanded tool error shows the whole message wrapped under its tag;
// collapsed it keeps one line and says how much it hid.
func TestToolErrorWrapsWhenExpanded(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	result := &message.ToolResult{Content: "open /a/really/long/path/to/some/file.go: no such file or directory\nsecond line\nthird line"}
	const width = 40

	// A short error that merely wraps shows in full even when collapsed.
	collapsed := ansi.Strip(toolErrorBlock(&sty, result, width, false))
	require.Contains(t, collapsed, "third line")
	require.NotContains(t, collapsed, "lines hidden")

	// A long one collapses to the usual output height.
	long := &message.ToolResult{Content: strings.Repeat("line\n", responseContextHeight+5) + "last line"}
	collapsed = ansi.Strip(toolErrorBlock(&sty, long, width, false))
	require.Contains(t, collapsed, "lines hidden")
	require.NotContains(t, collapsed, "last line")
	require.Contains(t, ansi.Strip(toolErrorBlock(&sty, long, width, true)), "last line")

	expanded := ansi.Strip(toolErrorBlock(&sty, result, width, true))
	require.Contains(t, expanded, "third line")
	require.NotContains(t, expanded, "…")
	lines := strings.Split(expanded, "\n")
	textCol := strings.Index(lines[0], "open")
	for _, ln := range lines[1:] {
		require.LessOrEqual(t, ansi.StringWidth(ln), width)
		require.Equal(t, strings.Repeat(" ", textCol), ln[:textCol], "continuation not hung under the tag: %q", ln)
	}
}

// A long path in an error breaks at its slashes, so the word before it
// stays on the first line and file names are not split.
func TestToolErrorWrapsPathsAtSlashes(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	result := &message.ToolResult{Content: "open /Users/someone/code/project/internal/ui/chat/a_rather_long_file_name.go: no such file or directory"}
	for _, width := range []int{40, 60, 80} {
		out := ansi.Strip(toolErrorBlock(&sty, result, width, false))
		lines := strings.Split(out, "\n")
		require.Containsf(t, lines[0], "open /Users/", "width %d: path pushed off the first line:\n%s", width, out)
		require.Containsf(t, out, "a_rather_long_file_name.go", "width %d: file name split:\n%s", width, out)
		textCol := strings.Index(lines[0], "open")
		for _, ln := range lines[1:] {
			require.LessOrEqualf(t, ansi.StringWidth(ln), width, "width %d: line too wide: %q", width, ln)
			require.Equalf(t, strings.Repeat(" ", textCol), ln[:textCol], "width %d: continuation not hung: %q", width, ln)
		}
	}
}

// TestRenderedToolNameListsJobsForJobOutputWithoutID verifies that a
// job_output call with no shell_id is drawn as the job listing it returns.
func TestRenderedToolNameListsJobsForJobOutputWithoutID(t *testing.T) {
	t.Parallel()
	require.Equal(t, tools.JobListToolName, renderedToolName(message.ToolCall{Name: tools.JobOutputToolName, Input: `{}`}))
	require.Equal(t, tools.JobOutputToolName, renderedToolName(message.ToolCall{Name: tools.JobOutputToolName, Input: `{"shell_id":"001"}`}))
	require.Equal(t, tools.JobListToolName, renderedToolName(message.ToolCall{Name: tools.JobListToolName, Input: `{}`}), "old transcripts still render")
	require.Equal(t, tools.DownloadToolName, renderedToolName(message.ToolCall{Name: tools.FetchToolName, Input: `{"url":"https://x","file_path":"a.txt"}`}))
	require.Equal(t, tools.FetchToolName, renderedToolName(message.ToolCall{Name: tools.FetchToolName, Input: `{"url":"https://x"}`}))
}

// Terminal graphics, clipboard and other commands in tool output must not
// reach the terminal, whichever way the output is rendered.
func TestToolOutputDropsTerminalCommands(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	const content = "one\x1b_Ga=T,f=100;PAYLOAD\x1b\\ \x1bPqPAYLOAD\x1b\\two\n\x1bXPAYLOAD\x1b\\three\x1b^PAYLOAD\x1b\\ four"
	for name, out := range map[string]string{
		"plain":      toolOutputPlainContent(&sty, content, 80, true),
		"code":       toolOutputCodeContent(&sty, "x.go", content, 0, 80, true),
		"plain code": toolOutputCodeContent(&sty, "x.txt", content, 0, 80, true),
	} {
		require.NotContains(t, out, "PAYLOAD", name)
		require.Contains(t, ansi.Strip(out), "one two", name)
		require.Contains(t, ansi.Strip(out), "three four", name)
	}
}
