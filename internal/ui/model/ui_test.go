package model

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestCurrentModelSupportsImages(t *testing.T) {
	t.Parallel()

	t.Run("returns false when config is nil", func(t *testing.T) {
		t.Parallel()

		ui := newTestUIWithConfig(t, nil)
		require.False(t, ui.currentModelSupportsImages())
	})

	t.Run("returns false when coder agent is missing", func(t *testing.T) {
		t.Parallel()

		cfg := &config.Config{
			Providers: csync.NewMap[string, config.ProviderConfig](),
			Agents:    map[string]config.Agent{},
		}
		ui := newTestUIWithConfig(t, cfg)
		require.False(t, ui.currentModelSupportsImages())
	})

	t.Run("returns false when model is not found", func(t *testing.T) {
		t.Parallel()

		cfg := &config.Config{
			Providers: csync.NewMap[string, config.ProviderConfig](),
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}
		ui := newTestUIWithConfig(t, cfg)
		require.False(t, ui.currentModelSupportsImages())
	})

	t.Run("returns true when current model supports images", func(t *testing.T) {
		t.Parallel()

		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("test-provider", config.ProviderConfig{
			ID: "test-provider",
			Models: []catwalk.Model{
				{ID: "test-model", Capabilities: catwalk.Capabilities{Vision: true}},
			},
		})

		cfg := &config.Config{
			Models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {
					Provider: "test-provider",
					Model:    "test-model",
				},
			},
			Providers: providers,
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}

		ui := newTestUIWithConfig(t, cfg)
		require.True(t, ui.currentModelSupportsImages())
	})
}

func TestCurrentModelSupportsAudio(t *testing.T) {
	t.Parallel()

	t.Run("returns false when config is nil", func(t *testing.T) {
		t.Parallel()

		ui := newTestUIWithConfig(t, nil)
		require.False(t, ui.currentModelSupportsAudio())
	})

	t.Run("returns false when coder agent is missing", func(t *testing.T) {
		t.Parallel()

		cfg := &config.Config{
			Providers: csync.NewMap[string, config.ProviderConfig](),
			Agents:    map[string]config.Agent{},
		}
		ui := newTestUIWithConfig(t, cfg)
		require.False(t, ui.currentModelSupportsAudio())
	})

	t.Run("returns false when model is not found", func(t *testing.T) {
		t.Parallel()

		cfg := &config.Config{
			Providers: csync.NewMap[string, config.ProviderConfig](),
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}
		ui := newTestUIWithConfig(t, cfg)
		require.False(t, ui.currentModelSupportsAudio())
	})

	t.Run("returns true when current model supports audio", func(t *testing.T) {
		t.Parallel()

		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("test-provider", config.ProviderConfig{
			ID: "test-provider",
			Models: []catwalk.Model{
				{ID: "test-model", Capabilities: catwalk.Capabilities{Audio: true}},
			},
		})

		cfg := &config.Config{
			Models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {
					Provider: "test-provider",
					Model:    "test-model",
				},
			},
			Providers: providers,
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}

		ui := newTestUIWithConfig(t, cfg)
		require.True(t, ui.currentModelSupportsAudio())
	})

	t.Run("returns false when audio capability is unset", func(t *testing.T) {
		t.Parallel()

		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("test-provider", config.ProviderConfig{
			ID: "test-provider",
			Models: []catwalk.Model{
				{ID: "test-model", Capabilities: catwalk.Capabilities{Vision: true}},
			},
		})

		cfg := &config.Config{
			Models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {
					Provider: "test-provider",
					Model:    "test-model",
				},
			},
			Providers: providers,
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}

		ui := newTestUIWithConfig(t, cfg)
		require.False(t, ui.currentModelSupportsAudio())
	})
}

func TestAttachmentsLimit(t *testing.T) {
	t.Parallel()

	newCfg := func(maxAttachments int) *config.Config {
		providers := csync.NewMap[string, config.ProviderConfig]()
		providers.Set("test-provider", config.ProviderConfig{
			ID: "test-provider",
			Models: []catwalk.Model{
				{ID: "test-model", MaxAttachments: maxAttachments},
			},
		})
		return &config.Config{
			Models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {
					Provider: "test-provider",
					Model:    "test-model",
				},
			},
			Providers: providers,
			Agents: map[string]config.Agent{
				config.AgentCoder: {Model: config.SelectedModelTypeLarge},
			},
		}
	}

	t.Run("no limit when the model does not set max_attachments", func(t *testing.T) {
		t.Parallel()

		ui := newTestUIWithConfig(t, newCfg(0))
		require.Zero(t, ui.currentModelMaxAttachments())
		require.False(t, ui.attachmentsLimitReached())
	})

	t.Run("limit reached when pending attachments hit max_attachments", func(t *testing.T) {
		t.Parallel()

		ui := newTestUIWithConfig(t, newCfg(2))
		ui.attachments = attachments.New(nil, attachments.Keymap{})
		require.False(t, ui.attachmentsLimitReached())

		ui.attachments.Update(message.Attachment{FileName: "a.png"})
		require.False(t, ui.attachmentsLimitReached())

		ui.attachments.Update(message.Attachment{FileName: "b.png"})
		require.True(t, ui.attachmentsLimitReached())
	})
}

func TestCompletionPopupFollowsTheCursorWord(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T, value string, start int) (*UI, image.Point) {
		t.Helper()
		u := newFrameTestUI(t)
		// Typing @ reads the completion limits from the TUI options.
		u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}}
		u.focus = uiFocusEditor
		u.completions = completions.New(u.com.Styles.Completions.Normal, u.com.Styles.Completions.Focused, u.com.Styles.Completions.Match)
		u.completions.SetItems([]completions.FileCompletionValue{{Path: "candidate.go"}}, nil)
		u.textarea.SetValue(value)
		u.textarea.MoveToEnd()
		u.completionsOpen, u.completionsStartIndex = true, start
		u.completionsPositionStart = image.Pt(5, 15)
		frame, area := ansi.Strip(u.View().Content), u.textareaArea()
		for y, line := range strings.Split(frame, "\n") {
			if before, _, ok := strings.Cut(line, value); ok && y >= area.Min.Y && y < area.Max.Y {
				return u, image.Pt(ansi.StringWidth(before), y)
			}
		}
		t.Fatalf("Prompt %q not painted", value)
		return nil, image.Point{}
	}
	click := func(u *UI, x, y int) {
		u.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		u.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	}

	u, text := open(t, "a @cand", 2)
	click(u, text.X+5, text.Y)
	require.True(t, u.completionsOpen, "the cursor stays in the @word")
	require.Equal(t, "cand", u.completionsQuery)
	click(u, text.X, text.Y)
	require.False(t, u.completionsOpen, "leaving the @word ends the completion")
	require.Equal(t, "a @cand", u.textarea.Value())

	u, _ = open(t, "a @cand", 2)
	click(u, u.layout.main.Min.X+1, u.layout.main.Min.Y+1)
	require.False(t, u.completionsOpen, "a click outside the editor ends the completion")

	u, text = open(t, "see @ba and more", 4)
	u.Update(tea.MouseClickMsg{X: text.X + 6, Y: text.Y, Button: tea.MouseLeft})
	require.True(t, u.completionsOpen, "the press lands inside the @word")
	u.Update(tea.MouseMotionMsg{X: text.X + 16, Y: text.Y, Button: tea.MouseLeft})
	u.Update(tea.MouseReleaseMsg{X: text.X + 16, Y: text.Y, Button: tea.MouseLeft})
	require.False(t, u.completionsOpen, "dragging out of the @word ends the completion")

	for _, value := range []string{"see @ba and more", "first line\nsee @ba and more"} {
		start := strings.Index(value, "@")
		u, _ = open(t, "see @ba and more", 4)
		u.textarea.SetValue(value)
		u.completionsStartIndex = start
		u.setTextareaCursorOffset(start + len("@b"))
		require.True(t, u.insertCompletionText("candidate.go"))
		want := strings.Replace(value, "@ba", "candidate.go", 1)
		require.Equal(t, want, u.textarea.Value(), "accepting replaces only the @word")
		require.Equal(t, start+len("candidate.go "), u.textareaCursorOffset(), "the cursor follows the inserted text")
	}

	u, _ = open(t, "a b", 0)
	u.closeCompletions()
	u.textarea.SetCursorColumn(2)
	u.Update(tea.KeyPressMsg{Code: '@', Text: "@"})
	require.True(t, u.completionsOpen, "an @ typed after a space mid-prompt opens completions")
	require.Equal(t, 2, u.completionsStartIndex)
}

