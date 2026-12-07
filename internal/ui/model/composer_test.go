package model

import (
	"image"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/workspace"
)

func TestComposerBodyPaddingTightensOnNarrowTerminals(t *testing.T) {
	t.Parallel()

	u := newTestUI()

	u.width = 43
	require.Equal(t, 1, u.composerBodyPadding())

	u.width = 44
	require.Equal(t, 2, u.composerBodyPadding())
}

func TestComposerBodyStyleAppliesFrameInsetAndSurface(t *testing.T) {
	t.Parallel()

	u := newTestUI()

	style := u.composerBodyStyle(40)
	require.Equal(t, 39, style.GetWidth())
	require.Equal(t, 2, style.GetPaddingLeft())
	require.Equal(t, 2, style.GetPaddingRight())
	require.Equal(t, 1, style.GetPaddingTop())

	// The body surface paints the raised background under the prompt.
	rendered := style.Render("x")
	require.NotNil(t, u.com.Styles.Editor.ComposerBody.GetBackground())
	require.Contains(t, rendered, u.com.Styles.Editor.ComposerBody.Render("x"))
}

func TestFrameComposerTintRoutesByModeAndFocus(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	const width = 20
	const body = "hello"

	render := func(styleName string) string {
		style := u.com.Styles.Editor.Frame
		switch styleName {
		case "blurred":
			style = u.com.Styles.Editor.FrameBlurred
		case "shell":
			style = u.com.Styles.Editor.FrameShell
		case "shell-blurred":
			style = u.com.Styles.Editor.FrameShellBlurred
		}
		return style.Width(width).Render(body)
	}

	// Focused agent frame uses the accent.
	u.focus = uiFocusEditor
	u.bangMode = false
	require.Equal(t, render("focused"), u.frameComposer(width, body))

	// Blurred agent frame uses the muted hairline.
	u.focus = uiFocusMain
	require.Equal(t, render("blurred"), u.frameComposer(width, body))

	// Focused shell frame uses the secondary categorical color.
	u.focus = uiFocusEditor
	u.bangMode = true
	require.Equal(t, render("shell"), u.frameComposer(width, body))

	// Blurred shell frame falls back to the same hairline as a blurred agent.
	u.focus = uiFocusMain
	require.Equal(t, render("shell-blurred"), u.frameComposer(width, body))
}

func TestComposerMetaLayoutDropsFieldsInOpenCodeOrder(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	full := composerMeta{
		agent:    "Coder",
		auto:     true,
		model:    "claude-sonnet-4",
		provider: "Anthropic / Claude",
		variant:  "High",
		speed:    "fast",
		limit:    "200K context",
	}

	// A wide row keeps everything, including auto permissions.
	got := u.composerMetaLayout(composerMetaWidth(full), full)
	require.Equal(t, full, got)

	// One column tighter drops auto permissions first.
	got = u.composerMetaLayout(composerMetaWidth(full)-1, full)
	require.False(t, got.auto)
	require.Equal(t, full.provider, got.provider)
	require.Equal(t, full.model, got.model)

	// Tighter still shortens the provider to its last path segment.
	short := full
	short.auto = false
	short.provider = "Claude"
	got = u.composerMetaLayout(composerMetaWidth(short), full)
	require.Equal(t, "Claude", got.provider)

	// When even the short provider does not fit, provider disappears.
	noProvider := short
	noProvider.provider = ""
	noProviderWidth := composerMetaWidth(noProvider)
	got = u.composerMetaLayout(noProviderWidth, full)
	require.Empty(t, got.provider)
	require.Equal(t, "claude-sonnet-4", got.model)
}

func TestComposerMetaLayoutTruncatesModelAtNarrowWidths(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	full := composerMeta{
		agent: "Coder",
		model: "a-very-long-model-name-that-cannot-fit",
		limit: "200K context",
	}

	const width = 40
	got := u.composerMetaLayout(width, full)
	require.LessOrEqual(t, composerMetaWidth(got), width)
	require.NotEqual(t, full.model, got.model)
	require.Contains(t, got.model, "…")
}

