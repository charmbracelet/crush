package dialog

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newScrollbarModels(onboarding bool) *Models {
	sty := styles.CharmtonePantera()
	m := &Models{
		com: &common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{
			configuration: &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()},
		}},
		isOnboarding: onboarding, list: NewModelsList(&sty), input: textinput.New(), help: help.New(),
	}
	m.input.SetStyles(sty.TextInput)
	m.input.Focus()
	m.help.Styles = sty.DialogHelpStyles()
	m.keyMap.UpDown = key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "choose"))
	m.keyMap.Next = key.NewBinding(key.WithKeys("down"))
	m.keyMap.Select = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm"))
	group := NewModelGroup(&sty, "Example provider", false)
	for i := range 100 {
		model := catwalk.Model{ID: fmt.Sprintf("model-%02d", i), Name: fmt.Sprintf("Model %02d", i)}
		group.AppendItems(NewModelItem(&sty, catwalk.Provider{ID: "example"}, model, ModelTypeLarge, false))
	}
	m.list.SetGroups(group)
	m.list.SelectFirst()
	m.list.ScrollToTop()
	return m
}

func newPickerMouseFixture(t *testing.T, kind string, count int) (Dialog, *list.List, *listMouse) {
	t.Helper()
	sty := styles.CharmtonePantera()
	com := &common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{configuration: &config.Config{
		Options:   &config.Options{TUI: &config.TUIOptions{}},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}}
	if kind == "models" || kind == "onboarding" {
		m := newScrollbarModels(kind == "onboarding")
		group := m.list.groups[0]
		group.Items = group.Items[:count]
		m.list.SetGroups(group)
		m.list.SelectFirst()
		m.list.ScrollToTop()
		m.list.Focus()
		return m, m.list.List, &m.mouse
	}
	items := make([]list.FilterableItem, count)
	switch kind {
	case "reasoning":
		r := &Reasoning{com: com, list: list.NewFilterableList(), help: help.New(), input: textinput.New()}
		r.input.Focus()
		r.keyMap.Next = key.NewBinding(key.WithKeys("down"))
		r.keyMap.Select = key.NewBinding(key.WithKeys("enter"))
		for i := range items {
			items[i] = &ReasoningItem{Versioned: list.NewVersioned(), title: fmt.Sprintf("Effort %02d", i), effort: fmt.Sprint(i), t: &sty}
		}
		r.list.SetItems(items...)
		r.list.SetSelected(0)
		r.list.ScrollToSelected()
		r.list.Focus()
		return r, r.list.List, &r.mouse
	case "commands":
		c, err := NewCommands(com, "", false, false, false, false, nil, nil)
		require.NoError(t, err)
		// Avoid the intentional size-triggered system-command rebuild.
		c.windowWidth, c.windowHeight = 90, 35
		for i := range items {
			items[i] = NewCommandItem(&sty, fmt.Sprint(i), fmt.Sprintf("Command %02d", i), "", ActionOpenDialog{DialogID: fmt.Sprint(i)})
		}
		c.list.SetItems(items...)
		return c, c.list.List, &c.mouse
	case "notifications":
		n := NewNotifications(com)
		for i := range items {
			items[i] = &NotificationItem{Versioned: list.NewVersioned(), style: NotificationStyle{ID: fmt.Sprint(i), Title: fmt.Sprintf("Notification %02d", i)}, t: &sty}
		}
		n.list.SetItems(items...)
		n.list.SetSelected(0)
		return n, n.list.List, &n.mouse
	}
	t.Fatalf("unsupported picker %q", kind)
	return nil, nil, nil
}

func pickerLabel(kind string, index int) string {
	prefix := map[string]string{"models": "Model", "onboarding": "Model", "reasoning": "Effort", "commands": "Command", "notifications": "Notification"}[kind]
	return fmt.Sprintf("%s %02d", prefix, index)
}

