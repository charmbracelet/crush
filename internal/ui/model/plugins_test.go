package model

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/pluginhost"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// blinkFrames is a two-row face that blinks: open for a second, shut for a
// tenth of one.
var blinkFrames = []config.WidgetFrame{
	{Text: "(o o)\n ---", Duration: "1s"},
	{Text: "(- -)\n ---", Duration: "100ms"},
}

func pluginTestConfig() *config.Config {
	return &config.Config{
		Options:   &config.Options{},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}
}

// newPluginTestUI builds a chat UI on cfg whose plugin clock reads the
// returned time.
func newPluginTestUI(t *testing.T, cfg *config.Config) (*UI, *testWorkspace, *time.Time) {
	t.Helper()
	u := newFrameTestUI(t)
	ws := &testWorkspace{cfg: cfg, agentReady: true}
	u.com.Workspace = ws
	u.session = &session.Session{ID: "plugin-session"}
	now := time.Unix(1000, 0)
	u.plugins.now = func() time.Time { return now }
	u.updateLayoutAndSize()
	return u, ws, &now
}

func TestPluginFrameAt(t *testing.T) {
	t.Parallel()

	// The last frame is shorter than a UI frame, so it shows for one.
	frames := []config.WidgetFrame{{Duration: "1s"}, {Duration: "100ms"}, {Duration: "1ms"}}
	cycle := time.Second + 100*time.Millisecond + anim.FrameInterval()
	for _, tc := range []struct {
		elapsed time.Duration
		frame   int
		left    time.Duration
	}{
		{0, 0, time.Second},
		{999 * time.Millisecond, 0, time.Millisecond},
		{time.Second, 1, 100 * time.Millisecond},
		{1100 * time.Millisecond, 2, anim.FrameInterval()},
		{cycle, 0, time.Second},
		{cycle + 1050*time.Millisecond, 1, 50 * time.Millisecond},
	} {
		frame, left := pluginFrameAt(frames, tc.elapsed)
		require.Equal(t, tc.frame, frame, "elapsed %s", tc.elapsed)
		require.Equal(t, tc.left, left, "elapsed %s", tc.elapsed)
	}
}

func TestPromptWidgets_NoWidgetsKeepTheLayout(t *testing.T) {
	t.Parallel()

	for _, state := range []uiState{uiLanding, uiChat} {
		u := newTestUI()
		u.state = state
		u.com.Workspace = &testWorkspace{cfg: pluginTestConfig()}
		require.Zero(t, u.generateLayout(140, 45).promptWidgets)
	}
}

func TestPromptWidgets_SitDirectlyAboveTheEditor(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		state   uiState
		compact bool
	}{
		{"landing", uiLanding, false},
		{"chat", uiChat, false},
		{"compact chat", uiChat, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newTestUI()
			u.state, u.isCompact = tc.state, tc.compact
			cfg := pluginTestConfig()
			u.com.Workspace = &testWorkspace{cfg: cfg}
			before := u.generateLayout(140, 45)

			cfg.Widgets = map[string]config.WidgetConfig{"face": {Frames: blinkFrames}}
			after := u.generateLayout(140, 45)
			widgets := after.promptWidgets
			require.Equal(t, 2, widgets.Dy(), "the widget takes its tallest frame's rows")
			require.Equal(t, after.editor.Min.Y, widgets.Max.Y, "the widget sits right above the editor")
			require.Equal(t, after.editor.Min.X, widgets.Min.X)
			require.Equal(t, after.editor.Max.X, widgets.Max.X)
			require.Equal(t, before.editor, after.editor, "the editor stays put")
			require.Equal(t, before.main.Dy()-2, after.main.Dy(), "the pane above gives up the rows")
		})
	}
}

