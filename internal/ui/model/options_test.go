package model

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newOptionsTestUI returns a UI that shows a chat, and a function that does
// what happens when a plugin changes the config: the store publishes another
// one, and the app tells the UI.
func newOptionsTestUI(t *testing.T) (m *UI, change func(func(*config.Options)) []tea.Msg) {
	t.Helper()
	m = newHostThemeTestUI(t, &config.Config{
		Options:   &config.Options{TUI: &config.TUIOptions{Scrollbar: config.ScrollbarDefault}},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	m.freeOSMemory = func() {}
	m.state, m.focus = uiChat, uiFocusEditor
	m.session = &session.Session{ID: "s"}
	m.width, m.height = 140, 45
	m.readOptions()
	m.updateLayoutAndSize()
	ws := m.com.Workspace.(*themeTestWorkspace)
	return m, func(fn func(*config.Options)) []tea.Msg {
		t.Helper()
		cfg, opts := *ws.cfg, *ws.cfg.Options
		tui := *opts.TUI
		cfg.Options, opts.TUI = &opts, &tui
		fn(&opts)
		ws.cfg = &cfg
		_, cmd := m.Update(pubsub.Event[proto.ConfigChanged]{Payload: proto.ConfigChanged{Plugins: true}})
		var messages []tea.Msg
		for _, msg := range runCmdSync(cmd) {
			if built, ok := msg.(hostThemeStylesMsg); ok {
				m.Update(built)
			}
			messages = append(messages, msg)
		}
		return messages
	}
}

func TestPluginChangesSimpleOptions(t *testing.T) {
	t.Parallel()
	m, change := newOptionsTestUI(t)
	require.True(t, m.mouseEnabled)
	require.True(t, m.progressBarEnabled)

	messages := change(func(o *config.Options) {
		o.TUI.Mouse, o.TUI.Transparent, o.Progress = new(false), new(true), new(false)
	})
	require.False(t, m.mouseEnabled)
	require.True(t, m.isTransparent)
	require.False(t, m.progressBarEnabled)
	require.Contains(t, messages, agentModelChangedMsg{}, "the model may be another one too")

	change(func(o *config.Options) { o.TUI.Mouse, o.TUI.Transparent, o.Progress = nil, nil, nil })
	require.True(t, m.mouseEnabled)
	require.False(t, m.isTransparent)
	require.True(t, m.progressBarEnabled)
}

func TestPluginTogglesCompactMode(t *testing.T) {
	t.Parallel()
	m, change := newOptionsTestUI(t)
	require.False(t, m.isCompact)
	require.NotZero(t, m.layout.sidebar.Dx())
	m.focus = uiFocusSidebar

	change(func(o *config.Options) { o.TUI.CompactMode = true })
	require.True(t, m.isCompact)
	require.Zero(t, m.layout.sidebar.Dx())
	require.Equal(t, uiFocusEditor, m.focus, "nothing is left to focus where the sidebar was")

	change(func(o *config.Options) { o.TUI.CompactMode = false })
	require.False(t, m.isCompact)
	require.NotZero(t, m.layout.sidebar.Dx())
	require.Empty(t, m.com.Workspace.(*themeTestWorkspace).setFields, "nothing is saved")
}

func TestPluginChangesTheme(t *testing.T) {
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	m, change := newOptionsTestUI(t)
	primary := func(theme string) string {
		t.Helper()
		s, err := styles.LoadTheme(theme)
		require.NoError(t, err)
		return hexOf(s.WorkingGradFromColor)
	}
	original := primaryOf(m)
	theme := func(name string) []tea.Msg {
		return change(func(o *config.Options) { o.TUI.ActiveTheme = name })
	}

	theme("kitt")
	require.Equal(t, primary("kitt"), primaryOf(m))
	m.applyThemeForProvider("hyper")
	require.Equal(t, primary("kitt"), primaryOf(m), "it stays when the provider changes")

	messages := theme("nope")
	require.Equal(t, primary("kitt"), primaryOf(m))
	require.Condition(t, func() bool {
		for _, msg := range messages {
			if info, ok := msg.(util.InfoMsg); ok && info.Type == util.InfoTypeError && strings.Contains(info.Msg, `unknown theme "nope"`) {
				return true
			}
		}
		return false
	}, "the user hears what is wrong: %v", messages)

	theme("")
	require.Equal(t, original, primaryOf(m))
	require.False(t, m.userThemeSelected)

	// The user picks another one in between, which the plugin undoes.
	theme("kitt")
	runDialogAction(m, dialog.ActionSwitchTheme{Theme: "rose-pine"})
	require.Equal(t, primary("rose-pine"), primaryOf(m))
	theme("kitt")
	require.Equal(t, primary("kitt"), primaryOf(m))

	// It wins over the theme of a host, as the user's does.
	host := hostTheme("#112233")
	host.Transparent = new(true)
	deliverHostTheme(t, m, host)
	require.True(t, m.isTransparent)
	change(func(o *config.Options) { o.TUI.Mouse = new(false) })
	require.Equal(t, "#112233", primaryOf(m), "a change of something else leaves the host's alone")
	require.True(t, m.isTransparent)
	theme("rose-pine")
	require.Equal(t, primary("rose-pine"), primaryOf(m))
	require.False(t, m.isTransparent)
}

func TestPluginChangesScrollbar(t *testing.T) {
	t.Parallel()
	m, change := newOptionsTestUI(t)
	width := m.chat.list.Width()
	m.chat.showScrollbar()

	change(func(o *config.Options) { o.TUI.Scrollbar = config.ScrollbarNever })
	require.Equal(t, width+1, m.chat.list.Width(), "its column is free")
	change(func(o *config.Options) { o.TUI.Scrollbar = config.ScrollbarDefault })
	require.Equal(t, width, m.chat.list.Width())
	require.False(t, m.chat.scrollbarVisible, "it shows again when the user scrolls")
}

func TestPluginChangesDiffModeOfOpenDialog(t *testing.T) {
	t.Parallel()
	m, change := newOptionsTestUI(t)
	m.openPermissionsDialog(permission.PermissionRequest{
		ID: "p", ToolName: tools.WriteToolName, Path: "/tmp",
		Params: tools.WritePermissionsParams{FilePath: "/tmp/a.txt", OldContent: "before\n", NewContent: "after\n"},
	})
	split := func() bool {
		scr := uv.NewScreenBuffer(m.width, m.height)
		m.dialog.Dialog(dialog.PermissionsID).Draw(scr, scr.Bounds())
		for line := range strings.SplitSeq(ansi.Strip(scr.Render()), "\n") {
			if strings.Contains(line, "before") && strings.Contains(line, "after") {
				return true
			}
		}
		return false
	}
	byWidth := split()
	for _, mode := range []string{config.DiffModeUnified, config.DiffModeSplit, config.DiffModeUnified} {
		change(func(o *config.Options) { o.TUI.DiffMode = mode })
		require.Equal(t, mode == config.DiffModeSplit, split(), mode)
	}
	change(func(o *config.Options) { o.TUI.DiffMode = "" })
	require.Equal(t, byWidth, split(), "the width decides again")
}

func TestPluginChangesMessages(t *testing.T) {
	t.Parallel()
	m, change := newOptionsTestUI(t)
	at := time.Date(2026, 1, 2, 15, 4, 0, 0, time.Local)
	info := chat.NewAssistantInfoItem(m.com.Styles, &message.Message{
		ID: "a", Role: message.Assistant, Model: "m",
		Parts: []message.ContentPart{message.Finish{Reason: message.FinishReasonEndTurn, Time: at.Unix()}},
	}, m.com.Config(), at)
	var picture bytes.Buffer
	require.NoError(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 40, 40))))
	call := message.ToolCall{ID: "c", Name: tools.ViewToolName, Input: `{"file_path":"a.png"}`, Finished: true}
	view := chat.NewToolMessageItem(m.com.Styles, "a", call, &message.ToolResult{
		ToolCallID: "c", Data: base64.StdEncoding.EncodeToString(picture.Bytes()), MIMEType: "image/png",
	}, false, "")
	runCmdSync(m.chat.SetMessages(view, info))

	timestamp := func(format config.TimestampFormat) string {
		change(func(o *config.Options) { o.TUI.Timestamps = format })
		return ansi.Strip(info.Render(100))
	}
	require.Contains(t, timestamp(config.TimestampFormat24Hour), "15:04")
	require.Contains(t, timestamp("12h"), "3:04 PM")
	require.NotContains(t, timestamp("off"), "3:04")

	decoded := func(messages []tea.Msg) bool {
		for _, msg := range messages {
			if _, ok := msg.(chat.ImageDecodedMsg); ok {
				return true
			}
		}
		return false
	}
	require.False(t, decoded(change(func(o *config.Options) { o.TUI.Images = new(false) })))
	require.False(t, m.imagesEnabled)
	require.Nil(t, view.(chat.ImageShower).DecodeImage())
	change(func(o *config.Options) { o.TUI.Images = nil })
	require.True(t, m.imagesEnabled)
}