// requirePickerPaint requires label, and the cell on either side of it, to
// be painted in style's colours.
func requirePickerPaint(t *testing.T, scr uv.ScreenBuffer, label string, style lipgloss.Style) {
	t.Helper()
	point := paintedTextPoint(t, scr, label)
	width := ansi.StringWidth(label)
	for x := point.X; x < point.X+width; x++ {
		cell := scr.CellAt(x, point.Y)
		require.NotNil(t, cell)
		require.Equal(t, color.RGBAModel.Convert(style.GetBackground()), color.RGBAModel.Convert(cell.Style.Bg), "background of %q at %d", label, x)
		require.Equal(t, color.RGBAModel.Convert(style.GetForeground()), color.RGBAModel.Convert(cell.Style.Fg), "foreground of %q at %d", label, x)
	}
	for _, x := range []int{point.X - 1, point.X + width} {
		cell := scr.CellAt(x, point.Y)
		require.NotNil(t, cell)
		require.Equal(t, color.RGBAModel.Convert(style.GetBackground()), color.RGBAModel.Convert(cell.Style.Bg), "padding beside %q", label)
	}
}

// TestModalHoverAndClick checks the desktop hover model in every modal
// with rows, cards or slots under the pointer.
func TestModalHoverAndClick(t *testing.T) {
	t.Parallel()
	picker := func(kind string) func(*testing.T) Dialog {
		return func(t *testing.T) Dialog {
			d, _, _ := newPickerMouseFixture(t, kind, 3)
			return d
		}
	}
	for _, test := range []struct {
		name  string
		build func(*testing.T) Dialog
		// labels are painted on the first two rows, and the keyboard cursor
		// starts on the first.
		labels [2]string
		// enter is whether Enter reports the cursor row without changing it,
		// and click whether a click acts like Enter on the row it lands on.
		enter, click bool
	}{
		{"models", picker("models"), [2]string{"Model 00", "Model 01"}, true, true},
		{"onboarding", picker("onboarding"), [2]string{"Model 00", "Model 01"}, true, true},
		{"reasoning", picker("reasoning"), [2]string{"Effort 00", "Effort 01"}, true, true},
		{"commands", picker("commands"), [2]string{"Command 00", "Command 01"}, true, true},
		{"notifications", picker("notifications"), [2]string{"Notification 00", "Notification 01"}, true, true},
		{"sessions", func(t *testing.T) Dialog {
			return newSessionMouseDialog(t, []session.Session{{ID: "s1", Title: "First"}, {ID: "s2", Title: "Second"}}, "")
		}, [2]string{"First", "Second"}, true, true},
		{"auth", func(*testing.T) Dialog { return newTestAuthMethod() }, [2]string{"ChatGPT Account", "API Key"}, true, true},
		// What a click does in the theme picker is not decided yet.
		{"theme", func(*testing.T) Dialog { return themeMousePicker() }, [2]string{"Alpha", "Bravo"}, true, false},
		{"mcp", func(*testing.T) Dialog {
			return newMCPTogglesForTest([]MCPToggleItem{{Name: "first", Status: "connected"}, {Name: "second", Status: "connected"}})
		}, [2]string{"first", "second"}, false, false},
		{"skills", func(*testing.T) Dialog {
			return newSkillsTogglesForTest([]SkillToggleItem{{Name: "first"}, {Name: "second"}})
		}, [2]string{"first", "second"}, false, false},
		{"theme editor", func(*testing.T) Dialog {
			return NewThemeEditor(testCommon(), "charmtone-panther")
		}, [2]string{"primary", "secondary"}, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			d := test.build(t)
			require.True(t, NewOverlay(d).HandlesHover(), "short lists still need all-motion reporting")
			area := image.Rect(5, 3, 95, 38)
			idle := drawScreen(d, area)
			cursor := paintedTextPoint(t, idle, test.labels[0])
			other := paintedTextPoint(t, idle, test.labels[1])
			style := func(scr uv.ScreenBuffer, p image.Point) uv.Style { return scr.CellAt(p.X, p.Y).Style }
			var cursorEnter Action
			if test.enter {
				cursorEnter = d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
				require.NotNil(t, cursorEnter)
			}

			drag := motionAt(other)
			drag.Button = tea.MouseLeft
			require.Nil(t, d.HandleMsg(drag))
			require.Equal(t, idle.Render(), drawScreen(d, area).Render(), "motion with a held button never hovers")

			require.Nil(t, d.HandleMsg(motionAt(other)), "hover never activates")
			hover := drawScreen(d, area)
			require.Equal(t, sty.HoverColor(style(idle, other).Bg), style(hover, other).Bg, "hover lightens the row")
			require.Equal(t, style(idle, cursor), style(hover, cursor), "hover never moves the cursor")
			// A key that moves nothing still hides the hover.
			if test.enter {
				require.Equal(t, cursorEnter, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "Enter acts on the cursor, not the hover")
			} else {
				d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyF5})
			}
			require.Equal(t, style(idle, other), style(drawScreen(d, area), other), "keys hide the hover")

			d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
			moved := drawScreen(d, area)
			d.HandleMsg(motionAt(other))
			overlap := drawScreen(d, area)
			require.Equal(t, style(moved, other).Fg, style(overlap, other).Fg, "hover over the cursor keeps its colors")
			require.Equal(t, sty.HoverColor(style(moved, other).Bg), style(overlap, other).Bg, "hover over the cursor lightens it")
			if test.click {
				require.Equal(t, cursorEnter, d.HandleMsg(clickAt(cursor)), "one click acts on the row under the pointer")
			}
		})
	}
}