func TestMouseMode(t *testing.T) {
	t.Parallel()

	t.Run("returns no mouse mode when disabled", func(t *testing.T) {
		t.Parallel()

		require.Equal(t, tea.MouseModeNone, mouseMode(false, false))
		require.Equal(t, tea.MouseModeNone, mouseMode(false, true))
	})

	t.Run("returns cell motion when enabled and no inline editor is active", func(t *testing.T) {
		t.Parallel()

		require.Equal(t, tea.MouseModeCellMotion, mouseMode(true, false))
	})

	t.Run("returns all motion when enabled and an inline editor is active", func(t *testing.T) {
		t.Parallel()

		require.Equal(t, tea.MouseModeAllMotion, mouseMode(true, true))
	})
}

func newTestUIWithConfig(t *testing.T, cfg *config.Config) *UI {
	t.Helper()

	return &UI{
		com: &common.Common{
			Workspace: &testWorkspace{cfg: cfg},
		},
	}
}

// testWorkspace is a minimal [workspace.Workspace] stub for unit tests.
type testWorkspace struct {
	workspace.Workspace
	cfg               *config.Config
	setMainCalledWith string
	updateCalls       int
	agentReady        bool
	agentBusy         bool
	runPrompts        []string
	permMode          permission.PermissionMode
	runHidden         []bool
	compactCalls      []bool

	// Calls the checkpoint handoff drives, recorded so the tests can assert
	// which workspace method each answer reaches.
	previewCalls []string
	confirmCalls []string
	discardCalls []string
}

func (w *testWorkspace) Config() *config.Config {
	return w.cfg
}

func (w *testWorkspace) WorkingDir() string {
	return "/tmp/crush-test"
}

func (w *testWorkspace) AgentSetMain(agentID string) error {
	w.setMainCalledWith = agentID
	return nil
}

func (w *testWorkspace) UpdateAgentModel(context.Context) error {
	w.updateCalls++
	return nil
}

func (w *testWorkspace) PermissionMode() permission.PermissionMode {
	return w.permMode
}

func (w *testWorkspace) PermissionSetMode(mode permission.PermissionMode) {
	w.permMode = mode
}

func (w *testWorkspace) AgentIsReady() bool {
	return w.agentReady
}

func (w *testWorkspace) AgentIsBusy() bool {
	return w.agentBusy
}

func (w *testWorkspace) AgentReadyErr() error {
	if !w.agentReady {
		return workspace.ErrAgentNotInitialized
	}
	return nil
}

func (w *testWorkspace) AgentRun(ctx context.Context, _ string, prompt string, _ ...message.Attachment) error {
	w.runPrompts = append(w.runPrompts, prompt)
	w.runHidden = append(w.runHidden, message.HiddenUserMessage(ctx))
	return nil
}

func (w *testWorkspace) SetCompactMode(scope config.Scope, compact bool) error {
	w.compactCalls = append(w.compactCalls, compact)
	return nil
}

func (w *testWorkspace) SetSessionModel(context.Context, string, config.SelectedModel) error {
	return nil
}

func (w *testWorkspace) UpdatePreferredModel(_ config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error {
	w.cfg.Models[modelType] = model
	return nil
}

func TestModelSettingsChangeWhileAgentBusy(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.cfg.Agents = map[string]config.Agent{config.AgentCoder: {Model: config.SelectedModelTypeLarge}}
	ws.cfg.Models = map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: {Provider: "openai", Model: "gpt", ReasoningEffort: "low"},
	}
	ws.agentBusy = true
	u.agentBusyCache.set(true)

	require.NotNil(t, u.updateCoderModel(func(model *config.SelectedModel) string {
		model.ReasoningEffort = "high"
		return "Reasoning effort set to high"
	}))
	require.Equal(t, "high", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"the effort is saved for the next message instead of being refused")
	require.Equal(t, " (applies to your next message)", u.nextMessageNote())
}

func TestDefaultKeyMapHasShiftTab(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	require.Equal(t, []string{"shift+tab"}, km.ShiftTab.Keys())
}

func TestToggleInputMode(t *testing.T) {
	t.Parallel()
	ui, ws := newPlanUI(t, "sess-1")
	ui.mode = uiInputModeCode
	// The Shift+Tab cycle: code -> plan -> YOLO -> code. Only the input-mode
	// changes switch agents, which is what the update count tracks.
	for _, want := range []struct {
		mode    uiInputMode
		perm    permission.PermissionMode
		updates int
	}{
		{uiInputModePlan, permission.PermissionModeNormal, 1},
		{uiInputModeCode, permission.PermissionModeYolo, 2},
		{uiInputModeCode, permission.PermissionModeNormal, 2},
		{uiInputModePlan, permission.PermissionModeNormal, 3},
	} {
		applyModeSwitchMsg(ui, ui.toggleInputMode())
		require.Equal(t, want.mode, ui.mode)
		require.Equal(t, want.perm, ws.permMode)
		require.Equal(t, want.updates, ws.updateCalls)
	}
}

func newPlanUI(t *testing.T, sessionID string) (*UI, *testWorkspace) {
	t.Helper()
	sty := styles.CharmtonePantera()
	cfg := &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}
	ws := &testWorkspace{cfg: cfg}
	var sess *session.Session
	if sessionID != "" {
		s := session.Session{ID: sessionID}
		sess = &s
	}
	com := &common.Common{
		Workspace: ws,
		Styles:    &sty,
	}
	u := &UI{
		com:      com,
		mode:     uiInputModePlan,
		textarea: textarea.New(),
		dialog:   dialog.NewOverlay(),
		session:  sess,
		chat:     NewChat(com, config.ScrollbarDefault),
	}
	u.status = NewStatus(com, u)
	return u, ws
}

// seedYolo puts the workspace and the UI's memoized permission mode in the
// same state the running UI keeps them in: every write goes through
// setPermissionMode, so the cache never trails the workspace.
func seedYolo(u *UI, ws *testWorkspace, on bool) {
	mode := permission.PermissionModeNormal
	if on {
		mode = permission.PermissionModeYolo
	}
	ws.PermissionSetMode(mode)
	u.permModeCache.set(mode)
}

// applyModeSwitchMsg runs a setInputMode command to completion the way the
// real event loop does: execute the async switch, then feed the resulting
// modeSwitchedMsg through the finalizer. Returns the finalizer's cmds so
// tests can execute them when they care about the queued work.
func applyModeSwitchMsg(u *UI, cmd tea.Cmd) []tea.Cmd {
	t := cmd()
	switched, ok := t.(modeSwitchedMsg)
	if !ok {
		return nil
	}
	u.modeSwitching = false
	return u.applyModeSwitch(switched)
}

