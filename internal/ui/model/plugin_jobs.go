package model

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/pluginhost"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// Plugin jobs run plugin code through internal/pluginhost: widget commands
// and schedules on a timer, palette commands when the user picks them. Each
// job runs in a tea.Cmd and reports back with a pluginJobDoneMsg; the
// actions it made through the crush builtin are applied here, on the Update
// goroutine. One timer covers both the jobs and widget animations: it wakes
// at whichever comes first, and is only ever armed from the end of Update.

// pluginTickMax caps how long the plugin timer sleeps, so jobs due by the
// wall clock still run on time after the machine wakes from sleep.
const pluginTickMax = time.Minute

// pluginTickMsg wakes the plugin timer. gen is the timer it was armed for; a
// tick from a superseded timer is dropped.
type pluginTickMsg struct{ gen uint64 }

// pluginJobDoneMsg reports a plugin job that finished.
type pluginJobDoneMsg struct {
	key    string
	job    pluginhost.Job
	result pluginhost.Result
}

// pluginState is the TUI's side of plugins. The zero value is ready to use.
type pluginState struct {
	// now is an injectable clock for tests (nil means real time).
	now func() time.Time
	// run runs a job; tests replace it (nil means pluginhost.Run).
	run func(context.Context, pluginhost.Job) pluginhost.Result
	// epoch is when widget animations started.
	epoch time.Time
	// frames is the frame each animated widget shows.
	frames map[string]int
	// text is what widgets show instead of their frames, by widget name.
	text map[string]string
	// due is when each timed job next runs, by job key.
	due map[string]pluginDue
	// running holds the keys of jobs that have not reported back. A job
	// still running when it comes due again is skipped.
	running map[string]bool

	// The timer: at most one tick is outstanding, due at tickAt.
	gen    uint64
	armed  bool
	tickAt time.Time
}

// clock returns the time without its monotonic reading, so due times
// compare by the wall clock, which keeps moving while the machine sleeps:
// a job due during a suspend runs once it wakes, not that long after.
func (p *pluginState) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now().Round(0)
}

// pluginDue is when a timed job next runs.
type pluginDue struct {
	// spec is the timing it was worked out from; when the config changes
	// it, the job is rescheduled.
	spec string
	// at is the zero time when the job does not run again.
	at time.Time
}

// pluginTimer is a job the timer runs: a widget's command or a schedule.
type pluginTimer struct {
	spec string
	// job is filled in with what every job shares when it starts.
	job pluginhost.Job
	// first is when the job first runs once it is seen at now.
	first func(now time.Time) time.Time
	// next is when the job runs again after starting at now; the zero
	// time means never.
	next func(now time.Time) time.Time
}

// pluginJobKey names a job by what triggered it, e.g. "schedule:standup".
func pluginJobKey(trigger pluginhost.Trigger, name string) string {
	return string(trigger) + ":" + name
}

// pluginTimers returns the widget commands and schedules that run on their
// own, by job key. Jobs only run on the landing and chat screens.
func (m *UI) pluginTimers() map[string]pluginTimer {
	if m.state != uiLanding && m.state != uiChat {
		return nil
	}
	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}
	timers := make(map[string]pluginTimer)
	for name, w := range cfg.Widgets {
		if w.Disabled || w.Command == "" {
			continue
		}
		every := w.Interval()
		timers[pluginJobKey(pluginhost.TriggerWidget, name)] = pluginTimer{
			spec: w.Every + "\x00" + w.Command,
			job: pluginhost.Job{
				Trigger: pluginhost.TriggerWidget,
				Name:    name,
				Command: w.Command,
				Env:     w.Env,
				Source:  w.Source,
				Timeout: w.TimeoutDuration(),
			},
			// A widget's text comes from its command, so it runs right
			// away, then every interval, or never again without one.
			first: func(now time.Time) time.Time { return now },
			next: func(now time.Time) time.Time {
				if every <= 0 {
					return time.Time{}
				}
				return now.Add(every)
			},
		}
	}
	for name, s := range cfg.Schedules {
		if s.Disabled {
			continue
		}
		timers[pluginJobKey(pluginhost.TriggerSchedule, name)] = pluginTimer{
			spec: s.Every + "\x00" + s.Cron,
			job: pluginhost.Job{
				Trigger:      pluginhost.TriggerSchedule,
				Name:         name,
				Command:      s.Command,
				Prompt:       s.Prompt,
				Env:          s.Env,
				Source:       s.Source,
				PromptSource: s.PromptSource,
				Timeout:      s.TimeoutDuration(),
			},
			first: s.Next,
			next:  s.Next,
		}
	}
	return timers
}

// pluginJob fills in what every plugin job shares: the project it runs in,
// the session on screen, and how core utilities run.
func (m *UI) pluginJob(job pluginhost.Job) pluginhost.Job {
	job.Dir = m.com.Workspace.WorkingDir()
	job.SessionID = m.currentSessionID()
	if cfg := m.com.Config(); cfg != nil && cfg.Options != nil {
		job.Coreutils = cfg.Options.GetCoreutils()
	}
	return job
}

