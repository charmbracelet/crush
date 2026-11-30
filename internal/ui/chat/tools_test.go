package chat

import (
	"strings"
	"testing"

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