func isPlanHandoffInline(u *UI) bool {
	_, ok := u.activeInline.(*dialog.PlanHandoffInline)
	return ok
}

func TestHandlePlanHandoff_MarkerOpensInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan.\n<!-- CRUSH_PLAN_READY -->",
	})
	require.True(t, isPlanHandoffInline(u))
}

func TestWheelScrollsPaneUnderPointer(t *testing.T) {
	t.Parallel()
	for _, focus := range []uiFocusState{uiFocusMain, uiFocusEditor, uiFocusSidebar} {
		t.Run(fmt.Sprint(focus), func(t *testing.T) {
			t.Parallel()
			u := newSidebarScrollTestUI(t)
			u.focus = focus
			u.chat.ScrollToTop()
			before := u.View().Content
			require.Greater(t, u.sidebarMaxOffsetVal, 3)

			u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{
				X: u.layout.sidebar.Min.X, Y: u.layout.sidebar.Min.Y + 1,
			}, DeltaY: 3})
			require.Equal(t, 3, u.sidebarOffset)
			require.Zero(t, u.chat.Offset())
			require.Equal(t, focus, u.focus, "hover scrolling must not steal keyboard focus")
			require.NotEqual(t, before, u.View().Content)

			u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{
				X: u.layout.main.Min.X, Y: u.layout.main.Min.Y + 1,
			}, DeltaY: 2})
			require.Equal(t, 2, u.chat.Offset())
			require.Equal(t, 3, u.sidebarOffset)
			require.Equal(t, focus, u.focus)
		})
	}
}

func TestWheelOverShortSidebarScrollsChat(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "session", Title: "Short sidebar"}
	u.height = 30
	u.updateLayoutAndSize()
	u.chat.ScrollToTop()
	require.False(t, u.sidebarScrollable)

	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{
		X: u.layout.sidebar.Min.X, Y: u.layout.sidebar.Min.Y + 1,
	}, DeltaY: 2})
	require.Equal(t, 2, u.chat.Offset())
	require.Zero(t, u.sidebarOffset)
}

func TestToggleSidebarKeyBinding(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	ws := &testWorkspace{cfg: &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}
	com := &common.Common{Workspace: ws, Styles: &sty}
	keyMap := DefaultKeyMap()
	att := attachments.New(nil, attachments.Keymap{
		DeleteMode: keyMap.Editor.AttachmentDeleteMode,
		DeleteAll:  keyMap.Editor.DeleteAllAttachments,
		Escape:     keyMap.Editor.Escape,
	})
	u := &UI{
		com:         com,
		keyMap:      keyMap,
		state:       uiChat,
		focus:       uiFocusSidebar,
		session:     &session.Session{ID: "sess-1"},
		chat:        NewChat(com, config.ScrollbarDefault),
		textarea:    textarea.New(),
		dialog:      dialog.NewOverlay(),
		attachments: att,
		width:       172,
		height:      45,
	}
	u.status = NewStatus(com, u)

	// Ctrl+b hides the sidebar and moves focus off it, persisting compact
	// mode.
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	require.True(t, u.forceCompactMode)
	require.True(t, u.isCompact)
	require.Equal(t, uiFocusEditor, u.focus)
	require.Equal(t, []bool{true}, ws.compactCalls)

	// Ctrl+b again shows the sidebar.
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	require.False(t, u.forceCompactMode)
	require.False(t, u.isCompact)
	require.Equal(t, []bool{true, false}, ws.compactCalls)

	// The binding is advertised in the help bar while the sidebar is
	// available.
	var shortHelp []string
	for _, b := range u.ShortHelp() {
		shortHelp = append(shortHelp, b.Help().Desc)
	}
	require.Contains(t, shortHelp, "toggle sidebar")

	var fullHelp []string
	for _, row := range u.FullHelp() {
		for _, b := range row {
			fullHelp = append(fullHelp, b.Help().Desc)
		}
	}
	require.Contains(t, fullHelp, "toggle sidebar")
}

func TestInitializeHelpListsQuitOnce(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.keyMap = DefaultKeyMap()
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.state = uiInitialize

	quits := func(binds []key.Binding) int {
		n := 0
		for _, b := range binds {
			if b.Help().Desc == "quit" {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, quits(u.ShortHelp()))
	require.Equal(t, 1, quits(slices.Concat(u.FullHelp()...)))
}

func TestHandlePlanHandoff_NoMarkerNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan without marker.",
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_MarkerInProseNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	// The marker mentioned mid-sentence must not trigger a handoff; it
	// only counts when emitted on a line by itself.
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "I will end with <!-- CRUSH_PLAN_READY --> once the plan is done.",
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_MarkerOwnLineWithTrailingText(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	// Marker on its own line still triggers even with trailing notes.
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan.\n<!-- CRUSH_PLAN_READY -->\nLet me know if anything is off.",
	})
	require.True(t, isPlanHandoffInline(u))
}

func TestHandlePlanHandoff_ErrorRunNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
		Error:     "something went wrong",
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_CancelledRunNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
		Cancelled: true,
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_SessionMismatchNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-OTHER",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_CodeModeNoInline(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	})
	require.Nil(t, u.activeInline)
}

func TestHandlePlanHandoff_DuplicateGuard(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	rc := notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	}
	u.handlePlanHandoff(rc)
	require.True(t, isPlanHandoffInline(u))
	first := u.activeInline
	u.handlePlanHandoff(rc) // guard: must not replace the existing inline
	require.Same(t, first, u.activeInline)
}

func TestHandlePlanHandoff_RequestChangesSendsFeedbackInPlanMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan.\n<!-- CRUSH_PLAN_READY -->",
	})

	inline, ok := u.activeInline.(*dialog.PlanHandoffInline)
	require.True(t, ok)
	require.NotNil(t, inline.OnRequestChanges)
	require.NotNil(t, inline.OnConfirm)

	cmd := inline.OnRequestChanges("Revise the scope")
	require.NotNil(t, cmd)
	require.Equal(t, uiInputModePlan, u.mode)

	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	for _, nested := range batch {
		if nested != nil {
			nested()
		}
	}
	require.Equal(t, []string{"Revise the scope"}, ws.runPrompts)
	require.Equal(t, uiInputModePlan, u.mode)
}

func TestPlanHandoffBlurPreservesAndRestoresInline(t *testing.T) {
	t.Parallel()

	u, _ := newPlanUI(t, "sess-1")
	u.keyMap = DefaultKeyMap()
	u.state = uiChat
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan.\n<!-- CRUSH_PLAN_READY -->",
	})
	inline := u.activeInline

	done, collapseCmd := inline.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, done)
	require.NotNil(t, collapseCmd)
	u.Update(collapseCmd())

	require.Same(t, inline, u.activeInline)
	require.Equal(t, uiFocusMain, u.focus)
	blurredHelp := u.ShortHelp()
	require.Equal(t, "focus editor", blurredHelp[0].Help().Desc)
	for _, binding := range blurredHelp {
		require.NotEqual(t, "confirm", binding.Help().Desc)
	}

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Same(t, inline, u.activeInline)
	require.Equal(t, uiFocusEditor, u.focus)
	require.Equal(t, "confirm", u.ShortHelp()[1].Help().Desc)
}