func TestPromptWidgets_LeftOutWhenTheyDoNotFit(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.isCompact = true
	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{
		"a-tall": {Frames: []config.WidgetFrame{{Text: strings.Repeat("x\n", 29) + "x"}}},
		"b-face": {Frames: blinkFrames},
		"c-off":  {Frames: blinkFrames, Disabled: true},
	}
	u.com.Workspace = &testWorkspace{cfg: cfg}

	l := u.generateLayout(100, 30)
	require.Equal(t, 2, l.promptWidgets.Dy(), "the widget that fits stays; the one that does not is left out")
	require.GreaterOrEqual(t, l.main.Dy(), pluginWidgetMinMainRows-1, "the chat keeps its rows")

	u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{})
	require.Zero(t, u.generateLayout(100, 30).promptWidgets, "an inline editor needs the room")
}

func TestRenderPluginWidget_AlignsTheBlockWhole(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	art := []config.WidgetFrame{{Text: " /\\\n/__\\", Color: "#ff60ff"}}
	for align, want := range map[config.WidgetAlign][]string{
		config.WidgetAlignLeft:   {" /\\", "/__\\"},
		config.WidgetAlignCenter: {"         /\\", "        /__\\"},
		config.WidgetAlignRight:  {"                 /\\", "                /__\\"},
	} {
		w := pluginWidget{name: "art", cfg: config.WidgetConfig{Align: align, Frames: art}, height: 2}
		out := u.renderPluginWidget(w, 20)
		require.Equal(t, want, strings.Split(ansi.Strip(out), "\n"), "align %s", align)
		require.NotEqual(t, ansi.Strip(out), out, "the frame's color is applied")
	}

	// Lines wider than the slot are cut, not wrapped.
	wide := pluginWidget{name: "wide", cfg: config.WidgetConfig{Frames: []config.WidgetFrame{{Text: strings.Repeat("x", 30)}}}, height: 1}
	require.Equal(t, strings.Repeat("x", 9)+"…", ansi.Strip(u.renderPluginWidget(wide, 10)))
}

func TestPluginWidgets_AnimateOnTheirOwnTimer(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"face": {Frames: blinkFrames}}
	u, _, now := newPluginTestUI(t, cfg)
	require.Equal(t, 2, u.layout.promptWidgets.Dy())

	_, cmd := u.Update(neutralMsg{})
	require.NotNil(t, cmd)
	require.True(t, u.plugins.armed)
	require.Equal(t, now.Add(time.Second), u.plugins.tickAt, "the timer wakes when the first frame ends")
	require.Contains(t, ansi.Strip(u.View().Content), "(o o)")

	gen := u.plugins.gen
	_, _ = u.Update(pluginTickMsg{gen: gen - 1})
	require.Zero(t, u.plugins.frames["face"], "a superseded tick changes nothing")

	*now = now.Add(time.Second)
	_, _ = u.Update(pluginTickMsg{gen: gen})
	require.Equal(t, 1, u.plugins.frames["face"])
	require.Contains(t, ansi.Strip(u.View().Content), "(- -)")
	require.True(t, u.plugins.armed, "the tick re-arms the timer")
	require.Equal(t, now.Add(100*time.Millisecond), u.plugins.tickAt)
}

func TestPluginWidgets_HoldStillWhileTheWindowIsBlurred(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"face": {Frames: blinkFrames}}
	u, _, _ := newPluginTestUI(t, cfg)
	u.caps.ReportFocusEvents = true
	u.notifyWindowFocused = false

	_, _ = u.Update(neutralMsg{})
	require.False(t, u.plugins.armed, "nothing to wake for while blurred")

	_, _ = u.Update(tea.FocusMsg{})
	require.True(t, u.plugins.armed, "focus starts the animation again")
}