// syncPluginTimers brings the due times in line with the config, scheduling
// jobs seen for the first time or whose timing changed, and forgetting jobs
// that are gone. It returns the timers.
func (m *UI) syncPluginTimers(now time.Time) map[string]pluginTimer {
	timers := m.pluginTimers()
	if m.plugins.due == nil {
		m.plugins.due = make(map[string]pluginDue)
	}
	for key, t := range timers {
		if d, ok := m.plugins.due[key]; !ok || d.spec != t.spec {
			m.plugins.due[key] = pluginDue{spec: t.spec, at: t.first(now)}
		}
	}
	maps.DeleteFunc(m.plugins.due, func(key string, _ pluginDue) bool {
		_, ok := timers[key]
		return !ok
	})
	// Forget what widgets that are gone showed, so one declared again
	// later starts fresh.
	if cfg := m.com.Config(); cfg != nil {
		maps.DeleteFunc(m.plugins.text, func(name, _ string) bool { return !hasWidget(cfg.Widgets, name) })
		maps.DeleteFunc(m.plugins.frames, func(name string, _ int) bool { return !hasWidget(cfg.Widgets, name) })
	}
	return timers
}

// hasPluginTimers reports whether the config has anything for the plugin
// timer to do, which keeps it free for everyone without widgets or
// schedules.
func (m *UI) hasPluginTimers() bool {
	if m.com == nil || m.com.Workspace == nil {
		return false
	}
	cfg := m.com.Config()
	return cfg != nil && (len(cfg.Widgets) > 0 || len(cfg.Schedules) > 0)
}

// ensurePluginTick arms the plugin timer for the next frame change or job,
// unless a tick that comes at least as soon is already outstanding. It is
// only called from the end of Update, so a tick never sits inside a
// caller's tea.Sequence.
func (m *UI) ensurePluginTick() tea.Cmd {
	if !m.hasPluginTimers() {
		return nil
	}
	p := &m.plugins
	now := p.clock()
	if p.epoch.IsZero() {
		p.epoch = now
	}
	m.syncPluginTimers(now)
	next := m.nextPluginFrame(now)
	for _, d := range p.due {
		next = earliest(next, d.at)
	}
	if next.IsZero() {
		return nil
	}
	// A tick that went missing is replaced, as the animation clock does.
	if p.armed && !next.Before(p.tickAt) && now.Before(p.tickAt.Add(animClockLostAfter)) {
		return nil
	}
	delay := min(max(next.Sub(now), 0), pluginTickMax)
	p.gen++
	p.armed, p.tickAt = true, now.Add(delay)
	gen := p.gen
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return pluginTickMsg{gen: gen}
	})
}

// handlePluginTick starts the jobs that are due and moves animations on.
func (m *UI) handlePluginTick(msg pluginTickMsg) tea.Cmd {
	if msg.gen != m.plugins.gen {
		m.markScrollOnly()
		return nil
	}
	m.plugins.armed = false
	now := m.plugins.clock()

	var cmds []tea.Cmd
	for key, t := range m.syncPluginTimers(now) {
		d := m.plugins.due[key]
		if d.at.IsZero() || d.at.After(now) {
			continue
		}
		m.plugins.due[key] = pluginDue{spec: d.spec, at: t.next(now)}
		if m.plugins.running[key] {
			slog.Debug("Skipping plugin job that is still running", "job", key)
			continue
		}
		cmds = append(cmds, m.runPluginJob(key, m.pluginJob(t.job)))
	}

	// The frame cache does not know about widgets, so a new frame needs a
	// full redraw; otherwise a cached frame is still good.
	if m.advancePluginFrames(now) {
		m.invalidateFrames()
	} else {
		m.markScrollOnly()
	}
	return tea.Batch(cmds...)
}

// runPluginJob runs job in the background, marking it running until it
// reports back.
func (m *UI) runPluginJob(key string, job pluginhost.Job) tea.Cmd {
	if m.plugins.running == nil {
		m.plugins.running = make(map[string]bool)
	}
	m.plugins.running[key] = true
	run := m.plugins.run
	if run == nil {
		run = pluginhost.Run
	}
	return func() tea.Msg {
		return pluginJobDoneMsg{key: key, job: job, result: run(context.Background(), job)}
	}
}

// runPaletteCommand runs the plugin palette command name with the
// arguments the user filled in.
func (m *UI) runPaletteCommand(name string, args map[string]string) tea.Cmd {
	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}
	p, ok := cfg.PaletteCommands[name]
	if !ok || p.Disabled {
		return util.ReportError(fmt.Errorf("palette command %q is not available", name))
	}
	key := pluginJobKey(pluginhost.TriggerPalette, name)
	if m.plugins.running[key] {
		return util.ReportWarn(p.TitleOr(name) + " is still running")
	}
	return m.runPluginJob(key, m.pluginJob(pluginhost.Job{
		Trigger:      pluginhost.TriggerPalette,
		Name:         name,
		Command:      p.Command,
		Prompt:       p.Prompt,
		Params:       args,
		Env:          p.Env,
		Source:       p.Source,
		PromptSource: p.PromptSource,
		Timeout:      p.TimeoutDuration(),
	}))
}

