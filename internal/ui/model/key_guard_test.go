package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/plan"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

var enterKey = tea.KeyPressMsg{Code: tea.KeyEnter}

// guardUI is a UI on a clock the test moves.
type guardUI struct {
	*UI
	ws  *questionWorkspace
	now time.Time
}

func newGuardUI(t *testing.T) *guardUI {
	t.Helper()
	u, ws, _ := newQuestionUI(t, "")
	g := &guardUI{UI: u, ws: ws, now: time.Now()}
	u.keyGuard.now = func() time.Time { return g.now }
	return g
}

func (g *guardUI) send(msg tea.Msg) { _, _ = g.Update(msg) }

// after moves the clock, then presses enter.
func (g *guardUI) enterAfter(d time.Duration) {
	g.now = g.now.Add(d)
	g.send(enterKey)
}

func (g *guardUI) ask(id string) {
	e := questionEvent(id)
	e.Payload.Questions[0].Type = question.TypeYesNo
	g.send(e)
}

func (g *guardUI) permission(id string) dialog.Dialog {
	return dialog.NewPermissions(g.com, permission.PermissionRequest{ID: id, ToolCallID: id, ToolName: "bash"})
}

// byProgram runs do as an update that no key or click caused.
func (g *guardUI) byProgram(do func()) {
	before := g.prompts()
	do()
	g.keyGuard.moved(before, g.prompts(), false)
}

func (g *guardUI) open(d dialog.Dialog) { g.byProgram(func() { g.dialog.OpenDialog(d) }) }

func (g *guardUI) resolvedElsewhere(id string) {
	g.send(pubsub.Event[permission.PermissionNotification]{Payload: permission.PermissionNotification{ToolCallID: id, Granted: true}})
}

func TestPromptsIgnoreWhatTheUserWasTyping(t *testing.T) {
	for name, open := range map[string]func(*guardUI){
		"question": func(g *guardUI) { g.ask("b") },
		"plan handoff": func(g *guardUI) {
			g.mode = uiInputModePlan
			g.send(runCompleteMsg(notify.RunComplete{SessionID: g.session.ID, Text: plan.ReadyMarker}))
		},
		"checkpoint handoff": func(g *guardUI) {
			g.send(previewCheckpointMsg{sessionID: g.session.ID, preview: compaction.Preview{CheckpointID: "c"}})
		},
		"permission": func(g *guardUI) { g.open(g.permission("p")) },
		"mcp sign-in": func(g *guardUI) {
			g.ws.mcpPendingAuth = []mcp.PendingAuthServer{{Name: "srv"}}
			g.byProgram(func() { g.openMCPAuthDialog() })
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuardUI(t)
			open(g)
			prompt := lastOf(g.prompts())
			require.NotNil(t, prompt)
			for range 3 {
				g.enterAfter(100 * time.Millisecond)
			}
			require.Equal(t, prompt, lastOf(g.prompts()))
			require.Equal(t, prompt, g.keyGuard.prompt, "typing reached it")
			g.enterAfter(keyGuardQuiet)
			require.Nil(t, g.keyGuard.prompt, "it takes keys once the typing stopped")
		})
	}
}

// A held key must not lock the user out.
func TestKeyGuardEnds(t *testing.T) {
	g := newGuardUI(t)
	g.ask("b")
	for range 20 {
		g.enterAfter(100 * time.Millisecond)
	}
	require.Len(t, g.ws.answers, 1)
}

// The second enter of a double one must not answer the next prompt.
func TestDoubleEnterAnswersOnePrompt(t *testing.T) {
	g := newGuardUI(t)
	g.ask("one")
	g.enterAfter(time.Second)
	g.ask("two")
	g.enterAfter(60 * time.Millisecond)
	require.Len(t, g.ws.answers, 1)

	g = newGuardUI(t)
	g.open(g.permission("one"))
	g.enterAfter(time.Second)
	require.False(t, g.dialog.HasDialogs())
	g.open(g.permission("two"))
	g.enterAfter(60 * time.Millisecond)
	require.True(t, g.dialog.HasDialogs())
}

