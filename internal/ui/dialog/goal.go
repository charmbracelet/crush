package dialog

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const GoalID = "goal"

type (
	ActionGoalEdit struct{}
	ActionGoalSave struct {
		ID, Objective string
		Resume        bool
	}
)

type GoalDialog struct {
	com             *common.Common
	help            help.Model
	input           textinput.Model
	current         *goal.Goal
	writing, resume bool
	selected        int
}

func NewGoal(com *common.Common, g *goal.Goal) *GoalDialog {
	d := &GoalDialog{com: com, current: g, writing: g == nil, help: help.New(), input: textinput.New()}
	d.help.Styles = com.Styles.DialogHelpStyles()
	d.input.SetStyles(com.Styles.TextInput)
	d.input.Placeholder = "What should Crush accomplish?"
	d.input.SetVirtualCursor(false)
	d.input.Focus()
	return d
}

func (d *GoalDialog) Edit(value string, resume bool) {
	d.writing = true
	d.resume = resume
	d.input.SetValue(value)
	d.input.CursorEnd()
}

func (d *GoalDialog) ID() string { return GoalID }

func (d *GoalDialog) choices() []string {
	switch d.current.Status {
	case goal.GoalActive:
		return []string{"Pause", "Edit", "Clear"}
	case goal.GoalPaused:
		return []string{"Resume", "Edit", "Clear"}
	default:
		return []string{"New Goal", "Clear"}
	}
}

func (d *GoalDialog) HandleMsg(msg tea.Msg) Action {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if key.Matches(k, CloseKey) {
			if d.writing && d.resume {
				return ActionGoalResume{}
			}
			return ActionClose{}
		}
		if !d.writing {
			choices := d.choices()
			switch k.String() {
			case "up", "k":
				d.selected = (d.selected + len(choices) - 1) % len(choices)
			case "down", "j":
				d.selected = (d.selected + 1) % len(choices)
			case "enter":
				switch choices[d.selected] {
				case "Pause":
					return ActionGoalPause{}
				case "Resume":
					return ActionGoalResume{}
				case "Clear":
					return ActionGoalClear{}
				case "Edit":
					return ActionGoalEdit{}
				case "New Goal":
					d.current = nil
					d.writing = true
				}
			}
			return nil
		}
		if k.String() == "enter" {
			value := strings.TrimSpace(d.input.Value())
			if value == "" {
				return nil
			}
			a := ActionGoalSave{Objective: value, Resume: d.resume}
			if d.current != nil {
				a.ID = d.current.GoalID
			}
			return a
		}
	}
	if d.writing {
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		if cmd != nil {
			return ActionCmd{cmd}
		}
	}
	return nil
}

func (d *GoalDialog) ShortHelp() []key.Binding {
	label := "select"
	if d.writing {
		label = "start"
		if d.current != nil {
			label = "save"
		}
	}
	enter := key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", label))
	if d.writing {
		return dialogHelp(enter, cancelKey)
	}
	return dialogHelp(enter, CloseKey, upDownKey("navigate"))
}

func (d *GoalDialog) FullHelp() [][]key.Binding { return [][]key.Binding{d.ShortHelp()} }

func (d *GoalDialog) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	width := max(0, min(defaultDialogMaxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	inner := width - t.Dialog.View.GetHorizontalFrameSize()
	if inner < 4 || area.Dy() < 3 {
		return nil
	}
	rc := NewRenderContext(t, width)
	rc.Help = renderDialogHelp(t, &d.help, d, inner)
	var cur *tea.Cursor
	if d.writing {
		rc.Title = "New Goal"
		if d.current != nil {
			rc.Title = "Edit Goal"
		}
		sizeDialogInput(t, &d.input, inner)
		rc.AddPart(t.Dialog.InputPrompt.Render(d.input.View()))
		cur = InputCursor(t, d.input.Cursor())
		note := "YOLO · No permission prompts in this session while active."
		if area.Dy()-rc.ChromeHeight() < 3 {
			note = "YOLO · No prompts"
		}
		rc.AddPart(clampDialogLines(t.Dialog.SecondaryText.Width(inner).Render(note), area.Dy()-rc.ChromeHeight()))
	} else {
		g := d.current
		rc.Title = "Goal"
		elapsed := time.Duration(g.ActiveSeconds) * time.Second
		if g.Status == goal.GoalActive {
			elapsed += max(0, time.Since(g.UpdatedAt))
		}
		status := map[goal.GoalStatus]string{goal.GoalActive: "Active · YOLO", goal.GoalPaused: "Paused", goal.GoalComplete: "✓ Complete"}[g.Status]
		rc.TitleInfo = t.Pills.GoalElapsedTime.Render(" " + status + " · " + elapsed.Truncate(time.Second).String())
		var rows []string
		for i, item := range d.choices() {
			row := "  " + item
			if i == d.selected {
				row = t.Dialog.TitleAccent.Render("> " + item)
			}
			rows = append(rows, " "+ansi.Truncate(row, inner-2, "…"))
		}
		body := ansi.Hardwrap(ansi.Strip(g.Objective), inner-2, true)
		lines := area.Dy() - rc.ChromeHeight() - len(rows) - rc.Gap
		if lines > 0 {
			rc.AddPart(" " + strings.ReplaceAll(clampDialogLines(body, lines), "\n", "\n "))
			if lines > strings.Count(body, "\n")+1 {
				rc.AddPart(" ")
			}
		}
		rc.AddPart(strings.Join(rows, "\n"))
	}
	if rc.ChromeHeight() > area.Dy() {
		rc.Help = ""
	}
	if rc.ChromeHeight() > area.Dy() {
		rc.Title = ""
		cur = nil
	}
	view := rc.Render()
	DrawCenterCursor(scr, area, view, cur)
	return cur
}

// Sync keeps a live menu up to date without overwriting an unsaved draft.
func (d *GoalDialog) Sync(g *goal.Goal) bool {
	if g == nil {
		return false
	}
	if d.writing {
		return d.current != nil && d.current.GoalID == g.GoalID && g.Status == goal.GoalPaused
	}
	if d.current.Status != g.Status || d.current.GoalID != g.GoalID {
		d.selected = 0
	}
	d.current = g
	return true
}