func TestPlanHandoffCollapsedClickRestoresFocus(t *testing.T) {
	t.Parallel()

	u, _ := newPlanUI(t, "sess-1")
	u.state = uiChat
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "Here is the plan.\n<!-- CRUSH_PLAN_READY -->",
	})
	u.focusActiveInline(uiFocusMain)
	u.layout.editor = image.Rect(0, 5, 80, 7)

	u.handleClickFocus(tea.MouseClickMsg{X: 1, Y: 5})

	require.True(t, isPlanHandoffInline(u))
	require.Equal(t, uiFocusEditor, u.focus)
}

func TestPlanHandoffRequestChangesAllowsChatTextSelection(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{cfg: &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}
	u.dialog = dialog.NewOverlay()
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.layout.main = image.Rect(0, 0, 60, 10)
	u.chat.SetSize(u.layout.main.Dx(), u.layout.main.Dy())
	u.chat.SetMessages(chat.NewAssistantMessageItem(u.com.Styles, &message.Message{
		ID:   "plan",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "Selectable plan text"},
		},
	}))

	inline := dialog.NewPlanHandoffInline(u.com)
	inline.SetFocused(true)
	inline.HandleKey(tea.KeyPressMsg{Code: 'n', Text: "n"})
	u.activeInline = inline
	u.focus = uiFocusEditor

	startY := -1
	for y := 0; y < u.layout.main.Dy(); y++ {
		if handled, _ := u.chat.HandleMouseDown(4, y); handled {
			startY = y
			break
		}
	}
	require.NotEqual(t, -1, startY, "expected selectable plan content in the chat viewport")

	u.Update(tea.MouseMotionMsg{X: 18, Y: startY})

	require.True(t, u.chat.HasHighlight(),
		"request changes must not suppress chat selection dragging")
}

func TestPlanHandoffRequestChangesRoutesEditorTextSelection(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	inline := dialog.NewPlanHandoffInline(u.com)
	inline.SetFocused(true)
	inline.HandleKey(tea.KeyPressMsg{Code: 'n', Text: "n"})
	inline.HandlePaste(tea.PasteMsg{Content: "copy me"})
	u.activeInline = inline
	u.layout.editor = image.Rect(0, 10, 80, 10+inline.Height(80))
	scr := uv.NewScreenBuffer(80, u.layout.editor.Max.Y)
	inline.Draw(scr, u.layout.editor)

	u.Update(tea.MouseClickMsg{X: 4, Y: 12, Button: tea.MouseLeft})
	u.Update(tea.MouseMotionMsg{X: 8, Y: 12})
	_, cmd := u.Update(tea.MouseReleaseMsg{X: 8, Y: 12})

	require.Equal(t, "copy", inline.SelectedText())
	require.NotNil(t, cmd)
}

func TestSetInputMode_SwitchesToCode(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	ws := &testWorkspace{cfg: cfg}
	u := &UI{
		com:      &common.Common{Workspace: ws},
		mode:     uiInputModePlan,
		textarea: textarea.New(),
	}
	applyModeSwitchMsg(u, u.setInputMode(uiInputModeCode))
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
}

func TestSetInputMode_SwitchesToPlan(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	ws := &testWorkspace{cfg: cfg}
	u := &UI{
		com:      &common.Common{Workspace: ws},
		mode:     uiInputModeCode,
		textarea: textarea.New(),
	}
	applyModeSwitchMsg(u, u.setInputMode(uiInputModePlan))
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, config.AgentPlan, ws.setMainCalledWith)
}

func TestToggleInputMode_BlockedWhileAgentBusy(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	ws.agentBusy = true
	// isAgentBusy reads the memoized cache, so seed it with the same value
	// the workspace stub reports.
	u.agentBusyCache.set(true)

	msg := u.toggleInputMode()()
	require.Equal(t, uiInputModePlan, u.mode, "mode must not change while the agent is busy")
	require.Empty(t, ws.setMainCalledWith)
	info, ok := msg.(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
}

func TestSetInputMode_TracksModeSwitching(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")

	cmd := u.setInputMode(uiInputModeCode)
	require.True(t, u.modeSwitching, "flag must be set until the async model update completes")

	msg, ok := cmd().(modeSwitchedMsg)
	require.True(t, ok)
	require.NoError(t, msg.err)
	require.Equal(t, uiInputModeCode, msg.mode)
	require.Equal(t, permission.PermissionModeNormal, msg.perm)
}

func TestHandlePlanHandoff_SetsPendingPlan(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	})
	require.Equal(t, "sess-1", u.planReadySessionID)
}

func TestHandlePlanHandoff_DismissKeepsPendingAndReopens(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	})
	require.True(t, isPlanHandoffInline(u))

	// "Keep editing" dismisses the inline prompt but keeps the plan pending.
	u.activeInline = nil
	require.Equal(t, "sess-1", u.planReadySessionID)

	// Enter on an empty editor reopens the prompt via openPlanHandoff.
	u.openPlanHandoff()
	require.True(t, isPlanHandoffInline(u))
}

func TestPlanHandoffConfirm_ClearsPendingAndSwitchesMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	u.handlePlanHandoff(notify.RunComplete{
		SessionID: "sess-1",
		Text:      "plan\n<!-- CRUSH_PLAN_READY -->",
	})
	inline, ok := u.activeInline.(*dialog.PlanHandoffInline)
	require.True(t, ok)

	cmd := inline.OnConfirm(false)
	require.NotNil(t, cmd)
	// The switch is async: the mode only changes once the backend settles.
	require.Equal(t, uiInputModePlan, u.mode)
	cmds := applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
	require.Empty(t, u.planReadySessionID)

	// The confirmed plan continues with a hidden implement prompt.
	for _, c := range cmds {
		if c == nil {
			continue
		}
		if batch, ok := c().(tea.BatchMsg); ok {
			for _, nested := range batch {
				if nested != nil {
					nested()
				}
			}
		}
	}
	require.Equal(t, []string{"Implement the plan."}, ws.runPrompts)
	require.Equal(t, []bool{true}, ws.runHidden)
}

func TestSendMessage_ClearsPendingPlan(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	u.setPlanReadyPending("sess-1")

	cmd := u.sendMessage("a new prompt that supersedes the plan")
	require.NotNil(t, cmd)
	require.Empty(t, u.planReadySessionID)
}

func TestResetPlanModeState(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPlanReadyPending("sess-1")
	u.openPlanHandoff()
	require.True(t, isPlanHandoffInline(u))

	cmd := u.resetPlanModeState()
	require.NotNil(t, cmd)
	applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
	require.Empty(t, u.planReadySessionID)
	require.Nil(t, u.activeInline)
}

func TestResetPlanModeState_NoopInCodeMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode

	cmd := u.resetPlanModeState()
	require.Nil(t, cmd)
	require.Equal(t, uiInputModeCode, u.mode)
	require.Empty(t, ws.setMainCalledWith)
}

// TestResetPlanModeState_DefaultPlan pins options.default_mode plan: a new
// or switched session falls back to plan mode rather than code.
func TestResetPlanModeState_DefaultPlan(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.cfg.Options = &config.Options{DefaultMode: config.DefaultModePlan}

	require.Nil(t, u.resetPlanModeState(), "already in the default mode")
	require.Empty(t, ws.setMainCalledWith)

	u.mode = uiInputModeCode
	cmd := u.resetPlanModeState()
	require.NotNil(t, cmd)
	applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, config.AgentPlan, ws.setMainCalledWith)
}

