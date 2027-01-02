package chat

import (
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func rgbEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return uint8(ar>>8) == uint8(br>>8) &&
		uint8(ag>>8) == uint8(bg>>8) &&
		uint8(ab>>8) == uint8(bb>>8)
}

func TestThinkingPanel_TransparentBackground(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	var b strings.Builder
	b.WriteString("## Plan\n\nChecking **bold**, *italic*, and `inline_code`.\n\n> quoted note\n\n")
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&b, "- reasoning line %d with `token_%d`\n", i, i)
	}
	b.WriteString("\n```go\nfmt.Println(\"ok\")\n```\n")

	msg := &message.Message{
		ID:   "thinking-transparent",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: b.String(), StartedAt: 1, FinishedAt: 4},
			message.TextContent{Text: "Done."},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 5},
		},
	}

	const width = 76

	// Baseline: opaque theme paints ThinkingBox background across the panel.
	opaqueSty := styles.CharmtonePantera()
	opaqueItem := NewAssistantMessageItem(&opaqueSty, msg).(*AssistantMessageItem)
	opaqueOut := opaqueItem.RawRender(width)
	opaqueScr := renderANSIToScreen(opaqueOut)
	opaqueThinkingBg := opaqueSty.Messages.ThinkingBox.GetBackground()
	foundOpaquePanelBg := false
	for _, line := range opaqueScr.Lines {
		for _, cell := range line {
			if cell.Width > 0 && rgbEqual(opaqueThinkingBg, cell.Style.Bg) {
				foundOpaquePanelBg = true
				break
			}
		}
	}
	require.True(t, foundOpaquePanelBg, "opaque thinking panel should paint its panel background")

	// Transparent theme clears panel backgrounds while keeping inline-code chips.
	common.InvalidateStyleCaches()
	transSty := opaqueSty.WithTransparentBackground()
	transItem := NewAssistantMessageItem(&transSty, msg).(*AssistantMessageItem)

	require.NotNil(t, transSty.QuietMarkdown.Code.BackgroundColor)
	codeChipBg := lipgloss.Color(*transSty.QuietMarkdown.Code.BackgroundColor)

	assertTransparentThinking := func(t *testing.T, rendered string) (foundBold, foundItalic, foundQuote bool) {
		t.Helper()
		scr := renderANSIToScreen(rendered)
		var foundCodeChip bool
		for y, line := range scr.Lines {
			for x, cell := range line {
				if cell.Width == 0 {
					continue
				}
				if cell.Content == "b" && cell.Style.Attrs&uv.AttrBold != 0 {
					foundBold = true
				}
				if cell.Content == "i" && cell.Style.Attrs&uv.AttrItalic != 0 {
					foundItalic = true
				}
				if cell.Content == "│" {
					foundQuote = true
				}
				if rgbEqual(codeChipBg, cell.Style.Bg) {
					foundCodeChip = true
					continue
				}
				require.Nil(t, cell.Style.Bg,
					fmt.Sprintf("thinking cell %q at (%d,%d) must have no background", cell.Content, x, y))
			}
		}
		require.True(t, foundCodeChip, "inline code chips must keep their background inside transparent thinking panels")
		return foundBold, foundItalic, foundQuote
	}

	// Collapsed view covers the truncation hint and tail lines.
	transOut := transItem.RawRender(width)
	require.Equal(t, lipgloss.Height(opaqueOut), lipgloss.Height(transOut),
		"transparent mode must not change collapsed item height")
	require.Contains(t, transOut, "lines hidden", "collapsed thinking panel should render a truncation hint")
	assertTransparentThinking(t, transOut)

	// Expanded view covers heading, bold, italic, blockquote, list, code block,
	// and inline code across the full document.
	require.True(t, transItem.ToggleExpanded())
	expandedOut := transItem.RawRender(width)
	foundBold, foundItalic, foundQuote := assertTransparentThinking(t, expandedOut)
	require.True(t, foundBold, "expanded thinking panel must render bold text")
	require.True(t, foundItalic, "expanded thinking panel must render italic text")
	require.True(t, foundQuote, "expanded thinking panel must render blockquote")
}

func TestToolOutputPlain_TransparentBackground(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	var lines []string
	for i := 1; i <= 15; i++ {
		lines = append(lines, fmt.Sprintf("output line %d", i))
	}

	input, err := json.Marshal(tools.BashParams{Command: "echo hi", Description: "Print output"})
	require.NoError(t, err)
	meta, err := json.Marshal(tools.BashResponseMetadata{Output: strings.Join(lines, "\n")})
	require.NoError(t, err)

	call := message.ToolCall{ID: "bash-1", Name: tools.BashToolName, Input: string(input), Finished: true}
	res := &message.ToolResult{ToolCallID: "bash-1", Content: strings.Join(lines, "\n"), Metadata: string(meta)}

	sty := styles.CharmtonePantera().WithTransparentBackground()
	item := NewBashToolMessageItem(&sty, call, res, false, "")
	scr := renderANSIToScreen(item.Render(80))

	for y, line := range scr.Lines {
		for x, cell := range line {
			if cell.Width == 0 {
				continue
			}
			require.Nil(t, cell.Style.Bg,
				fmt.Sprintf("plain tool output cell %q at (%d,%d) must have no background", cell.Content, x, y))
		}
	}
}

