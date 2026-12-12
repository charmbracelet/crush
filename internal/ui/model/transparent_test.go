package model

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

type newUITestWorkspace struct {
	themeTestWorkspace
}

func (*newUITestWorkspace) ShouldOnboard() bool                       { return false }
func (*newUITestWorkspace) ProjectNeedsInitialization() (bool, error) { return false, nil }
func (*newUITestWorkspace) AgentModel() workspace.AgentModel          { return workspace.AgentModel{} }

func newTransparentTestUI(t *testing.T, cfg *config.Config) *UI {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
	}
	if cfg.Options == nil {
		cfg.Options = &config.Options{}
	}
	if cfg.Options.TUI == nil {
		cfg.Options.TUI = &config.TUIOptions{}
	}
	ws := &newUITestWorkspace{themeTestWorkspace: themeTestWorkspace{testWorkspace: testWorkspace{cfg: cfg}}}
	com := common.DefaultCommon(ws)
	return New(com, "", false)
}

func requirePanelStylesTransparent(t *testing.T, sty *styles.Styles) {
	t.Helper()
	require.Nil(t, sty.Background)
	require.Equal(t, lipgloss.NoColor{}, sty.Messages.ThinkingBox.GetBackground())
	require.Nil(t, sty.QuietMarkdown.Document.BackgroundColor)
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.ContentLine.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.ContentTruncation.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.ContentCodeLine.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.ContentCodeTruncation.GetBackground())
	require.Nil(t, sty.Tool.ContentCodeBg)
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.ContentLineNumber.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Tool.DiffTruncation.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Diff.EqualLine.Code.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Diff.DividerLine.Code.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Diff.MissingLine.Code.GetBackground())
	require.Equal(t, lipgloss.NoColor{}, sty.Diff.Filename.Code.GetBackground())
	// Intentional backgrounds stay intact.
	require.NotNil(t, sty.QuietMarkdown.Code.BackgroundColor)
	require.NotNil(t, sty.Markdown.Code.BackgroundColor)
	require.NotEqual(t, lipgloss.NoColor{}, sty.Diff.InsertLine.Code.GetBackground())
	require.NotEqual(t, lipgloss.NoColor{}, sty.Diff.DeleteLine.Code.GetBackground())
}

func chatColorsEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return uint8(ar>>8) == uint8(br>>8) &&
		uint8(ag>>8) == uint8(bg>>8) &&
		uint8(ab>>8) == uint8(bb>>8)
}

func TestNew_TransparentConfigAppliesToPanelsAndRestoresOnToggle(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	u := newTransparentTestUI(t, &config.Config{
		Options: &config.Options{
			TUI: &config.TUIOptions{
				ActiveTheme: "gruvbox-dark",
				Transparent: new(true),
			},
		},
	})
	u.width, u.height = 100, 30
	u.updateLayoutAndSize()

	require.True(t, u.isTransparent)
	require.Nil(t, u.View().BackgroundColor)
	requirePanelStylesTransparent(t, u.com.Styles)

	// Disabling transparent mode restores gruvbox-dark's opaque panel
	// backgrounds.
	_, _ = u.Update(transparencyToggledMsg{transparent: false})
	require.False(t, u.isTransparent)
	require.NotNil(t, u.View().BackgroundColor)
	require.Equal(t, "#3c3836", hexOf(u.com.Styles.Messages.ThinkingBox.GetBackground()))
	require.Equal(t, "#3c3836", hexOf(u.com.Styles.Tool.ContentLine.GetBackground()))
	require.Equal(t, "#282828", hexOf(u.com.Styles.Tool.ContentCodeBg))
	require.NotNil(t, u.com.Styles.QuietMarkdown.Document.BackgroundColor)
	require.Equal(t, "#3c3836", *u.com.Styles.QuietMarkdown.Document.BackgroundColor)
}

func TestTransparencyToggle_RestylesExistingChatItems(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)

	u := newTransparentTestUI(t, nil)

	thinkMsg := &message.Message{
		ID:   "assistant-1",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "Thinking about `inline_chip` carefully.", StartedAt: 1, FinishedAt: 3},
			message.TextContent{Text: "Answer."},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 4},
		},
	}
	bashInput, err := json.Marshal(tools.BashParams{Command: "echo hello", Description: "Say hello"})
	require.NoError(t, err)
	bashMeta, err := json.Marshal(tools.BashResponseMetadata{Output: "hello world"})
	require.NoError(t, err)
	bashCall := message.ToolCall{ID: "bash-1", Name: tools.BashToolName, Input: string(bashInput), Finished: true}
	bashRes := &message.ToolResult{ToolCallID: "bash-1", Content: "hello world", Metadata: string(bashMeta)}

	u.chat.SetSize(80, 24)
	u.chat.SetMessages(
		chat.NewAssistantMessageItem(u.com.Styles, thinkMsg),
		chat.NewBashToolMessageItem(u.com.Styles, bashCall, bashRes, false, ""),
	)

	drawChat := func() *uv.ScreenBuffer {
		scr := uv.NewScreenBuffer(80, 24)
		u.chat.Draw(&scr, image.Rect(0, 0, 80, 24))
		return &scr
	}

	// Initially opaque: panel background (#2d2c36 = tone.BBQ) is painted.
	opaquePanelBg := u.com.Styles.Messages.ThinkingBox.GetBackground()
	hasBg := func(scr *uv.ScreenBuffer, target color.Color) bool {
		for _, line := range scr.Lines {
			for _, cell := range line {
				if cell.Width > 0 && chatColorsEqual(target, cell.Style.Bg) {
					return true
				}
			}
		}
		return false
	}
	require.True(t, hasBg(drawChat(), opaquePanelBg), "opaque chat should paint thinking/tool panel backgrounds")

	// Enable transparent mode: already-rendered items must restyle immediately.
	_, _ = u.Update(transparencyToggledMsg{transparent: true})
	codeChipBg := lipgloss.Color(*u.com.Styles.QuietMarkdown.Code.BackgroundColor)
	transScr := drawChat()
	var foundCodeChip bool
	for y, line := range transScr.Lines {
		for x, cell := range line {
			if cell.Width == 0 {
				continue
			}
			if chatColorsEqual(codeChipBg, cell.Style.Bg) {
				foundCodeChip = true
				continue
			}
			require.Nil(t, cell.Style.Bg,
				fmt.Sprintf("transparent chat cell %q at (%d,%d) must have no background", cell.Content, x, y))
		}
	}
	require.True(t, foundCodeChip, "inline code chip must keep its background after toggling transparent mode on")

	// Disable transparent mode again: opaque panel backgrounds must return.
	_, _ = u.Update(transparencyToggledMsg{transparent: false})
	require.True(t, hasBg(drawChat(), opaquePanelBg), "disabling transparent mode must restore panel backgrounds")
}