func TestComposerMetadataRowShowsModelAndLimit(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.agentReady = true
	u.agentModel = workspace.AgentModel{
		Agent: config.AgentCoder,
		CatwalkCfg: catwalk.Model{
			Name:          "Claude Sonnet",
			ContextWindow: 200_000,
		},
		ModelCfg: config.SelectedModel{Provider: "anthropic"},
	}

	row := ansi.Strip(u.composerMetadataRow(120))
	require.Contains(t, row, "Coder")
	require.Contains(t, row, "Claude Sonnet")
	require.Contains(t, row, "anthropic")
	require.Contains(t, row, "200K context")
	require.NotContains(t, row, "auto")
}

func TestComposerSurfaceFillsMetadataBackground(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.agentReady = true
	u.agentModel = workspace.AgentModel{
		Agent: config.AgentCoder,
		CatwalkCfg: catwalk.Model{
			Name:          "Claude Sonnet",
			ContextWindow: 200_000,
		},
		ModelCfg: config.SelectedModel{Provider: "anthropic"},
	}

	const width = 80
	out := u.renderEditorView(width)
	lines := strings.Split(out, "\n")

	buf := uv.NewScreenBuffer(width, len(lines))
	uv.NewStyledString(out).Draw(&buf, buf.Bounds())

	metaRow := -1
	for y, line := range lines {
		if strings.Contains(ansi.Strip(line), "Coder") {
			metaRow = y
			break
		}
	}
	require.NotEqual(t, -1, metaRow, "metadata row must render")

	// Column zero is the composer frame, which is not part of the surface.
	for x := 1; x < width; x++ {
		cell := buf.CellAt(x, metaRow)
		require.NotNil(t, cell, "cell %d,%d", x, metaRow)
		require.NotNil(t, cell.Style.Bg, "metadata cell %d punched through the composer surface", x)
	}
}

func TestComposerMetadataRowEmptyWithoutModel(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	require.Empty(t, u.composerMetadataRow(80))
}

func TestComposerMetadataRowShellModeUsesShellStyle(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.focus = uiFocusEditor
	u.bangMode = true

	focused := u.composerMetadataRow(80)
	require.Equal(t, "Shell", ansi.Strip(focused))

	u.focus = uiFocusMain
	blurred := u.composerMetadataRow(80)
	require.Equal(t, "Shell", ansi.Strip(blurred))
	require.NotEqual(t, focused, blurred, "shell metadata loses bold when blurred")
}

func TestComposerFooterRowIdleShowsWorkingDirAndBranch(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.gitBranch = "main"

	row := ansi.Strip(u.composerFooterRow(120))
	require.Contains(t, row, "crush-test")
	require.Contains(t, row, ":main")
	require.NotContains(t, row, "interrupt")
}

func TestComposerFooterRowBusyAndCanceling(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.agentBusyCache.set(true)

	busy := ansi.Strip(u.composerFooterRow(120))
	require.Contains(t, busy, "[⋯]")
	require.Contains(t, busy, "esc")
	require.Contains(t, busy, "interrupt")
	require.NotContains(t, busy, "again")

	u.isCanceling = true
	canceling := ansi.Strip(u.composerFooterRow(120))
	require.Contains(t, canceling, "[⋯]")
	require.Contains(t, canceling, "esc")
	require.Contains(t, canceling, "again to interrupt")
}

func TestComposerFooterRowTruncatesToWidth(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.gitBranch = "a-very-long-branch-name"

	require.LessOrEqual(t, ansi.StringWidth(u.composerFooterRow(6)), 6)
}

func TestComposerAttachmentRowsCountChips(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	renderer := attachments.NewRenderer(u.com.Styles.Attachments)
	u.attachments = attachments.New(renderer, attachments.Keymap{})

	require.Zero(t, u.composerAttachmentRows())
	require.True(t, u.attachments.Update(message.Attachment{FileName: "test.txt"}))
	require.Equal(t, 1, u.composerAttachmentRows())
}

func TestComposerRenderIncludesAttachmentChipsInsideFrame(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	renderer := attachments.NewRenderer(u.com.Styles.Attachments)
	u.attachments = attachments.New(renderer, attachments.Keymap{})
	u.updateLayoutAndSize()
	require.True(t, u.attachments.Update(message.Attachment{FileName: "test.txt"}))
	u.updateLayoutAndSize()

	out := ansi.Strip(u.renderEditorView(u.layout.editor.Dx()))
	require.Contains(t, out, "test.txt")
	require.Contains(t, out, "┃")
	require.Contains(t, out, "▀")
}

