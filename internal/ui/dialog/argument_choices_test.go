package dialog

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

var (
	down = tea.KeyPressMsg{Code: tea.KeyDown}
	up   = tea.KeyPressMsg{Code: tea.KeyUp}
	tab  = tea.KeyPressMsg{Code: tea.KeyTab}
)

// run passes what cmd returns back to the dialog, as the UI does, and returns
// the messages for the user.
func run(d Dialog, cmd tea.Cmd) (messages []string) {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, cmd := range msg {
			messages = append(messages, run(d, cmd)...)
		}
	case util.InfoMsg:
		return []string{msg.Msg}
	default:
		d.HandleMsg(msg)
	}
	return messages
}

// press sends keys to the dialog and returns the last action, unless that
// only was a command.
func press(d Dialog, keys ...tea.KeyPressMsg) (action Action, messages []string) {
	for _, k := range keys {
		action = d.HandleMsg(k)
		if cmd, ok := action.(ActionCmd); ok {
			action, messages = nil, append(messages, run(d, cmd.Cmd)...)
		}
	}
	return action, messages
}

func typeAll(d Dialog, text string) {
	for _, r := range text {
		press(d, keyMsg(r))
	}
}

func values(action Action) map[string]string {
	run, _ := action.(ActionRunPluginCommand)
	return run.Args
}

func deployDialog(t *testing.T, known map[string]string, args ...lua.CommandArg) *Arguments {
	t.Helper()
	command := lua.Command{Name: "deploy", Description: "Ship the branch", Args: args}
	a, cmd := NewPluginArguments(newPickerTestCommon(), ActionRunPluginCommand{Command: command}, known, func(_ context.Context, arg, typed string) []string {
		if typed == "x" {
			return nil
		}
		return []string{arg + ":" + typed + "1", arg + ":" + typed + "2"}
	})
	run(a, cmd)
	return a
}

var (
	envArg    = lua.CommandArg{Name: "environment", Required: true, Choices: []string{"staging", "production", "europe", "us-east", "canary", "preview", "local"}}
	sizeArg   = lua.CommandArg{Name: "size", Choices: []string{"small", "big"}}
	branchArg = lua.CommandArg{Name: "branch", Required: true, Suggests: true}
	noteArg   = lua.CommandArg{Name: "note", Description: "For the release notes"}
)

func TestArgumentChoices(t *testing.T) {
	t.Parallel()
	a := deployDialog(t, nil, envArg)
	text := strings.Join(drawFits(t, a, 80, 24), "\n")
	require.Contains(t, text, "Ship the branch")
	require.Contains(t, text, "staging")
	require.Contains(t, text, "preview")
	require.NotContains(t, text, "local", "a long list scrolls")
	require.Contains(t, text, "┃")
	require.Contains(t, text, "↑/↓ choose")

	action, _ := press(a, enter)
	require.Equal(t, map[string]string{"environment": "staging"}, values(action), "the first one is a good guess for what must be picked")

	a = deployDialog(t, nil, envArg)
	action, _ = press(a, down, enter)
	require.Equal(t, map[string]string{"environment": "production"}, values(action))

	a = deployDialog(t, nil, envArg)
	press(a, up)
	require.Contains(t, strings.Join(drawFits(t, a, 80, 24), "\n"), "local", "the last one, by going up from the first")
	action, _ = press(a, enter)
	require.Equal(t, map[string]string{"environment": "local"}, values(action))

	a = deployDialog(t, nil, envArg)
	rows := len(drawArguments(a, 80, 24))
	typeAll(a, "can")
	text = strings.Join(drawFits(t, a, 80, 24), "\n")
	require.Contains(t, text, "canary")
	require.NotContains(t, text, "staging")
	require.Len(t, drawArguments(a, 80, 24), rows, "the dialog must not jump while the user types")
	action, _ = press(a, enter)
	require.Equal(t, map[string]string{"environment": "canary"}, values(action))
}