func TestToolOutputCode_TransparentBackground(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	var code strings.Builder
	code.WriteString("package main\n\nimport \"fmt\"\n\nfunc main() {\n")
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&code, "\tfmt.Println(%d)\n", i)
	}
	code.WriteString("}\n")

	sty := styles.CharmtonePantera().WithTransparentBackground()
	out := toolOutputCodeContent(&sty, "main.go", code.String(), 0, 80, false)
	scr := renderANSIToScreen(out)

	for y, line := range scr.Lines {
		for x, cell := range line {
			if cell.Width == 0 {
				continue
			}
			require.Nil(t, cell.Style.Bg,
				fmt.Sprintf("code tool output cell %q at (%d,%d) must have no background", cell.Content, x, y))
		}
	}
}

func TestToolOutputMarkdown_TransparentBackground(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	var md strings.Builder
	md.WriteString("# Heading\n\nParagraph with `chip`.\n\n")
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&md, "- item %d\n", i)
	}

	sty := styles.CharmtonePantera().WithTransparentBackground()
	out := toolOutputMarkdownContent(&sty, md.String(), 72, false)
	scr := renderANSIToScreen(out)

	require.NotNil(t, sty.QuietMarkdown.Code.BackgroundColor)
	codeChipBg := lipgloss.Color(*sty.QuietMarkdown.Code.BackgroundColor)

	var foundCodeChip bool
	for y, line := range scr.Lines {
		for x, cell := range line {
			if cell.Width == 0 {
				continue
			}
			if rgbEqual(codeChipBg, cell.Style.Bg) {
				foundCodeChip = true
				continue
			}
			require.Nil(t, cell.Style.Bg,
				fmt.Sprintf("markdown tool output cell %q at (%d,%d) must have no background", cell.Content, x, y))
		}
	}
	require.True(t, foundCodeChip, "inline code chips must keep their background in markdown tool output")
}

func TestToolOutputDiff_TransparentBackground(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	var before, after strings.Builder
	before.WriteString("package main\n\nfunc demo() {\n")
	after.WriteString("package main\n\nfunc demo() {\n")
	for i := 1; i <= 12; i++ {
		if i == 3 {
			before.WriteString("\tremoved := true\n")
			after.WriteString("\taddedA := true\n\taddedB := true\n")
			continue
		}
		fmt.Fprintf(&before, "\tv%d := %d\n", i, i)
		fmt.Fprintf(&after, "\tv%d := %d\n", i, i)
	}
	before.WriteString("}\n")
	after.WriteString("}\n")

	sty := styles.CharmtonePantera().WithTransparentBackground()
	insertCodeBg := sty.Diff.InsertLine.Code.GetBackground()
	insertGutterBg := sty.Diff.InsertLine.LineNumber.GetBackground()
	deleteCodeBg := sty.Diff.DeleteLine.Code.GetBackground()
	deleteGutterBg := sty.Diff.DeleteLine.LineNumber.GetBackground()

	for _, tc := range []struct {
		name  string
		width int
	}{
		{name: "unified", width: 72},
		{name: "split", width: 160},
	} {
		t.Run(tc.name, func(t *testing.T) {
			formatter := fileDiff(&sty, "main.go", "", before.String(), after.String())
			out := toolOutputDiffContent(&sty, formatter, tc.width, false)
			scr := renderANSIToScreen(out)

			var foundInsert, foundDelete bool
			for y, line := range scr.Lines {
				for x, cell := range line {
					if cell.Width == 0 {
						continue
					}
					if rgbEqual(insertCodeBg, cell.Style.Bg) || rgbEqual(insertGutterBg, cell.Style.Bg) {
						foundInsert = true
						continue
					}
					if rgbEqual(deleteCodeBg, cell.Style.Bg) || rgbEqual(deleteGutterBg, cell.Style.Bg) {
						foundDelete = true
						continue
					}
					require.Nil(t, cell.Style.Bg,
						fmt.Sprintf("diff cell %q at (%d,%d) must have no background or an insert/delete tint", cell.Content, x, y))
				}
			}
			require.True(t, foundInsert, "diff must keep insert highlight background")
			require.True(t, foundDelete, "diff must keep delete highlight background")
		})
	}
}