func TestComposerAutocompleteVisibleGating(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.completions = completions.New(
		u.com.Styles.Completions.Normal,
		u.com.Styles.Completions.Focused,
		u.com.Styles.Completions.Match,
	)
	u.completionsOpen = true

	// No items means nothing to show even with enough rows.
	u.layout.editor = image.Rect(0, 0, 80, 20)
	require.False(t, u.composerAutocompleteVisible())

	u.completions.SetItemsWithMentions([]completions.FileCompletionValue{{Path: "main.go"}}, nil, nil, nil)
	u.layout.editor = image.Rect(0, 0, 80, 14)
	require.True(t, u.composerAutocompleteVisible())

	// A prompt shorter than 14 rows keeps the popup out of the way.
	u.layout.editor = image.Rect(0, 0, 80, 13)
	require.False(t, u.composerAutocompleteVisible())

	// The home screen never shows composer autocomplete.
	u.layout.editor = image.Rect(0, 0, 80, 20)
	u.state = uiLanding
	require.False(t, u.composerAutocompleteVisible())

	// A closed popup is hidden regardless of size.
	u.state = uiChat
	u.completionsOpen = false
	require.False(t, u.composerAutocompleteVisible())
}

func TestComposerLayoutReservesChromeAndAttachmentRows(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.updateLayoutAndSize()

	want := u.textarea.Height() + composerChromeHeight + u.composerRowsAboveTextarea()
	require.Equal(t, want, u.layout.editor.Dy())
	require.Zero(t, u.composerRowsAboveTextarea())

	renderer := attachments.NewRenderer(u.com.Styles.Attachments)
	u.attachments = attachments.New(renderer, attachments.Keymap{})
	require.True(t, u.attachments.Update(message.Attachment{FileName: "test.txt"}))
	u.updateLayoutAndSize()

	require.Equal(t, 1, u.composerRowsAboveTextarea())
	want = u.textarea.Height() + composerChromeHeight + 1
	require.Equal(t, want, u.layout.editor.Dy())
}

func TestComposerChromeRowsOnlyOnChat(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	require.True(t, u.composerChromeRows())

	u.state = uiLanding
	require.False(t, u.composerChromeRows())
}

func TestComposerFooterRowSubagentsOnly(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.subAgentsRunning = 1

	row := ansi.Strip(u.composerFooterRow(120))
	require.Contains(t, row, "[⋯]")
	require.Contains(t, row, "1 subagent working")
	require.NotContains(t, row, "interrupt")
	require.NotContains(t, row, "crush-test", "a running subagent keeps the footer out of the idle state")
}

func TestComposerFooterRowBusyWithSubagentsShowsBoth(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.agentBusyCache.set(true)
	u.subAgentsRunning = 3

	row := ansi.Strip(u.composerFooterRow(120))
	require.Contains(t, row, "esc")
	require.Contains(t, row, "interrupt")
	require.Contains(t, row, "3 subagents working")
}

func TestSubagentWorkingLabel(t *testing.T) {
	t.Parallel()

	require.Equal(t, "1 subagent working", subagentWorkingLabel(1))
	require.Equal(t, "2 subagents working", subagentWorkingLabel(2))
}

func TestComposerSourceLabelOnlyWhenSourceExists(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})

	require.Empty(t, u.composerSourceLabel(), "no attachment means no label")
	require.NotContains(t, ansi.Strip(u.composerFooterRow(120)), "attachment")

	require.True(t, u.attachments.Update(message.Attachment{FileName: "auth.go"}))
	require.Equal(t, "auth.go", u.composerSourceLabel())

	require.True(t, u.attachments.Update(message.Attachment{FileName: "main.go"}))
	require.Equal(t, "2 attachments", u.composerSourceLabel())
	require.Contains(t, ansi.Strip(u.composerFooterRow(120)), "2 attachments")
}

func TestComposerPlaceholderResolvesTargets(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.askExample = "explain the parser"
	u.shellExample = "go test ./..."
	u.textarea.SetWidth(80)

	require.Equal(t, `Ask anything "explain the parser"`, u.composerPlaceholder())

	u.bangMode = true
	require.Equal(t, `Run a command "go test ./..."`, u.composerPlaceholder())

	u.bangMode = false
	u.homePrompt = true
	require.Equal(t, "What shall we build?", u.composerPlaceholder())
}