func TestPluginWidgets_ShowTheirCommandOutput(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"clock": {Command: "date +%H:%M", Every: "30s"}}
	u, _, now := newPluginTestUI(t, cfg)
	u.plugins.run = func(_ context.Context, job pluginhost.Job) pluginhost.Result {
		return pluginhost.Result{Output: "12:00"}
	}
	require.Zero(t, u.layout.promptWidgets.Dy(), "nothing to show before the command reports")

	_, _ = u.Update(neutralMsg{})
	require.Equal(t, *now, u.plugins.tickAt, "a widget's command runs right away")

	msgs := runCmd(u.handlePluginTick(pluginTickMsg{gen: u.plugins.gen}))
	require.Len(t, msgs, 1)
	done := msgs[0].(pluginJobDoneMsg)
	require.Equal(t, pluginhost.TriggerWidget, done.job.Trigger)
	require.Equal(t, "/tmp/crush-test", done.job.Dir)
	require.Equal(t, "plugin-session", done.job.SessionID)
	require.True(t, u.plugins.running["widget:clock"])
	require.Equal(t, now.Add(30*time.Second), u.plugins.due["widget:clock"].at)

	_, _ = u.Update(done)
	require.False(t, u.plugins.running["widget:clock"])
	require.Equal(t, 1, u.layout.promptWidgets.Dy())
	require.Contains(t, ansi.Strip(u.View().Content), "12:00")

	// A failing refresh keeps the last text and stays out of the status bar.
	failed := pluginJobDoneMsg{key: done.key, job: done.job, result: pluginhost.Result{Err: errors.New("boom")}}
	require.Empty(t, runCmd(u.handlePluginJobDone(failed)))
	require.Equal(t, "12:00", u.plugins.text["clock"])
}

func TestPluginSchedules_SkipARunThatIsStillGoing(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Schedules = map[string]config.ScheduleConfig{"standup": {Every: "1m", Prompt: "hi"}}
	u, _, now := newPluginTestUI(t, cfg)
	u.plugins.run = func(context.Context, pluginhost.Job) pluginhost.Result { return pluginhost.Result{} }

	_, _ = u.Update(neutralMsg{})
	require.Equal(t, now.Add(time.Minute), u.plugins.due["schedule:standup"].at, "a schedule waits for its first interval")

	*now = now.Add(time.Minute)
	require.Len(t, runCmd(u.handlePluginTick(pluginTickMsg{gen: u.plugins.gen})), 1)
	require.True(t, u.plugins.running["schedule:standup"])

	*now = now.Add(time.Minute)
	require.Empty(t, runCmd(u.handlePluginTick(pluginTickMsg{gen: u.plugins.gen})), "the run still going is not started twice")
	require.Equal(t, now.Add(time.Minute), u.plugins.due["schedule:standup"].at, "the skipped run still moves the schedule on")

	// Retiming the job in the config reschedules it.
	cfg.Schedules["standup"] = config.ScheduleConfig{Every: "5m", Prompt: "hi"}
	_, _ = u.Update(neutralMsg{})
	require.Equal(t, now.Add(5*time.Minute), u.plugins.due["schedule:standup"].at)

	// A job that is gone from the config is forgotten.
	delete(cfg.Schedules, "standup")
	cfg.Widgets = map[string]config.WidgetConfig{"face": {Frames: blinkFrames}}
	_, _ = u.Update(neutralMsg{})
	require.NotContains(t, u.plugins.due, "schedule:standup")
}

func TestPluginJobs_ApplyTheirCallsInOrder(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"ci": {Frames: []config.WidgetFrame{{Text: "CI: ?"}}}}
	u, ws, _ := newPluginTestUI(t, cfg)

	cmd := u.handlePluginJobDone(pluginJobDoneMsg{
		key: "schedule:ci",
		job: pluginhost.Job{Trigger: pluginhost.TriggerSchedule, Name: "ci"},
		result: pluginhost.Result{Actions: []pluginhost.Action{
			pluginhost.SetWidget{Name: "ci", Text: "CI: failing"},
			pluginhost.Notify{Level: pluginhost.LevelWarn, Text: "CI failed"},
			pluginhost.Prompt{Text: "Fix CI"},
		}},
	})
	require.Equal(t, "CI: failing", u.plugins.text["ci"])
	require.Contains(t, ansi.Strip(u.View().Content), "CI: failing")
	require.Contains(t, runCmd(cmd), tea.Msg(util.InfoMsg{Type: util.InfoTypeWarn, Msg: "CI failed"}))
	require.Equal(t, []string{"Fix CI"}, ws.runPrompts)

	require.Empty(t, runCmd(u.handlePluginJobDone(pluginJobDoneMsg{
		job:    pluginhost.Job{Trigger: pluginhost.TriggerSchedule, Name: "ci"},
		result: pluginhost.Result{Actions: []pluginhost.Action{pluginhost.SetWidget{Name: "ci", Clear: true}}},
	})))
	require.NotContains(t, u.plugins.text, "ci")
	require.Contains(t, ansi.Strip(u.View().Content), "CI: ?", "clearing hands the widget back to its frames")
}

