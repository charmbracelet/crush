package chat

import (
	"fmt"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestToolGlyph guards the mapping from tool names to OpenCode's inline
// glyphs, including the humanized names the renderers pass to toolHeader.
func TestToolGlyph(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want string
	}{
		{tools.ReadToolName, styles.ToolReadIcon},
		{tools.GlobToolName, styles.ToolSearchIcon},
		{tools.GrepToolName, styles.ToolSearchIcon},
		{tools.WriteToolName, styles.ToolWriteIcon},
		{tools.EditToolName, styles.ToolEditIcon},
		{tools.ShellToolName, styles.ToolShellIcon},
		{tools.QuestionToolName, styles.ToolQuestionIcon},
		{"Read", styles.ToolReadIcon},
		{"Glob", styles.ToolSearchIcon},
		{"Grep", styles.ToolSearchIcon},
		{"Write", styles.ToolWriteIcon},
		{"Edit", styles.ToolEditIcon},
		{"Shell", styles.ToolShellIcon},
		{"Question", styles.ToolQuestionIcon},
		{"Create Subagent", ""},
		{"unknown", ""},
	}

	for _, tt := range tests {
		require.Equal(t, tt.want, toolGlyph(tt.name), "toolGlyph(%q)", tt.name)
	}
}

// TestToolHeaderUsesGlyph guards that a tool header leads with the tool's
// inline glyph instead of the generic status icon.
func TestToolHeaderUsesGlyph(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	tests := []struct {
		name  string
		glyph string
	}{
		{"Read", styles.ToolReadIcon},
		{"Glob", styles.ToolSearchIcon},
		{"Grep", styles.ToolSearchIcon},
		{"Write", styles.ToolWriteIcon},
		{"Edit", styles.ToolEditIcon},
		{"Shell", styles.ToolShellIcon},
		{"Question", styles.ToolQuestionIcon},
	}

	for _, tt := range tests {
		out := ansi.Strip(toolHeader(&sty, ToolStatusSuccess, tt.name, 80, nil, "param"))
		require.Contains(t, out, tt.glyph+" "+tt.name, "header for %q", tt.name)
		require.NotContains(t, out, styles.ToolSuccess+" "+tt.name,
			"header for %q must not fall back to the status icon", tt.name)
	}

	// Unknown tools keep the status icon.
	out := ansi.Strip(toolHeader(&sty, ToolStatusSuccess, "Create Subagent", 80, nil, "task"))
	require.Contains(t, out, styles.ToolSuccess+" Create Subagent")
}

// TestGrepToolMessageItem_MatchCount guards that a completed grep header
// quotes the pattern and pluralizes the match count from its metadata.
func TestGrepToolMessageItem_MatchCount(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	tests := []struct {
		name  string
		count int
		want  string
	}{
		{"one match", 1, "(1 match)"},
		{"many matches", 3, "(3 matches)"},
		{"zero matches", 0, "(0 matches)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
				ToolCall: message.ToolCall{
					ID:       "grep-count",
					Name:     "grep",
					Input:    `{"pattern":"needle"}`,
					Finished: true,
				},
				Result: &message.ToolResult{
					ToolCallID: "grep-count",
					Name:       "grep",
					Content:    "match",
					Metadata:   fmt.Sprintf(`{"number_of_matches":%d}`, tt.count),
				},
				Status: ToolStatusSuccess,
			}))
			require.Contains(t, out, `"needle"`)
			require.Contains(t, out, tt.want)
			require.NotContains(t, out, `"needle"needle`)
		})
	}
}

// TestGlobToolMessageItem_MatchCount guards that a completed glob header
// quotes the pattern and pluralizes the file count from its metadata.
func TestGlobToolMessageItem_MatchCount(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GlobToolRenderContext{}
	tests := []struct {
		name  string
		count int
		want  string
	}{
		{"one match", 1, "(1 match)"},
		{"many matches", 5, "(5 matches)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
				ToolCall: message.ToolCall{
					ID:       "glob-count",
					Name:     "glob",
					Input:    `{"pattern":"*.go","path":"src"}`,
					Finished: true,
				},
				Result: &message.ToolResult{
					ToolCallID: "glob-count",
					Name:       "glob",
					Content:    "main.go",
					Metadata:   fmt.Sprintf(`{"number_of_files":%d}`, tt.count),
				},
				Status: ToolStatusSuccess,
			}))
			require.Contains(t, out, `"*.go"`)
			require.Contains(t, out, "path=src")
			require.Contains(t, out, tt.want)
		})
	}
}

// TestGrepToolMessageItem_ErrorHasNoMatchCount guards that a failed grep
// never appends a match count, even when metadata parses.
func TestGrepToolMessageItem_ErrorHasNoMatchCount(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ctx := &GrepToolRenderContext{}
	out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
		ToolCall: message.ToolCall{
			ID:       "grep-err",
			Name:     "grep",
			Input:    `{"pattern":"needle"}`,
			Finished: true,
		},
		Result: &message.ToolResult{
			ToolCallID: "grep-err",
			Name:       "grep",
			Content:    "boom",
			Metadata:   `{"number_of_matches":7}`,
			IsError:    true,
		},
		Status: ToolStatusError,
	}))
	require.NotContains(t, out, "(7 matches)")
	require.NotContains(t, out, "(1 match)")
}

// TestPendingInlineTool guards the shape of the quiet running row.
func TestPendingInlineTool(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	a := anim.New(anim.Settings{ID: "inline-anim", Label: "Working"})

	out := ansi.Strip(pendingInlineTool(&sty, "Reading file…", a))
	require.Contains(t, out, "Reading file…")
	require.True(t, len(out) > len("Reading file…"), "the spinner must precede the pending text")

	out = ansi.Strip(pendingInlineTool(&sty, "Reading file…", nil))
	require.Equal(t, "Reading file…", out)
}