func TestPickerHeadersAndSpacersIgnorePointer(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		build   func() Dialog
		headers []string
		// spacerAbove is the row whose next line is a blank spacer.
		spacerAbove string
	}{
		{"models", func() Dialog {
			m := newScrollbarModels(false)
			first := m.list.groups[0]
			second := NewModelGroup(m.com.Styles, "Second provider", false, first.Items[2])
			first.Items = first.Items[:1]
			m.list.SetGroups(first, second)
			m.list.SelectFirst()
			m.list.ScrollToTop()
			return m
		}, []string{"Example provider", "Second provider"}, "Model 00"},
		{"theme", func() Dialog { return themeMousePicker() }, []string{"System"}, "New Theme..."},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			d := test.build()
			area := image.Rect(5, 3, 95, 38)
			scr := drawScreen(d, area)
			enter := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			spacer := paintedTextPoint(t, scr, test.spacerAbove)
			points := []image.Point{spacer.Add(image.Pt(0, 1))}
			for _, header := range test.headers {
				points = append(points, paintedTextPoint(t, scr, header))
			}
			for _, point := range points {
				require.Nil(t, d.HandleMsg(motionAt(point)))
				require.Equal(t, scr.Render(), drawScreen(d, area).Render(), "headers and spacers do not hover")
				require.Nil(t, d.HandleMsg(clickAt(point)))
				require.Equal(t, enter, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "headers and spacers do not take the cursor")
			}
		})
	}
}

func TestPickerTitleRadios(t *testing.T) {
	// Switching the model type reloads the provider catalog. Keep it on the
	// embedded catalog, never the network or the user's cache, which rules
	// out running in parallel.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	sty := styles.CharmtonePantera()
	c, err := NewCommands(&common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{configuration: &config.Config{
		Options:   &config.Options{TUI: &config.TUIOptions{}},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}}, "", false, false, false, false,
		[]commands.CustomCommand{{ID: "custom", Name: "My Command", Content: "content"}},
		[]commands.MCPPrompt{{ID: "prompt", PromptID: "My Prompt"}},
	)
	require.NoError(t, err)
	m := newScrollbarModels(false)
	m.com.Config().Options = &config.Options{DisableProviderAutoUpdate: true}
	wide := image.Rect(5, 3, 95, 38)
	for _, test := range []struct {
		name   string
		dialog Dialog
		area   image.Rectangle
		labels []string
	}{
		{"commands", c, wide, []string{"User", "MCP", "System"}},
		{"models", m, wide, []string{ModelTypeSmall.String(), ModelTypeLarge.String()}},
		// A narrow title shortens the model type labels.
		{"models narrow", m, image.Rect(5, 3, 50, 38), []string{"Small", "Large"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, label := range test.labels {
				point := paintedTextPoint(t, drawScreen(test.dialog, test.area), label)
				require.Nil(t, test.dialog.HandleMsg(clickAt(point)))
				// The radio glyph sits before its label, padded by one cell.
				radio := drawScreen(test.dialog, test.area).CellAt(point.X-2, point.Y)
				require.Equal(t, styles.RadioOn, radio.Content, "a click on %q selects it", label)
			}
		})
	}
}