func TestThemeSwitch_PreservesTransparencyAndRestoresNewTheme(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)
	isolateThemeFiles(t)

	u := newTransparentTestUI(t, &config.Config{
		Options: &config.Options{
			TUI: &config.TUIOptions{Transparent: new(true)},
		},
	})
	requirePanelStylesTransparent(t, u.com.Styles)

	// Switching themes keeps panel backgrounds transparent.
	runDialogAction(u, dialog.ActionSwitchTheme{Theme: "gruvbox-dark"})
	require.Equal(t, "#fabd2f", primaryOf(u))
	requirePanelStylesTransparent(t, u.com.Styles)

	// Previewing and reverting a theme keeps panel backgrounds transparent.
	runDialogAction(u, dialog.ActionPreviewTheme{Theme: "keanu"})
	requirePanelStylesTransparent(t, u.com.Styles)
	runDialogAction(u, dialog.ActionRevertThemePreview{})
	require.Equal(t, "#fabd2f", primaryOf(u))
	requirePanelStylesTransparent(t, u.com.Styles)

	// Turning transparency off restores gruvbox-dark's opaque backgrounds,
	// not the initial theme's.
	_, _ = u.Update(transparencyToggledMsg{transparent: false})
	require.Equal(t, "#3c3836", hexOf(u.com.Styles.Messages.ThinkingBox.GetBackground()))
	require.Equal(t, "#3c3836", hexOf(u.com.Styles.Tool.ContentLine.GetBackground()))
	require.Equal(t, "#282828", hexOf(u.com.Styles.Tool.ContentCodeBg))
}

func TestHostTheme_TransparencyAppliesToPanelsAndRestyles(t *testing.T) {
	common.InvalidateStyleCaches()
	t.Cleanup(common.InvalidateStyleCaches)
	isolateThemeFiles(t)

	m := newHostThemeTestUI(t, nil)
	open, inline := &restyleProbe{}, &restyleProbe{}
	m.dialog.OpenDialog(open)
	m.activeInline = inline

	// Host enables transparency: panels become transparent in a single
	// restyle pass.
	theme := hostTheme("#112233")
	theme.Transparent = new(true)
	deliverHostTheme(t, m, theme)
	require.True(t, m.isTransparent)
	requirePanelStylesTransparent(t, m.com.Styles)
	require.Equal(t, 1, open.refreshed)
	require.Equal(t, 1, inline.refreshed)

	// Host clears its theme: config's opaque mode and panel backgrounds return.
	deliverHostTheme(t, m, nil)
	require.False(t, m.isTransparent)
	require.NotEqual(t, lipgloss.NoColor{}, m.com.Styles.Messages.ThinkingBox.GetBackground())
	require.NotEqual(t, lipgloss.NoColor{}, m.com.Styles.Tool.ContentLine.GetBackground())
	require.NotNil(t, m.com.Styles.QuietMarkdown.Document.BackgroundColor)

	// Host enables transparency while a theme preview is open: the preview
	// updates immediately and Esc reverts to the transparent host theme.
	runDialogAction(m, dialog.ActionPreviewTheme{Theme: "keanu"})
	require.NotEqual(t, lipgloss.NoColor{}, m.com.Styles.Messages.ThinkingBox.GetBackground())
	deliverHostTheme(t, m, theme)
	require.True(t, m.isTransparent)
	requirePanelStylesTransparent(t, m.com.Styles)
	runDialogAction(m, dialog.ActionRevertThemePreview{})
	require.Equal(t, "#112233", primaryOf(m))
	requirePanelStylesTransparent(t, m.com.Styles)

	// User picks a theme in Crush: host override ends and config's opaque
	// mode returns in a single restyle pass.
	beforeInline := inline.refreshed
	runDialogAction(m, dialog.ActionSwitchTheme{Theme: "gruvbox-dark"})
	require.False(t, m.isTransparent)
	require.Equal(t, beforeInline+1, inline.refreshed)
	require.Equal(t, "#3c3836", hexOf(m.com.Styles.Messages.ThinkingBox.GetBackground()))
	require.Equal(t, "#3c3836", hexOf(m.com.Styles.Tool.ContentLine.GetBackground()))
}