func TestPluginJobs_ReportFailures(t *testing.T) {
	t.Parallel()

	u, _, _ := newPluginTestUI(t, pluginTestConfig())
	msgs := runCmd(u.handlePluginJobDone(pluginJobDoneMsg{
		key:    "palette:deploy",
		job:    pluginhost.Job{Trigger: pluginhost.TriggerPalette, Name: "deploy"},
		result: pluginhost.Result{Err: errors.New("exited with code 1: no remote")},
	}))
	require.Equal(t, []tea.Msg{util.InfoMsg{Type: util.InfoTypeError, Msg: "Palette command deploy: exited with code 1: no remote"}}, msgs)
}

func TestPaletteCommands_JoinTheUserCommands(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.PaletteCommands = map[string]config.PaletteCommandConfig{
		"review": {
			Title:       "Review",
			Description: "Review my changes",
			Prompt:      "Review $(git diff) with a focus on $focus",
			Params:      map[string]string{"focus": "What to focus on"},
			Required:    []string{"focus"},
		},
		"hidden": {Prompt: "x", Disabled: true},
	}
	u, _, _ := newPluginTestUI(t, cfg)
	u.customCommands = []commands.CustomCommand{{ID: "user:mine", Name: "user:mine", Content: "hi"}}

	got := u.paletteCustomCommands()
	require.Len(t, got, 2)
	require.Equal(t, "user:mine", got[0].ID)
	require.Equal(t, commands.CustomCommand{
		ID:          "plugin:review",
		Name:        "Review",
		Plugin:      "review",
		Description: "Review my changes",
		Arguments:   []commands.Argument{{ID: "focus", Title: "focus", Description: "What to focus on", Required: true}},
	}, got[1])
	require.Len(t, u.customCommands, 1, "the loaded custom commands are left alone")
}

func TestPaletteCommands_RunWithTheirArguments(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.PaletteCommands = map[string]config.PaletteCommandConfig{
		"review": {Prompt: "Review with a focus on $focus", Params: map[string]string{"focus": "Focus"}, Timeout: 5},
	}
	u, _, _ := newPluginTestUI(t, cfg)
	var ran []pluginhost.Job
	u.plugins.run = func(_ context.Context, job pluginhost.Job) pluginhost.Result {
		ran = append(ran, job)
		return pluginhost.Result{}
	}

	// Picking the command asks for its arguments first.
	action := dialog.ActionRunPluginCommand{Name: "review", Title: "Review", Arguments: []commands.Argument{{ID: "focus"}}}
	_ = u.handleDialogAction(action)
	require.True(t, u.dialog.ContainsDialog(dialog.ArgumentsID))

	action.Args = map[string]string{"focus": "tests"}
	msgs := runCmd(u.handleDialogAction(action))
	require.Len(t, ran, 1)
	require.Equal(t, pluginhost.TriggerPalette, ran[0].Trigger)
	require.Equal(t, map[string]string{"focus": "tests"}, ran[0].Params)
	require.Equal(t, "Review with a focus on $focus", ran[0].Prompt)
	require.Equal(t, 5*time.Second, ran[0].Timeout)
	require.Len(t, msgs, 1)

	// A command still running is not started again.
	require.True(t, u.plugins.running["palette:review"])
	msgs = runCmd(u.runPaletteCommand("review", nil))
	require.Equal(t, []tea.Msg{util.InfoMsg{Type: util.InfoTypeWarn, Msg: "review is still running"}}, msgs)
}