func TestPickerResizeKeepsKeyboardSelectionVisible(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"reasoning", "notifications"} {
		for _, wheel := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wheel=%t", kind, wheel), func(t *testing.T) {
				t.Parallel()
				d, _, _ := newPickerMouseFixture(t, kind, 30)
				area := image.Rect(5, 3, 95, 38)
				painted := func(index int) bool {
					return strings.Contains(ansi.Strip(drawScreen(d, area).Render()), pickerLabel(kind, index))
				}
				// Put the cursor on the last painted row.
				last := 0
				for painted(last + 1) {
					last++
				}
				require.Greater(t, last, 2)
				for range last {
					d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
				}
				enter := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
				top := 0
				if wheel {
					point := paintedTextPoint(t, drawScreen(d, area), pickerLabel(kind, last))
					d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: 2})
					top = 2
				}
				area.Max.Y = 13
				d.HandleMsg(tea.WindowSizeMsg{Width: area.Dx(), Height: area.Dy()})
				if wheel {
					require.True(t, painted(top), "shrinking keeps the deliberately scrolled viewport")
					require.False(t, painted(top-1), "shrinking keeps the deliberately scrolled viewport")
				} else {
					require.True(t, painted(last), "shrinking reveals the keyboard selection")
				}
				require.Equal(t, enter, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
			})
		}
	}
}

func TestCommandsSelectionPaint(t *testing.T) {
	t.Parallel()
	d, _, _ := newPickerMouseFixture(t, "commands", 3)
	c, ok := d.(*Commands)
	require.True(t, ok)
	sty := c.com.Styles
	described := NewCommandItem(sty, "1", "Command 01", "Shortcut hint", ActionClose{}).WithDescription("Description row")
	c.list.SetItems(
		NewCommandItem(sty, "0", "Command 00", "", ActionClose{}),
		described,
		NewCommandItem(sty, "2", "Command 02", "", ActionClose{}),
	)
	entry := []string{"Command 01", "Shortcut hint", "Description row"}
	area := image.Rect(5, 3, 95, 38)
	drawScreen(c, area)
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	keyboard := drawScreen(c, area)
	require.Equal(t, c.list.Width(), lipgloss.Width(described.Render(c.list.Width())), "the description fits the row, padding included")
	title := paintedTextPoint(t, keyboard, "Command 01")
	description := paintedTextPoint(t, keyboard, "Description row")
	require.Equal(t, title.Y+1, description.Y, "title and description form one contiguous entry")
	for _, label := range entry {
		requirePickerPaint(t, keyboard, label, sty.Dialog.SelectedItem)
	}
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	idle := drawScreen(c, area)
	require.Nil(t, c.HandleMsg(motionAt(description)))
	hover := drawScreen(c, area)
	for _, label := range entry {
		point := paintedTextPoint(t, hover, label)
		want := sty.HoverColor(idle.CellAt(point.X, point.Y).Style.Bg)
		require.Equal(t, want, hover.CellAt(point.X, point.Y).Style.Bg, "hover covers every line of %q's entry", label)
	}
	next := paintedTextPoint(t, hover, "Command 02")
	require.Equal(t, idle.CellAt(next.X, next.Y).Style, hover.CellAt(next.X, next.Y).Style, "hover stops at the entry's edge")
}