// A prompt that shows up because the one above it went is new to the user.
func TestUncoveredPromptIsGuarded(t *testing.T) {
	for name, answer := range map[string]func(*guardUI){
		"answered elsewhere": func(g *guardUI) { g.now = g.now.Add(time.Minute); g.resolvedElsewhere("top") },
		"answered here":      func(g *guardUI) { g.enterAfter(time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuardUI(t)
			g.open(g.permission("top"))
			g.ask("b")
			answer(g)
			require.False(t, g.dialog.HasDialogs())
			g.enterAfter(20 * time.Millisecond)
			require.Empty(t, g.ws.answers)
			g.enterAfter(time.Second)
			require.Len(t, g.ws.answers, 1)
		})
	}
}

// Having used a prompt before does not make a double enter mean it.
func TestUncoveredPromptInUseIsGuarded(t *testing.T) {
	g := newGuardUI(t)
	g.open(g.permission("below"))
	g.now = g.now.Add(time.Second)
	g.send(tea.KeyPressMsg{Code: 't', Text: "t"})
	g.open(dialog.NewQuit(g.com, 0))
	g.now = g.now.Add(time.Second)
	g.send(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.False(t, g.dialog.ContainsDialog(dialog.QuitID))
	g.enterAfter(60 * time.Millisecond)
	require.True(t, g.dialog.ContainsDialog(dialog.PermissionsID))
}

// What the user opens takes their keys at once, whatever was guarded before.
func TestPromptsTheUserOpensAreReady(t *testing.T) {
	g := newGuardUI(t)
	g.ask("b")
	g.send(pubsub.Event[question.Notification]{Payload: question.Notification{BatchID: "b"}})
	require.Nil(t, g.activeInline)
	g.mode = uiInputModePlan
	g.setPlanReadyPending(g.session.ID)
	g.enterAfter(100 * time.Millisecond)
	require.IsType(t, &dialog.PlanHandoffInline{}, g.activeInline)
	g.send(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.Nil(t, g.keyGuard.prompt)
}

func TestQuitKeyPassesTheGuard(t *testing.T) {
	g := newGuardUI(t)
	g.ask("b")
	g.send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	require.True(t, g.dialog.ContainsDialog(dialog.QuitID))
}

// The agent handing over its terminal must not send the user's keys to it.
func TestTerminalHandoverIsGuarded(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	now := time.Now().Add(time.Hour)
	u.keyGuard.now = func() time.Time { return now }
	before := u.prompts()
	u.applyTerminalControl(true)
	u.keyGuard.moved(before, u.prompts(), false)
	require.Empty(t, u.prompts())

	u.applyTerminalControl(false)
	u.keyGuard.moved(nil, u.prompts(), false)
	require.True(t, u.absorbKey(enterKey))
	now = now.Add(keyGuardQuiet)
	require.False(t, u.absorbKey(enterKey))
}

// A dialog raised over another one is as new as one that opens.
func TestRaisedDialogIsGuarded(t *testing.T) {
	g := newGuardUI(t)
	back := g.permission("back")
	g.open(back)
	g.enterAfter(0)
	g.dialog.OpenDialog(dialog.NewQuit(g.com, 0))
	g.byProgram(func() { g.dialog.BringToFront(back.ID()) })
	require.Equal(t, back, lastOf(g.prompts()))
	g.enterAfter(0)
	require.True(t, g.dialog.ContainsDialog(back.ID()))
}

// With a dialog over a terminal, quitting is not the terminal's key.
func TestQuitKeyPassesTheGuardOverATerminal(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	before := u.prompts()
	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ID: "p", ToolName: "bash"}))
	u.keyGuard.moved(before, u.prompts(), false)
	require.True(t, u.absorbKey(enterKey))
	u.keyMap = DefaultKeyMap()
	require.False(t, u.absorbKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}))
}

// What the user opens with enter is guarded where a second enter does harm.
func TestForcedGuard(t *testing.T) {
	g := newTestUIWithConfig(t, &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()})
	g.com.Styles = common.DefaultCommon(nil).Styles
	g.dialog = dialog.NewOverlay()
	before := g.prompts()
	g.openAuthenticationDialog(catwalk.Provider{ID: "p", Name: "P"}, config.SelectedModel{}, config.SelectedModelTypeLarge)
	g.keyGuard.moved(before, g.prompts(), true)
	require.True(t, g.absorbKey(enterKey), "a sign-in")

	u, _ := newTerminalTestUI(t)
	before = u.prompts()
	u.attachTerminalPanel(newAgentSession(t, "sleep 30"), "sleep 30", false, "")
	u.keyGuard.moved(before, u.prompts(), true)
	require.True(t, u.absorbKey(enterKey), "a terminal")
}