// probeMainAgent applies a busy probe result reporting agent as the
// workspace's main agent, which is how another client's switch arrives.
func probeMainAgent(u *UI, agent string) []tea.Cmd {
	return u.applyBusyState(busyStateMsg{
		gen:   u.busyFetchGen,
		ready: true,
		model: workspace.AgentModel{Agent: agent},
	})
}

// Every client of a server workspace shares its main agent, so a switch to
// or from plan mode in one client must show in the others, or they would
// run the plan agent while claiming code mode (and the other way round).
func TestBusyProbeFollowsMainAgent(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	u.textarea.SetWidth(40)
	u.textarea.Focus()

	require.Empty(t, probeMainAgent(u, config.AgentPlan), "following must not switch the agent")
	require.Equal(t, uiInputModePlan, u.mode)
	require.Contains(t, u.textarea.View(), "⏸")
	require.Nil(t, u.activeInline, "following must not open the plan handoff")

	require.Empty(t, probeMainAgent(u, config.AgentCoder), "following must not switch the agent")
	require.Equal(t, uiInputModeCode, u.mode)
	require.NotContains(t, u.textarea.View(), "⏸")

	// A server too old to report the agent leaves the mode alone.
	u.mode = uiInputModePlan
	probeMainAgent(u, "")
	require.Equal(t, uiInputModePlan, u.mode)
	require.Empty(t, ws.setMainCalledWith)
}

// This client's own switch owns the mode until it lands, and a probe that
// read the agent before it landed must not switch the mode back.
func TestBusyProbeDoesNotOverrideLocalModeSwitch(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	stale := busyStateMsg{
		gen:   u.busyFetchGen,
		ready: true,
		model: workspace.AgentModel{Agent: config.AgentCoder},
	}

	cmd := u.setInputMode(uiInputModePlan)
	probeMainAgent(u, config.AgentPlan)
	require.Equal(t, uiInputModeCode, u.mode, "the switch in flight owns the mode")

	applyModeSwitchMsg(u, cmd)
	require.Equal(t, uiInputModePlan, u.mode)
	require.Equal(t, config.AgentPlan, ws.setMainCalledWith)

	u.applyBusyState(stale)
	require.Equal(t, uiInputModePlan, u.mode, "a probe from before the switch must not undo it")
}

// Leaving a session ends plan mode this client turned on, but not plan mode
// it only follows: the agent is shared, so switching it back would end
// planning in the client that turned it on.
func TestResetPlanModeState_KeepsFollowedPlanMode(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.mode = uiInputModeCode
	probeMainAgent(u, config.AgentPlan)
	u.setPlanReadyPending("sess-1")

	require.Nil(t, u.resetPlanModeState())
	require.Equal(t, uiInputModePlan, u.mode)
	require.Empty(t, ws.setMainCalledWith)
	require.Empty(t, u.planReadySessionID, "the session's pending plan is still dropped")
}

func TestPlanHandoffExplicitPermissionMode(t *testing.T) {
	t.Parallel()
	for _, yolo := range []bool{false, true} {
		u, ws := newPlanUI(t, "sess-1")
		seedYolo(u, ws, !yolo)
		u.openPlanHandoff()
		inline := u.activeInline.(*dialog.PlanHandoffInline)
		cmd := inline.OnConfirm(yolo)
		require.Equal(t, yolo, ws.permMode != permission.PermissionModeNormal)
		require.Empty(t, ws.runPrompts, "wait for the coder model to finish switching")
		switched := cmd().(modeSwitchedMsg)
		require.NoError(t, switched.err)
		require.Equal(t, "sess-1", switched.continueSessionID)
	}
}

func TestPlanPromptIgnoresYOLO(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	u.textarea.SetWidth(40)
	u.textarea.Focus()
	u.setEditorPrompt(permission.PermissionModeYolo)
	require.Contains(t, u.textarea.View(), "⏸")
	require.NotContains(t, u.textarea.View(), " ! ")
}

func TestGeneratedPlanContinuationIsHidden(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	ws.agentReady = true
	for _, hidden := range []bool{true, false} {
		batch := u.sendMessageInternal("Implement the plan.", hidden)().(tea.BatchMsg)
		for _, cmd := range batch {
			if cmd != nil {
				cmd()
			}
		}
	}
	require.Equal(t, []bool{true, false}, ws.runHidden)
	require.Equal(t, []string{"Implement the plan.", "Implement the plan."}, ws.runPrompts)
}

// A permissive mode picked outside the cycle (Ctrl+Y, or sysadmin from the
// palette) closes the ring back to code; sysadmin is never a stop.
func TestToggleInputModeCycleCompletesFromExplicitMode(t *testing.T) {
	t.Parallel()
	for _, start := range []permission.PermissionMode{permission.PermissionModeYolo, permission.PermissionModeSysadmin} {
		u, ws := newPlanUI(t, "sess-1")
		u.mode = uiInputModeCode
		u.setPermissionMode(start)

		for _, want := range []struct {
			mode uiInputMode
			perm permission.PermissionMode
		}{
			{uiInputModeCode, permission.PermissionModeNormal},
			{uiInputModePlan, permission.PermissionModeNormal},
			{uiInputModeCode, permission.PermissionModeYolo},
		} {
			applyModeSwitchMsg(u, u.toggleInputMode())
			require.Equal(t, want.mode, u.mode)
			require.Equal(t, want.perm, ws.permMode)
		}
	}
}

// Leaving plan mode pulls the user into YOLO coding, but a session already
// on the sysadmin rung keeps it rather than being knocked down to YOLO.
func TestToggleInputModeKeepsSysadminLeavingPlan(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	u.setPermissionMode(permission.PermissionModeSysadmin)

	applyModeSwitchMsg(u, u.toggleInputMode())
	require.Equal(t, uiInputModeCode, u.mode)
	require.Equal(t, permission.PermissionModeSysadmin, ws.permMode)
}

func TestSwitchPlanToYolo(t *testing.T) {
	t.Parallel()
	for _, carriedYolo := range []bool{false, true} {
		u, ws := newPlanUI(t, "sess-1")
		seedYolo(u, ws, carriedYolo)

		applyModeSwitchMsg(u, u.switchPlanToYolo())
		require.Equal(t, uiInputModeCode, u.mode, "activating YOLO leaves plan mode")
		require.Equal(t, permission.PermissionModeYolo, ws.permMode, "YOLO ends up enabled regardless of the carried state")
		require.Equal(t, config.AgentCoder, ws.setMainCalledWith)
	}
}

func TestStatusModeBadge(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	s := &Status{com: u.com}
	for _, tc := range []struct {
		name  string
		mode  uiInputMode
		perm  permission.PermissionMode
		badge string
	}{
		{"code", uiInputModeCode, permission.PermissionModeNormal, ""},
		{"yolo", uiInputModeCode, permission.PermissionModeYolo, "YOLO"},
		{"sysadmin", uiInputModeCode, permission.PermissionModeSysadmin, "SYSADMIN"},
		{"plan wins", uiInputModePlan, permission.PermissionModeSysadmin, "PLAN"},
	} {
		s.SetMode(tc.mode, tc.perm)
		require.Equal(t, tc.badge, strings.TrimSpace(ansi.Strip(s.modeBadge())), tc.name)
	}

	// Where the badge opens the mode menu it shows in normal mode too, led
	// by a caret that points down, or up at the menu while it is open.
	s.SetMode(uiInputModeCode, permission.PermissionModeNormal)
	s.SetModeMenu(true, false)
	require.Equal(t, "▼ NORMAL", strings.TrimSpace(ansi.Strip(s.modeBadge())))
	s.SetMode(uiInputModeCode, permission.PermissionModeYolo)
	s.SetModeMenu(true, true)
	require.Equal(t, "▲ YOLO", strings.TrimSpace(ansi.Strip(s.modeBadge())))
}