// handlePluginJobDone applies what a finished job did: its output becomes a
// widget's text, its calls back into Crush take effect in order, and a
// failure is reported.
func (m *UI) handlePluginJobDone(msg pluginJobDoneMsg) tea.Cmd {
	delete(m.plugins.running, msg.key)
	job, res := msg.job, msg.result
	if job.Trigger == pluginhost.TriggerWidget && m.stalePluginWidgetRun(msg.key, job) {
		return nil
	}

	var cmds []tea.Cmd
	relayout := false
	switch {
	case job.Trigger == pluginhost.TriggerWidget && res.Err == nil:
		relayout = m.setPluginWidgetText(job.Name, res.Output)
	case job.Trigger == pluginhost.TriggerWidget:
		// A widget refreshes often: keep its last text and log the
		// failure rather than flash an error on every run.
		slog.Warn("Plugin widget command failed", "widget", job.Name, "error", res.Err)
	case res.Err != nil:
		cmds = append(cmds, util.ReportError(fmt.Errorf("%s %s: %w", pluginTriggerLabel(job.Trigger), job.Name, res.Err)))
	}

	for _, action := range res.Actions {
		switch a := action.(type) {
		case pluginhost.Prompt:
			if job.Trigger == pluginhost.TriggerWidget {
				// A widget may refresh every second, and a prompt each
				// time would flood the agent; prompts come from
				// schedules and palette commands.
				slog.Warn("Ignoring a prompt sent from a plugin widget", "widget", job.Name)
				continue
			}
			cmds = append(cmds, m.sendMessage(a.Text))
		case pluginhost.Notify:
			cmds = append(cmds, util.CmdHandler(util.InfoMsg{Type: pluginInfoType(a.Level), Msg: a.Text}))
		case pluginhost.SetWidget:
			if a.Clear {
				relayout = m.clearPluginWidgetText(a.Name) || relayout
			} else {
				relayout = m.setPluginWidgetText(a.Name, a.Text) || relayout
			}
		}
	}

	if relayout {
		m.updateLayoutAndSize()
		m.invalidateFrames()
	}
	return tea.Batch(cmds...)
}

// stalePluginWidgetRun reports whether a widget's command run belongs to a
// config that changed while it ran. Its result is then dropped and, if the
// widget still has a command, that command runs next: a widget without an
// interval would otherwise never show what its new command prints.
func (m *UI) stalePluginWidgetRun(key string, job pluginhost.Job) bool {
	cfg := m.com.Config()
	if cfg != nil {
		if w, ok := cfg.Widgets[job.Name]; ok && !w.Disabled && w.Command == job.Command {
			return false
		}
	}
	if d, ok := m.plugins.due[key]; ok {
		m.plugins.due[key] = pluginDue{spec: d.spec, at: m.plugins.clock()}
	}
	return true
}

// setPluginWidgetText makes a widget show text instead of its frames and
// reports whether that changed anything. Text for a widget nothing declares
// is ignored.
func (m *UI) setPluginWidgetText(name, text string) bool {
	if cfg := m.com.Config(); cfg == nil || !hasWidget(cfg.Widgets, name) {
		slog.Debug("Ignoring text for an undeclared plugin widget", "widget", name)
		return false
	}
	text = capLines(text)
	if old, ok := m.plugins.text[name]; ok && old == text {
		return false
	}
	if m.plugins.text == nil {
		m.plugins.text = make(map[string]string)
	}
	m.plugins.text[name] = text
	return true
}

// clearPluginWidgetText hands a widget back to its frames and reports
// whether it was showing text.
func (m *UI) clearPluginWidgetText(name string) bool {
	_, ok := m.plugins.text[name]
	delete(m.plugins.text, name)
	return ok
}

// pluginTriggerLabel names a trigger for an error message.
func pluginTriggerLabel(trigger pluginhost.Trigger) string {
	switch trigger {
	case pluginhost.TriggerPalette:
		return "Palette command"
	case pluginhost.TriggerSchedule:
		return "Schedule"
	case pluginhost.TriggerWidget:
		return "Widget"
	default:
		return string(trigger)
	}
}

// pluginInfoType maps a notification level to the status bar's styles.
func pluginInfoType(level pluginhost.Level) util.InfoType {
	switch level {
	case pluginhost.LevelSuccess:
		return util.InfoTypeSuccess
	case pluginhost.LevelWarn:
		return util.InfoTypeWarn
	case pluginhost.LevelError:
		return util.InfoTypeError
	default:
		return util.InfoTypeInfo
	}
}

// paletteCustomCommands returns the user's custom commands followed by the
// palette commands plugins declare, read from the live config so a reload
// shows up the next time the palette opens.
func (m *UI) paletteCustomCommands() []commands.CustomCommand {
	cfg := m.com.Config()
	if cfg == nil || len(cfg.PaletteCommands) == 0 {
		return m.customCommands
	}
	return append(slices.Clone(m.customCommands), commands.FromPalette(cfg.PaletteCommands)...)
}