// TestCurrentEntryKeepsAccent checks lists with a current entry: the open
// session, applied model, theme, effort or notification style keeps the
// accent, and the keyboard cursor is neutral beside it.
func TestCurrentEntryKeepsAccent(t *testing.T) {
	// Model rows load the embedded provider catalog, never the network or
	// the user's cache, and the theme list reads only temporary themes.
	// Both rule out running in parallel.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	sty := styles.CharmtonePantera()
	models := func(current config.SelectedModel) func(*testing.T) Dialog {
		return func(t *testing.T) Dialog {
			m := newScrollbarModels(false)
			cfg := m.com.Config()
			cfg.Options = &config.Options{DisableProviderAutoUpdate: true}
			cfg.Models = map[config.SelectedModelType]config.SelectedModel{config.SelectedModelTypeLarge: current}
			cfg.Providers.Set("example", config.ProviderConfig{ID: "example", Name: "Example provider", Models: []catwalk.Model{
				{ID: "large", Name: "Large model"}, {ID: "small", Name: "Small model"},
			}})
			m.list.Focus()
			require.NoError(t, m.setProviderItems())
			return m
		}
	}
	sessions := func(current string) func(*testing.T) Dialog {
		return func(t *testing.T) Dialog {
			return newSessionMouseDialog(t, []session.Session{
				{ID: "s1", Title: "First", UpdatedAt: time.Now().Add(-24 * time.Hour).Unix()},
				{ID: "s2", Title: "Second", UpdatedAt: time.Now().Add(-time.Hour).Unix()},
			}, current)
		}
	}
	withConfig := func(cfg *config.Config) *common.Common {
		return &common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{configuration: cfg}}
	}
	down, up := tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyUp}
	for _, test := range []struct {
		name    string
		build   func(*testing.T) Dialog
		keys    []tea.KeyPressMsg
		accent  []string
		neutral []string
	}{
		{"models/cursor elsewhere", models(config.SelectedModel{Provider: "example", Model: "large"}), []tea.KeyPressMsg{down}, []string{"Large model"}, []string{"Small model"}},
		{"models/filter hides current", models(config.SelectedModel{Provider: "example", Model: "large"}), []tea.KeyPressMsg{keyMsg('s'), keyMsg('m')}, nil, []string{"Small model"}},
		{"models/incomplete current", models(config.SelectedModel{Provider: "example"}), nil, []string{"Large model"}, nil},
		{"notifications", func(*testing.T) Dialog {
			return NewNotifications(withConfig(&config.Config{Options: &config.Options{Notifications: "bell"}}))
		}, []tea.KeyPressMsg{down}, []string{"Bell", "current"}, []string{"Disabled"}},
		{"reasoning", func(t *testing.T) Dialog {
			r, err := NewReasoning(withConfig(&config.Config{
				Agents: map[string]config.Agent{config.AgentCoder: {Model: config.SelectedModelTypeLarge}},
				Models: map[config.SelectedModelType]config.SelectedModel{
					config.SelectedModelTypeLarge: {Provider: "example", Model: "model", ReasoningEffort: "high"},
				},
				Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
					"example": {ID: "example", Models: []catwalk.Model{{ID: "model", Reasoning: catwalk.Reasoning{
						EffortLevels: catwalk.NewEffortLevels("low", "high"), DefaultEffortLevel: "high",
					}}}},
				}),
			}))
			require.NoError(t, err)
			return r
		}, []tea.KeyPressMsg{up}, []string{"High", "current"}, []string{"Low"}},
		{"sessions/cursor elsewhere", sessions("s2"), []tea.KeyPressMsg{up}, []string{"Second", "1h"}, []string{"First"}},
		{"sessions/none open", sessions(""), nil, []string{"First"}, nil},
		{"theme", func(*testing.T) Dialog {
			return NewTheme(withConfig(&config.Config{Options: &config.Options{TUI: &config.TUIOptions{ActiveTheme: "gruvbox-dark"}}}))
		}, []tea.KeyPressMsg{down}, []string{"gruvbox-dark", "current"}, []string{"keanu"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := test.build(t)
			area := image.Rect(0, 0, 100, 45)
			drawScreen(d, area)
			for _, key := range test.keys {
				d.HandleMsg(key)
			}
			scr := drawScreen(d, area)
			for _, label := range test.accent {
				requirePickerPaint(t, scr, label, sty.Dialog.SelectedItem)
			}
			for _, label := range test.neutral {
				requirePickerPaint(t, scr, label, sty.Dialog.NeutralItem)
			}
		})
	}
}

func TestPickerMouseBlurRequiresFocusedDraw(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"models", "reasoning", "commands", "notifications"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d, _, _ := newPickerMouseFixture(t, kind, 3)
			area := image.Rect(5, 3, 95, 38)
			click := clickAt(paintedTextPoint(t, drawScreen(d, area), pickerLabel(kind, 1)))
			d.HandleMsg(tea.BlurMsg{})
			drawScreen(d, area)
			require.Nil(t, d.HandleMsg(click), "covered or unfocused draws must not rearm rows")
			d.HandleMsg(tea.FocusMsg{})
			require.Nil(t, d.HandleMsg(click), "focus requires a fresh visible draw")
			drawScreen(d, area)
			require.NotNil(t, d.HandleMsg(click), "a focused draw rearms clicks")
		})
	}
}