// The mode badge is clickable only where it opens the menu, and a message
// covering it takes that away unless it is a mode banner, whose badge opens
// the menu in its place.
func TestStatusModeBadgeArea(t *testing.T) {
	t.Parallel()
	u, _ := newPlanUI(t, "sess-1")
	s := NewStatus(u.com, u)
	s.SetMode(uiInputModeCode, permission.PermissionModeYolo)
	area := image.Rect(0, 20, 100, 22)
	scr := uv.NewScreenBuffer(100, 22)

	s.Draw(scr, area)
	require.False(t, s.ModeBadgeContains(1, 20), "the badge opens nothing here")

	s.SetModeMenu(true, false)
	s.Draw(scr, area)
	width := ansi.StringWidth(s.modeBadge())
	require.True(t, s.ModeBadgeContains(1, 20))
	require.True(t, s.ModeBadgeContains(width, 20))
	require.False(t, s.ModeBadgeContains(width+1, 20))
	require.False(t, s.ModeBadgeContains(1, 21))

	s.Show(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg})
	s.Draw(scr, area)
	require.True(t, s.ModeBadgeContains(1, 20), "a mode banner leads with the badge")

	s.Show(util.InfoMsg{Type: util.InfoTypeError, Msg: "boom"})
	s.Draw(scr, area)
	require.False(t, s.ModeBadgeContains(1, 20), "an error covers the badge")
}

// A tall inline editor on a short terminal must leave the chat a few rows
// unless it fits whole, and never push the chat pane past the editor.
func TestGenerateLayout_InlineEditorLeavesChatRows(t *testing.T) {
	t.Parallel()

	for _, size := range []struct{ w, h int }{{120, 20}, {60, 12}, {80, 12}, {40, 6}} {
		u := newTestUI()
		u.attachments = attachments.New(nil, attachments.Keymap{})
		u.width, u.height = size.w, size.h
		form := dialog.NewQuestionForm(u.com.Styles, question.Request{ID: "b", Questions: []question.Question{
			{ID: "q1", Type: question.TypeFreeText, Text: "First?"},
			{ID: "q2", Type: question.TypeFreeText, Text: "Second?"},
			{ID: "q3", Type: question.TypeYesNo, Text: "Third?"},
			{ID: "q4", Type: question.TypeYesNo, Text: "Fourth?"},
		}})
		form.SetFocused(true)
		u.activeInline = form
		u.updateLayoutAndSize()

		l := u.layout
		require.LessOrEqualf(t, l.main.Min.Y, l.main.Max.Y, "%dx%d: chat pane inverted: %v", size.w, size.h, l.main)
		require.LessOrEqualf(t, l.main.Max.Y, l.editor.Min.Y, "%dx%d: chat overlaps editor", size.w, size.h)
		require.LessOrEqualf(t, l.editor.Max.Y, l.status.Min.Y+1, "%dx%d: editor runs into help", size.w, size.h)
		if size.h >= 12 && l.editor.Dy() < form.Height(u.editorContentWidth()) {
			require.GreaterOrEqualf(t, l.main.Dy(), 2, "%dx%d: chat lost its rows", size.w, size.h)
		}
	}
}

// An inline editor that fits keeps its full height; the chat only gets
// rows back from an editor that has to scroll anyway.
func TestGenerateLayout_InlineEditorThatFitsKeepsItsHeight(t *testing.T) {
	t.Parallel()

	choices := make([]question.Choice, 0, 3)
	for i := range 3 {
		id := strconv.Itoa(i)
		choices = append(choices, question.Choice{ID: "c" + id, Label: "Option " + id, Description: "About option " + id})
	}
	for _, size := range []struct{ w, h int }{{120, 40}, {100, 30}, {80, 24}} {
		u := newTestUI()
		u.attachments = attachments.New(nil, attachments.Keymap{})
		u.width, u.height = size.w, size.h
		u.isCompact = size.w < compactModeWidthBreakpoint || size.h < compactModeHeightBreakpoint
		form := dialog.NewQuestionForm(u.com.Styles, question.Request{ID: "b", Questions: []question.Question{
			{ID: "q1", Type: question.TypeSingleChoice, Text: "Which one?", Description: "Pick one.", Choices: choices},
		}})
		form.SetFocused(true)
		u.activeInline = form
		u.updateLayoutAndSize()

		want := form.Height(u.editorContentWidth())
		require.Equalf(t, want, u.layout.editor.Dy(), "%dx%d: editor lost rows it fits in", size.w, size.h)
		require.LessOrEqualf(t, u.layout.main.Min.Y, u.layout.main.Max.Y, "%dx%d: chat pane inverted", size.w, size.h)
	}
}

// The inline editor's cursor is placed from the editor's corner, which the
// session sidebar shifts right, and is hidden rather than placed outside the
// editor area, such as on the help line.
func TestInlineEditorCursorStaysInEditor(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.layout.editor = image.Rect(1, 10, 81, 13)
	u.inlineCursor = tea.NewCursor(4, 2)
	cur := u.inlineEditorCursor()
	require.NotNil(t, cur)
	require.Equal(t, 5, cur.X)
	require.Equal(t, 12, cur.Y)
	u.layout.editor = image.Rect(31, 10, 111, 13)
	require.Equal(t, 35, u.inlineEditorCursor().X, "the cursor follows the editor past the session sidebar")

	u.inlineCursor = tea.NewCursor(4, 3)
	require.Nil(t, u.inlineEditorCursor(), "cursor below the editor must be hidden")
	u.layout.editor = image.Rect(0, 10, 80, 10)
	u.inlineCursor = tea.NewCursor(0, 0)
	require.Nil(t, u.inlineEditorCursor(), "an empty editor shows no cursor")
}

// The compact details panel keeps the last row of its area free at
// normal heights rather than drawing its bottom border onto the row
// where the editor starts.
func TestDrawSessionDetails_StopsAboveEditor(t *testing.T) {
	t.Parallel()

	for _, size := range []struct{ w, h int }{{100, 30}, {80, 24}} {
		u := newTestUI()
		u.com.Workspace = &testWorkspace{cfg: &config.Config{
			Options:   &config.Options{},
			Providers: csync.NewMap[string, config.ProviderConfig](),
		}}
		u.attachments = attachments.New(nil, attachments.Keymap{})
		u.session = &session.Session{ID: "s1", Title: "Fix the layout"}
		for i := range 12 {
			u.skillStates = append(u.skillStates, &skills.SkillState{Name: "skill-" + strconv.Itoa(i), Path: "/s/" + strconv.Itoa(i) + "/SKILL.md"})
		}
		u.width, u.height = size.w, size.h
		u.isCompact = true
		u.detailsOpen = true
		u.updateLayoutAndSize()

		scr := uv.NewScreenBuffer(size.w, size.h)
		u.drawSessionDetails(scr, u.layout.sessionDetails)
		bottom := -1
		for y, line := range strings.Split(ansi.Strip(scr.Render()), "\n") {
			if strings.Contains(line, "╰") {
				bottom = y
			}
		}
		require.GreaterOrEqualf(t, bottom, 0, "%dx%d: panel has no bottom border", size.w, size.h)
		// The details area reaches the editor's first row; the panel keeps
		// that row free.
		require.Lessf(t, bottom, u.layout.sessionDetails.Max.Y-1, "%dx%d: panel border runs to the editor row", size.w, size.h)
	}
}

