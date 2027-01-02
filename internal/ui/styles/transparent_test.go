package styles

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/require"
)

func TestWithTransparentBackground_ClearsPanelBackgrounds(t *testing.T) {
	t.Parallel()

	for _, name := range BuiltinThemeNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opaque, err := LoadTheme(name)
			require.NoError(t, err)

			// Capture original panel backgrounds so we can also confirm
			// WithTransparentBackground does not mutate the receiver.
			origBg := opaque.Background
			origThinkingBg := opaque.Messages.ThinkingBox.GetBackground()
			origContentLineBg := opaque.Tool.ContentLine.GetBackground()
			origContentCodeBg := opaque.Tool.ContentCodeBg
			origQuietDocBg := opaque.QuietMarkdown.Document.BackgroundColor
			origDiffEqualBg := opaque.Diff.EqualLine.Code.GetBackground()
			require.NotNil(t, origBg)
			require.NotEqual(t, lipgloss.NoColor{}, origThinkingBg)
			require.NotEqual(t, lipgloss.NoColor{}, origContentLineBg)
			require.NotNil(t, origContentCodeBg)
			require.NotNil(t, origQuietDocBg)
			require.NotEqual(t, lipgloss.NoColor{}, origDiffEqualBg)

			got := opaque.WithTransparentBackground()

			// Viewport background, thinking panels, and quiet markdown.
			require.Nil(t, got.Background)
			require.Equal(t, lipgloss.NoColor{}, got.Messages.ThinkingBox.GetBackground())
			require.Nil(t, got.QuietMarkdown.Document.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.BlockQuote.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Paragraph.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.List.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Heading.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H1.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H2.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H3.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H4.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H5.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.H6.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Text.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Strikethrough.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Emph.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Strong.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.HorizontalRule.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Item.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Enumeration.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Task.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Link.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.LinkText.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Image.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.ImageText.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.CodeBlock.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.Table.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.DefinitionList.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.DefinitionTerm.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.DefinitionDescription.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.HTMLBlock.BackgroundColor)
			require.Nil(t, got.QuietMarkdown.HTMLSpan.BackgroundColor)

			// Tool output panels.
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentLine.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentTruncation.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentCodeLine.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentCodeTruncation.GetBackground())
			require.Nil(t, got.Tool.ContentCodeBg)
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentBg.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Tool.ContentLineNumber.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Tool.DiffTruncation.GetBackground())

			// Neutral diff surfaces.
			require.Equal(t, lipgloss.NoColor{}, got.Diff.DividerLine.LineNumber.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.DividerLine.Code.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.MissingLine.LineNumber.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.MissingLine.Code.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.EqualLine.LineNumber.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.EqualLine.Code.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.Filename.LineNumber.GetBackground())
			require.Equal(t, lipgloss.NoColor{}, got.Diff.Filename.Code.GetBackground())

			// Intentional backgrounds remain intact.
			require.NotNil(t, got.QuietMarkdown.Code.BackgroundColor)
			require.Equal(t, *opaque.QuietMarkdown.Code.BackgroundColor, *got.QuietMarkdown.Code.BackgroundColor)
			require.NotNil(t, got.Markdown.Code.BackgroundColor)
			require.Equal(t, *opaque.Markdown.Code.BackgroundColor, *got.Markdown.Code.BackgroundColor)
			require.NotNil(t, got.Markdown.H1.BackgroundColor)
			require.NotNil(t, got.PlanMarkdown.Code.BackgroundColor)
			require.NotNil(t, got.PlanMarkdown.H1.BackgroundColor)
			require.Equal(t, opaque.Diff.InsertLine.LineNumber.GetBackground(), got.Diff.InsertLine.LineNumber.GetBackground())
			require.Equal(t, opaque.Diff.InsertLine.Symbol.GetBackground(), got.Diff.InsertLine.Symbol.GetBackground())
			require.Equal(t, opaque.Diff.InsertLine.Code.GetBackground(), got.Diff.InsertLine.Code.GetBackground())
			require.Equal(t, opaque.Diff.DeleteLine.LineNumber.GetBackground(), got.Diff.DeleteLine.LineNumber.GetBackground())
			require.Equal(t, opaque.Diff.DeleteLine.Symbol.GetBackground(), got.Diff.DeleteLine.Symbol.GetBackground())
			require.Equal(t, opaque.Diff.DeleteLine.Code.GetBackground(), got.Diff.DeleteLine.Code.GetBackground())
			require.Equal(t, opaque.Tool.ErrorTag.GetBackground(), got.Tool.ErrorTag.GetBackground())
			require.Equal(t, opaque.Tool.WarnTag.GetBackground(), got.Tool.WarnTag.GetBackground())
			require.Equal(t, opaque.Tool.NoteTag.GetBackground(), got.Tool.NoteTag.GetBackground())
			require.Equal(t, opaque.Messages.ErrorTag.GetBackground(), got.Messages.ErrorTag.GetBackground())
			require.Equal(t, opaque.TextSelection.GetBackground(), got.TextSelection.GetBackground())
			require.Equal(t, opaque.Button.Focused.GetBackground(), got.Button.Focused.GetBackground())
			require.Equal(t, opaque.Status.ModeBadgeNormal.GetBackground(), got.Status.ModeBadgeNormal.GetBackground())
			require.Equal(t, opaque.Dialog.SelectedItem.GetBackground(), got.Dialog.SelectedItem.GetBackground())

			// Original styles must remain unmodified.
			require.Equal(t, origBg, opaque.Background)
			require.Equal(t, origThinkingBg, opaque.Messages.ThinkingBox.GetBackground())
			require.Equal(t, origContentLineBg, opaque.Tool.ContentLine.GetBackground())
			require.Equal(t, origContentCodeBg, opaque.Tool.ContentCodeBg)
			require.Equal(t, origQuietDocBg, opaque.QuietMarkdown.Document.BackgroundColor)
			require.Equal(t, origDiffEqualBg, opaque.Diff.EqualLine.Code.GetBackground())
		})
	}
}