func TestPluginWidgets_CannotSendPrompts(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"ci": {Command: "check-ci", Every: "1s"}}
	u, ws, _ := newPluginTestUI(t, cfg)
	_ = runCmd(u.handlePluginJobDone(pluginJobDoneMsg{
		key: "widget:ci",
		job: pluginhost.Job{Trigger: pluginhost.TriggerWidget, Name: "ci", Command: "check-ci"},
		result: pluginhost.Result{Output: "CI: ok", Actions: []pluginhost.Action{
			pluginhost.Prompt{Text: "Fix CI"},
		}},
	}))
	require.Empty(t, ws.runPrompts, "a widget refreshing every second must not prompt the agent")
	require.Equal(t, "CI: ok", u.plugins.text["ci"])
}

func TestPluginWidgets_DropARunTheConfigChangedUnder(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"hello": {Command: "echo old"}}
	u, _, now := newPluginTestUI(t, cfg)
	u.plugins.run = func(context.Context, pluginhost.Job) pluginhost.Result { return pluginhost.Result{} }
	_, _ = u.Update(neutralMsg{})
	msgs := runCmd(u.handlePluginTick(pluginTickMsg{gen: u.plugins.gen}))
	require.Len(t, msgs, 1)

	// The command changes while the old one runs: the tick that comes
	// due skips it, since a run is still going.
	cfg.Widgets["hello"] = config.WidgetConfig{Command: "echo new"}
	_, _ = u.Update(neutralMsg{})
	require.Empty(t, runCmd(u.handlePluginTick(pluginTickMsg{gen: u.plugins.gen})))

	old := msgs[0].(pluginJobDoneMsg)
	old.result = pluginhost.Result{Output: "old"}
	_, _ = u.Update(old)
	require.NotContains(t, u.plugins.text, "hello", "the old command's output is dropped")
	require.Equal(t, *now, u.plugins.due["widget:hello"].at, "the new command runs next")
}

func TestPluginWidgets_IgnoreTextForUndeclaredWidgets(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{"ci": {Frames: []config.WidgetFrame{{Text: "CI: ?"}}}}
	u, _, _ := newPluginTestUI(t, cfg)
	_ = u.handlePluginJobDone(pluginJobDoneMsg{
		job: pluginhost.Job{Trigger: pluginhost.TriggerSchedule, Name: "ci"},
		result: pluginhost.Result{Actions: []pluginhost.Action{
			pluginhost.SetWidget{Name: "ghost", Text: "boo"},
			pluginhost.SetWidget{Name: "ci", Text: "CI: ok"},
		}},
	})
	require.Equal(t, map[string]string{"ci": "CI: ok"}, u.plugins.text)

	// A widget taken out of the config forgets its text.
	cfg.Widgets = map[string]config.WidgetConfig{"other": {Frames: blinkFrames}}
	_, _ = u.Update(neutralMsg{})
	require.Empty(t, u.plugins.text)
}

// A slot with no width, or an inverted one, draws nothing rather than
// panicking on a negative indent.
func TestPluginWidgets_DrawNothingInADegenerateSlot(t *testing.T) {
	t.Parallel()

	cfg := pluginTestConfig()
	cfg.Widgets = map[string]config.WidgetConfig{
		"r": {Align: config.WidgetAlignRight, Frames: []config.WidgetFrame{{Text: "right"}}},
		"c": {Align: config.WidgetAlignCenter, Frames: []config.WidgetFrame{{Text: "center"}}},
	}
	u, _, _ := newPluginTestUI(t, cfg)
	scr := uv.NewScreenBuffer(10, 10)
	for _, area := range []image.Rectangle{
		image.Rect(3, 0, 3, 2),
		{Min: image.Pt(3, 0), Max: image.Pt(1, 2)},
	} {
		require.NotPanics(t, func() {
			u.drawPluginWidgets(scr, area, config.WidgetSlotAbovePrompt)
		}, "area %v", area)
	}
}

// The monotonic clock stops while the machine sleeps; due times compared by
// it would run late by as long as the machine slept.
func TestPluginClockReadsTheWallClock(t *testing.T) {
	t.Parallel()

	require.NotContains(t, (&pluginState{}).clock().String(), "m=")
}