func TestInlinePasteNormalizesCRLF(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
	}}})
	u.activeInline = f
	u.focus = uiFocusEditor
	u.layout.editor = image.Rect(3, 15, 73, 30)
	u.Update(tea.PasteMsg{Content: "first line\r\nsecond line"})
	scr := uv.NewScreenBuffer(80, 35)
	f.Draw(scr, u.layout.editor)
	lines := strings.Split(strings.ReplaceAll(ansi.Strip(scr.Render()), "\r\n", "\n"), "\n")
	for i, line := range lines {
		if strings.Contains(line, "first line") {
			require.Less(t, i+1, len(lines))
			require.Contains(t, lines[i+1], "second line", "a CRLF paste is one line break")
			return
		}
	}
	t.Fatal("the paste reached the inline form")
}

func TestModalPastePrecedesInlineEditor(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
	}}})
	u.activeInline = f
	u.focus = uiFocusEditor
	u.layout.editor = image.Rect(3, 15, 73, 30)
	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ToolName: "custom"}))
	draw := func() string {
		scr := uv.NewScreenBuffer(80, 35)
		f.Draw(scr, u.layout.editor)
		return ansi.Strip(scr.Render())
	}
	paste := tea.PasteMsg{Content: "pasted answer"}
	u.Update(paste)
	require.NotContains(t, draw(), "pasted answer", "the covered inline editor takes no paste")
	u.dialog.CloseFrontDialog()
	u.Update(paste)
	require.Contains(t, draw(), "pasted answer", "closing the modal restores inline paste")
}

func TestModalWheelPrecedesInlineEditor(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	offset := u.chat.Offset()
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
		Description: strings.Repeat("Question context.  \n", 40),
	}}})
	u.activeInline = f
	u.layout.editor = image.Rect(3, 15, 73, 30)
	p := dialog.NewPermissions(u.com, permission.PermissionRequest{
		ToolName: "custom", Description: strings.Repeat("Permission context.\n", 100),
	})
	u.dialog.OpenDialog(p)
	draw := func(d interface {
		Draw(uv.Screen, uv.Rectangle) *tea.Cursor
	},
	) string {
		scr := uv.NewScreenBuffer(80, 35)
		d.Draw(scr, u.layout.editor)
		return scr.Render()
	}
	inlineBefore, modalBefore := draw(f), draw(p)
	wheel := common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 10, Y: 20}, DeltaY: 6}
	u.Update(wheel)
	require.NotEqual(t, modalBefore, draw(p), "the front dialog receives wheel input")
	require.Equal(t, inlineBefore, draw(f), "the covered inline editor stays still")
	u.dialog.CloseFrontDialog()
	u.Update(wheel)
	require.NotEqual(t, inlineBefore, draw(f), "closing the modal restores inline wheel input")
	require.Equal(t, offset, u.chat.Offset(), "neither editor scrolls the conversation")
}

func TestPointerLeavesChatUnderDetailsOverlay(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "details"}
	u.header = newHeader(u.com)
	u.width, u.height = 100, 18
	u.updateLayoutAndSize()
	u.chat.SetMessages(frameTestItems("message")...)
	require.True(t, u.isCompact)
	u.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	require.Contains(t, ansi.Strip(u.View().Content), "Modified Files", "the overlay must open")
	offset := u.chat.Offset()
	at := u.layout.sessionDetails.Min.Add(image.Pt(1, 1))
	require.True(t, at.In(u.layout.main), "the overlay must cover the chat")

	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: at.X, Y: at.Y}, DeltaY: -3})
	require.Equal(t, offset, u.chat.Offset(), "the wheel leaves the chat beneath the overlay")
	u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	require.False(t, u.chat.mouseDown, "a click on the overlay starts no selection beneath it")

	buttons := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "proceed", Type: question.TypeYesNo, Text: "Proceed?",
	}}})
	u.activeInline = buttons
	drawButtons := func() string {
		scr := uv.NewScreenBuffer(u.width, u.height)
		buttons.Draw(scr, u.layout.editor)
		return scr.Render()
	}
	unhovered := drawButtons()
	yes := findPainted(t, unhovered, "Yes")
	require.True(t, yes.In(u.detailsDrawn), "the overlay must cover the buttons")
	u.Update(tea.MouseMotionMsg{X: yes.X, Y: yes.Y})
	require.Equal(t, unhovered, drawButtons(), "the pointer hovers nothing beneath the overlay")

	// The overlay can cover an inline form, which takes the wheel.
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
		Description: strings.Repeat("Question context.  \n", 40),
	}}})
	u.activeInline = f
	covered := u.layout.sessionDetails.Intersect(u.layout.editor)
	require.False(t, covered.Empty(), "the overlay must cover the editor")
	drawForm := func() string {
		scr := uv.NewScreenBuffer(u.width, u.height)
		f.Draw(scr, u.layout.editor)
		return scr.Render()
	}
	before := drawForm()
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: covered.Min.X, Y: covered.Min.Y}, DeltaY: 6})
	require.Equal(t, before, drawForm(), "the wheel leaves the form beneath the overlay")

	f.HandlePaste(tea.PasteMsg{Content: "An answer"})
	before = drawForm()
	y := u.detailsDrawn.Max.Y
	require.True(t, image.Pt(covered.Min.X, y).In(u.layout.sessionDetails), "the details must stop short of their area")
	require.True(t, image.Pt(covered.Min.X, y).In(u.layout.editor), "the editor must show below the details")
	row := ansi.Strip(strings.Split(before, "\n")[y])
	x := strings.Index(row, "Submit")
	require.GreaterOrEqual(t, x, 0, "the actions must show below the details")
	u.Update(tea.MouseMotionMsg{X: x, Y: y})
	require.NotEqual(t, before, drawForm(), "the pointer reaches the form below the details")
}

func TestSelectionEdgeScrollsFromConversationRows(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.ScrollToTop()
	u.View()
	main := u.layout.main
	require.Positive(t, main.Min.Y, "the conversation must start below the top of the screen")
	x := main.Min.X + 2
	drag := func(y int) int {
		u.Update(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
		return u.chat.Offset()
	}
	hover := func(y int) int {
		u.Update(tea.MouseMotionMsg{X: x, Y: y})
		return u.chat.Offset()
	}
	u.chat.ScrollBy(1)
	require.Equal(t, 1, hover(main.Min.Y), "hovering the first row without a selection does not edge-scroll")
	require.Equal(t, 1, hover(main.Max.Y-1), "hovering the last row without a selection does not edge-scroll")
	u.chat.ScrollToTop()
	u.Update(tea.MouseClickMsg{X: x, Y: main.Min.Y + 2, Button: tea.MouseLeft})
	require.Zero(t, drag(main.Max.Y-2), "the row above the last does not edge-scroll")
	require.Equal(t, 1, drag(main.Max.Y-1), "the last row edge-scrolls down")
	require.Zero(t, drag(main.Min.Y), "the first row edge-scrolls up")
}

// errSessionGone is the error a failing session load reports.
var errSessionGone = errors.New("session not found")

// sessionLoadWorkspace counts session reads and fails those in failing.
// Like the real workspace, it stops once the load's context is cancelled.
type sessionLoadWorkspace struct {
	workspace.Workspace

	transcripts map[string][]message.Message
	failing     map[string]bool

	mu    sync.Mutex
	loads map[string]int
}

func (w *sessionLoadWorkspace) GetSession(ctx context.Context, id string) (session.Session, error) {
	w.mu.Lock()
	if w.loads == nil {
		w.loads = make(map[string]int)
	}
	w.loads[id]++
	w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Session{}, err
	}
	if w.failing[id] {
		return session.Session{}, errSessionGone
	}
	return session.Session{ID: id}, nil
}