func TestArgumentChoicesAreTheOnlyValues(t *testing.T) {
	t.Parallel()
	a := deployDialog(t, map[string]string{"environment": "nowhere"}, envArg, noteArg)
	require.Contains(t, strings.Join(drawFits(t, a, 80, 24), "\n"), "No matches.")
	press(a, tab)
	action, messages := press(a, enter)
	require.Nil(t, action)
	require.Equal(t, []string{`"nowhere" is not one of the choices for environment`}, messages)
	require.Zero(t, a.focused, "the field to correct has the focus")

	for range "nowhere" {
		press(a, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	action, _ = press(a, tab, enter)
	require.Nil(t, action, "nothing was picked")
	press(a, tab)
	typeAll(a, "prod")
	action, _ = press(a, tab, enter)
	require.Equal(t, map[string]string{"environment": "production", "note": ""}, values(action))
}

func TestOptionalArgumentChoices(t *testing.T) {
	t.Parallel()
	a := deployDialog(t, nil, sizeArg)
	action, _ := press(a, enter)
	require.Equal(t, map[string]string{"size": ""}, values(action), "nothing is picked unless the user does")
	a = deployDialog(t, nil, sizeArg)
	action, _ = press(a, down, enter)
	require.Equal(t, map[string]string{"size": "small"}, values(action))
	a = deployDialog(t, nil, sizeArg)
	action, _ = press(a, down, down, down, enter)
	require.Equal(t, map[string]string{"size": ""}, values(action), "past the last one is none again")

	// Coming back to a field shows all of its choices.
	a = deployDialog(t, nil, sizeArg, noteArg)
	press(a, down, down, tab, tab)
	require.Equal(t, "big", a.inputs[0].Value())
	text := strings.Join(drawFits(t, a, 80, 24), "\n")
	require.Contains(t, text, "small")
	action, _ = press(a, up, tab, enter)
	require.Equal(t, map[string]string{"size": "small", "note": ""}, values(action))
}

func TestArgumentSuggestions(t *testing.T) {
	t.Parallel()
	a := deployDialog(t, nil, branchArg)
	require.Contains(t, strings.Join(drawFits(t, a, 80, 24), "\n"), "branch:1")
	typeAll(a, "fix")
	require.Contains(t, strings.Join(drawFits(t, a, 80, 24), "\n"), "branch:fix2")
	action, _ := press(a, enter)
	require.Equal(t, map[string]string{"branch": "fix"}, values(action), "suggestions are just that")

	a = deployDialog(t, nil, branchArg)
	typeAll(a, "fix")
	action, _ = press(a, down, down, enter)
	require.Equal(t, map[string]string{"branch": "branch:fix2"}, values(action))

	a = deployDialog(t, nil, branchArg, noteArg)
	typeAll(a, "x")
	drawFits(t, a, 80, 24)
	press(a, down)
	require.Equal(t, 1, a.focused, "without choices the arrows go to the other fields")

	// An answer to what was typed before is too late.
	a = deployDialog(t, nil, branchArg)
	late := a.HandleMsg(keyMsg('a')).(ActionCmd)
	press(a, keyMsg('b'))
	run(a, late.Cmd)
	require.Equal(t, []string{"branch:ab1", "branch:ab2"}, a.choices[0].shown)
}

func TestKnownArguments(t *testing.T) {
	t.Parallel()
	a := deployDialog(t, map[string]string{"note": "hi"}, noteArg, envArg)
	require.Equal(t, 1, a.focused, "the first field that needs something")
	action, _ := press(a, enter)
	require.Equal(t, map[string]string{"note": "hi", "environment": "staging"}, values(action))
}

func TestArgumentChoicesFitTheScreen(t *testing.T) {
	t.Parallel()
	for _, w := range []int{100, 60, 34} {
		for h := 30; h >= 8; h -= 2 {
			for focused := range 4 {
				a := deployDialog(t, nil, envArg, sizeArg, branchArg, noteArg)
				run(a, a.focusInput(focused))
				lines := drawFits(t, a, w, h)
				require.Contains(t, strings.Join(lines, "\n"), "> ", fmt.Sprintf("%dx%d, field %d", w, h, focused))
			}
		}
	}
}