// loadsOf returns how many times the session id was read.
func (w *sessionLoadWorkspace) loadsOf(id string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.loads[id]
}

func (w *sessionLoadWorkspace) ListMessages(ctx context.Context, id string) ([]message.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return w.transcripts[id], nil
}

func (w *sessionLoadWorkspace) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return messageID + "$$" + toolCallID
}

func (w *sessionLoadWorkspace) ListSessionHistory(context.Context, string) ([]history.File, error) {
	return nil, nil
}

func (w *sessionLoadWorkspace) FileTrackerListReadFiles(context.Context, string) ([]string, error) {
	return nil, nil
}

func (w *sessionLoadWorkspace) SkillsDisabled(context.Context) ([]string, error) { return nil, nil }
func (w *sessionLoadWorkspace) SkillsEnabled(context.Context) ([]string, error)  { return nil, nil }
func (w *sessionLoadWorkspace) SetCurrentSession(context.Context, string) error  { return nil }

// newSessionLoadUI returns a chat UI whose session "open" has a nested
// agent transcript and whose session "gone" fails to load.
func newSessionLoadUI() (*UI, *sessionLoadWorkspace) {
	ws := &sessionLoadWorkspace{
		Workspace: &testWorkspace{cfg: &config.Config{Options: &config.Options{}}},
		transcripts: map[string][]message.Message{
			"open":   {assistantWithCalls("m1", toolCall("a1", agent.AgentToolName, `{"prompt":"look"}`))},
			"m1$$a1": {assistantWithCalls("n1", toolCall("v1", tools.ViewToolName, `{"file_path":"a.go"}`))},
		},
		failing: map[string]bool{"gone": true},
	}
	m := newTestUI()
	m.com.Workspace = ws
	return m, ws
}

// chooseSession picks session id in the sessions dialog.
func chooseSession(m *UI, id string) tea.Cmd {
	return m.handleDialogAction(dialog.ActionSelectSession{Session: session.Session{ID: id}})
}

// deliverSessionLoad passes the session load messages in msgs to Update.
func deliverSessionLoad(m *UI, msgs []tea.Msg) tea.Cmd {
	var cmds []tea.Cmd
	for _, msg := range msgs {
		switch msg.(type) {
		case loadSessionMsg, sessionLoadFailedMsg, nestedTranscriptsMsg:
			_, cmd := m.Update(msg)
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// reportedErrors returns the text of every error msgs report.
func reportedErrors(msgs []tea.Msg) []string {
	var errs []string
	for _, msg := range msgs {
		if info, ok := msg.(util.InfoMsg); ok && info.Type == util.InfoTypeError {
			errs = append(errs, info.Msg)
		}
	}
	return errs
}

// nestedToolCount returns how many nested tools agent call a1 shows.
func nestedToolCount(t *testing.T, m *UI) int {
	t.Helper()
	item, ok := m.chat.MessageItem("a1").(*chat.AgentToolMessageItem)
	require.True(t, ok)
	return len(item.NestedTools())
}

func TestChoosingTheOpenSessionDoesNotReloadIt(t *testing.T) {
	t.Parallel()

	m, ws := newSessionLoadUI()

	// The open session is on screen while its nested transcripts are read.
	nested := runCmdSync(deliverSessionLoad(m, runCmdSync(chooseSession(m, "open"))))
	require.Equal(t, "open", m.currentSessionID())
	require.Equal(t, 1, ws.loadsOf("open"))

	runCmdSync(chooseSession(m, "open"))
	require.Equal(t, 1, ws.loadsOf("open"), "nested transcripts loading must not reload the open session")
	runCmdSync(deliverSessionLoad(m, nested))
	require.Equal(t, 1, nestedToolCount(t, m), "the nested transcripts still land")

	runCmdSync(chooseSession(m, "open"))
	require.Equal(t, 1, ws.loadsOf("open"), "choosing the open session must not reload it")

	other := runCmdSync(chooseSession(m, "other"))
	require.Equal(t, 1, ws.loadsOf("other"), "choosing another session must load it")

	// Only a newer load stops the pending "other" load from landing.
	reopen := runCmdSync(chooseSession(m, "open"))
	require.Equal(t, 2, ws.loadsOf("open"), "choosing the open session while another loads must load it")
	runCmdSync(deliverSessionLoad(m, append(reopen, other...)))
	require.Equal(t, "open", m.currentSessionID(), "the other session must not land over the open one")

	// See TestChoosingTheOpenSessionAfterAFailedSwitchRestoresIt for why.
	runCmdSync(deliverSessionLoad(m, runCmdSync(chooseSession(m, "gone"))))
	runCmdSync(chooseSession(m, "open"))
	require.Equal(t, 3, ws.loadsOf("open"), "a failed load must leave the open session to be loaded again")
}

func TestChoosingTheOpenSessionAfterAFailedSwitchRestoresIt(t *testing.T) {
	t.Parallel()

	m, _ := newSessionLoadUI()

	nested := runCmdSync(deliverSessionLoad(m, runCmdSync(chooseSession(m, "open"))))
	failed := runCmdSync(chooseSession(m, "gone"))
	runCmdSync(deliverSessionLoad(m, nested))
	require.Zero(t, nestedToolCount(t, m), "the switch drops the nested transcripts")

	errs := reportedErrors(runCmdSync(deliverSessionLoad(m, failed)))
	require.Equal(t, []string{errSessionGone.Error()}, errs, "a failed load reports its error")
	require.Equal(t, "open", m.currentSessionID())

	nested = runCmdSync(deliverSessionLoad(m, runCmdSync(chooseSession(m, "open"))))
	runCmdSync(deliverSessionLoad(m, nested))
	require.Equal(t, 1, nestedToolCount(t, m), "choosing the open session again shows its nested tools")
}

func TestChoosingTheOpenSessionAfterAFailedSwitchBringsBackItsTerminal(t *testing.T) {
	needsPOSIXShell(t)

	u, term := newAttachedTerminalUI(t)
	u.header = newHeader(u.com)
	u.com.Workspace = &sessionLoadWorkspace{
		Workspace: u.com.Workspace,
		failing:   map[string]bool{"sess-B": true},
	}

	// Update's commands are not run because the panel watcher would block.
	deliverSessionLoad(u, runCmdSync(chooseSession(u, "sess-A")))
	deliverSessionLoad(u, runCmdSync(chooseSession(u, "sess-B")))
	require.Equal(t, "sess-A", u.currentSessionID())
	require.Nil(t, u.activeTerminal, "the switch hides the panel")

	deliverSessionLoad(u, runCmdSync(chooseSession(u, "sess-A")))
	require.NotNil(t, u.activeTerminal, "choosing the open session again brings its panel back")
	require.Same(t, term, u.activeTerminal.session)
}

func TestAFailureOfASupersededSessionLoadIsDropped(t *testing.T) {
	t.Parallel()

	m, _ := newSessionLoadUI()

	failed := runCmdSync(chooseSession(m, "gone"))
	// The newer load has read nothing yet when the failure arrives.
	load := chooseSession(m, "other")

	errs := reportedErrors(runCmdSync(deliverSessionLoad(m, failed)))
	require.Empty(t, errs, "a superseded load must not report its error")

	runCmdSync(deliverSessionLoad(m, runCmdSync(load)))
	require.Equal(t, "other", m.currentSessionID(), "a superseded failure must not stop the newer load")
}
