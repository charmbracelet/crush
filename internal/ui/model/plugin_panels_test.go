package model

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func (w *pluginWorkspace) LSPGetDiagnosticCounts(string) (counts lsp.DiagnosticCounts) {
	return counts
}

func (w *pluginWorkspace) KnownProviders() ([]catwalk.Provider, error) { return nil, nil }

// newPanelUI returns a UI with a plugin, in a session that has something to
// show in every part of the screen.
func newPanelUI(t testing.TB, width, height int, source string) *pluginUI {
	t.Helper()
	p := newPluginUI(t, source)
	p.ws.cfg.Providers.Set("demo", config.ProviderConfig{ID: "demo", Name: "Demo"})
	p.ws.cfg.MCP = config.MCPs{"github": {}, "alerts": {}}
	p.ws.model = workspace.AgentModel{
		CatwalkCfg: catwalk.Model{Name: "Demo Model", ContextWindow: 1000},
		ModelCfg:   config.SelectedModel{Provider: "demo"},
	}
	p.ws.jobs = 1
	p.ws.lspStates = map[string]workspace.LSPClientInfo{"gopls": {Name: "gopls"}}
	p.ws.mcpStates = map[string]mcp.ClientInfo{
		"github": {Name: "github", State: mcp.StateConnected},
		"alerts": {Name: "alerts", State: mcp.StateConnected, Channel: true},
	}
	p.refresh()
	p.session = &session.Session{ID: "s", Title: "Session title", Todos: []session.Todo{
		{Status: session.TodoStatusInProgress, Content: "Write the parser"},
	}}
	setChatMessages(t, p.chat, frameTestItems("line")...)
	p.gitBranch = "main"
	p.skillStates = sidebarTestSkills("some-skill")
	p.sessionFiles = sidebarTestFiles("parser.go")
	p.resize(width, height)
	return p
}

func (p *pluginUI) land() {
	p.session = nil
	p.setState(uiLanding, uiFocusEditor)
}

// work has the agent start on something.
func (p *pluginUI) work() {
	p.t.Helper()
	p.ws.busy.Store(true)
	p.update(agentModelChangedMsg{})
	p.until("noticing that the agent works", p.isAgentBusy)
}

// panelsEverywhere has static views, which show in the first frame.
const panelsEverywhere = `
	local ui = crush.ui
	ui.panel("top", "top one")
	ui.panel("top", { view = { "top two", "more" }, title = "Titled" })
	ui.panel("bottom", { view = "bottom one", border = true, title = "Framed" })
	ui.panel("above_editor", { "above one", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12" })
	ui.panel("below_editor", { view = "below one", height = 3 })
	ui.panel("sidebar", { view = "sidebar one", title = "Side" })
	ui.panel("status", "status left")
	ui.panel("status", { view = "status right", align = "right" })
	ui.panel("landing", { view = "landing one", title = "Landed" })
	ui.panel("overlay", { view = { "overlay one", "2" }, border = true })
	ui.panel("overlay", { view = "wide", width = 500, height = 500, anchor = "center" })
	ui.panel("overlay", { view = "far off", x = 1000, y = -1000 })
`

// Whatever plugins put on the screen and whatever they hide, areas stay on it
// and don't overlap, the input keeps its size, and the chat stays usable.
func TestPanelLayout(t *testing.T) {
	t.Parallel()
	sizes := []image.Point{
		{200, 50},
		{140, 42},
		{120, 30},
		{119, 30},
		{120, 29},
		{100, 30},
		{80, 24},
		{80, 16},
		{60, 20},
		{40, 12},
		{200, 8},
		{20, 60},
		{12, 6},
		{3, 3},
		{1, 1},
	}
	states := map[string]func(p *pluginUI){
		"chat":        func(*pluginUI) {},
		"landing":     (*pluginUI).land,
		"details":     func(p *pluginUI) { p.detailsOpen = true },
		"long prompt": func(p *pluginUI) { p.textarea.SetValue(strings.Repeat("line\n", 20)) },
		"full help":   func(p *pluginUI) { p.status.ToggleHelp() },
		"open pills":  func(p *pluginUI) { p.pillsExpanded = true },
		"no todos":    func(p *pluginUI) { p.session.Todos = nil },
		"question": func(p *pluginUI) {
			p.activeInline = dialog.NewQuestionForm(p.com.Styles, question.Request{Questions: []question.Question{{
				ID: "q", Type: question.TypeMultiChoice, Text: "Which ones?",
				Choices: []question.Choice{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Bravo"}, {ID: "c", Label: "Charlie"}},
			}}})
		},
		"with message": func(p *pluginUI) { p.status.Show(util.InfoMsg{Msg: strings.Repeat("message ", 50)}) },
	}
	hidden := map[string]string{
		"nothing": ``,
		"some":    `ui.hide { "logo", "help", "pills", "editor.icon", "sidebar.files" }`,
		"all":     `ui.hide { "logo", "help", "pills", "editor.icon", "sidebar", "header", "landing" }`,
	}
	for hides, hide := range hidden {
		for state, enter := range states {
			t.Run(state+" hiding "+hides, func(t *testing.T) {
				t.Parallel()
				bare := newPanelUI(t, 140, 42, `local ui = crush.ui `+hide)
				full := newPanelUI(t, 140, 42, panelsEverywhere+hide)
				enter(bare)
				enter(full)
				for _, size := range sizes {
					bare.resize(size.X, size.Y)
					full.resize(size.X, size.Y)
					checkPanelLayout(t, full, bare.layout, full.shown)
				}
			})
		}
	}
}

func checkPanelLayout(t *testing.T, p *pluginUI, bare uiLayout, frame string) {
	t.Helper()
	at := fmt.Sprintf("%dx%d", p.width, p.height)
	screen := image.Rect(0, 0, p.width, p.height)
	areas := map[string]image.Rectangle{
		"main": p.layout.main, "editor": p.layout.editor, "pills": p.layout.pills,
		"sidebar": p.layout.sidebar, "header": p.layout.header, "status": p.layout.status,
	}
	stacked := 0
	for i, panel := range p.pluginScreen.panels {
		if panel.rows == 0 {
			require.True(t, panel.visible.Empty(), "%s: panel %d", at, i)
			continue
		}
		switch panel.Region {
		case lua.RegionSidebar:
			// Part of the sidebar, or of the details.
			require.True(t, panel.visible.In(screen), "%s: panel %d at %v", at, i, panel.visible)
			continue
		case lua.RegionOverlay:
			require.True(t, panel.area.In(p.layout.main), "%s: overlay %d at %v leaves the chat %v", at, i, panel.area, p.layout.main)
			continue
		case lua.RegionStatus:
			require.LessOrEqual(t, bare.status.Dx()/2, p.layout.status.Dx()+3, "%s: room for the help", at)
		case lua.RegionLanding:
		default:
			stacked += panel.rows
		}
		require.Equal(t, panel.rows, panel.area.Dy(), "%s: panel %d", at, i)
		areas[fmt.Sprintf("panel %d (%s)", i, panel.Region)] = panel.area
	}
	require.LessOrEqual(t, stacked, p.height/panelShare, at)

	// Crush's own layout reaches past the edges of tiny terminals.
	usable := p.width >= 20 && p.height >= 12
	for name, area := range areas {
		if area.Empty() || !usable && !strings.HasPrefix(name, "panel") {
			continue
		}
		require.True(t, area.In(screen), "%s: %s at %v leaves the screen", at, name, area)
		for other, otherArea := range areas {
			if name < other && (usable || strings.HasPrefix(other, "panel") && strings.HasPrefix(name, "panel")) {
				require.False(t, area.Overlaps(otherArea), "%s: %s at %v overlaps %s at %v", at, name, area, other, otherArea)
			}
		}
	}
	if bare.main.Dy() >= panelMinChat {
		require.Equal(t, bare.editor.Dy(), p.layout.editor.Dy(), "%s: the input keeps its size", at)
		require.Equal(t, bare.pills.Dy(), p.layout.pills.Dy(), "%s: the pills keep their size", at)
	}
	if bare.sidebar.Empty() == p.layout.sidebar.Empty() {
		require.Equal(t, bare.editor.Dx(), p.layout.editor.Dx(), "%s: the input keeps its size", at)
	}
	least := panelMinChat
	if p.state == uiLanding {
		least = panelMinLanding
		if p.hides("landing") {
			least = 0
		}
	}
	// Segments bring back the status line if a plugin hid the help.
	statusRows := p.layout.status.Dy() - bare.status.Dy()
	require.GreaterOrEqual(t, p.layout.main.Dy(), min(bare.main.Dy()-statusRows, least), "%s: the chat stays usable", at)

	lines := strings.Split(frame, "\n")
	require.LessOrEqual(t, len(lines), p.height, at)
	for _, line := range lines {
		require.LessOrEqual(t, ansi.StringWidth(line), p.width, at)
	}
	for _, panel := range p.pluginScreen.panels {
		covered := p.isCompact && p.detailsOpen && panel.area.Overlaps(p.layout.sessionDetails)
		if panel.rows == 0 || panel.Region == lua.RegionSidebar || panel.Region == lua.RegionOverlay || covered {
			continue
		}
		text, view := panel.content, panel.viewArea()
		if panel.Region == lua.RegionStatus {
			text = panel.text
		}
		text, _, _ = strings.Cut(ansi.Strip(text), "\n")
		require.Equal(t, text, ansi.Cut(lines[view.Min.Y], view.Min.X, view.Min.X+ansi.StringWidth(text)),
			"%s: the %s panel is where the layout says", at, panel.Region)
	}
}

func TestSharePanelRows(t *testing.T) {
	t.Parallel()
	framed := func(want int) *pluginPanel {
		return &pluginPanel{Panel: &lua.Panel{Border: true}, want: want}
	}
	plain := func(want int) *pluginPanel { return &pluginPanel{Panel: &lua.Panel{}, want: want} }
	for name, tc := range map[string]struct {
		panels []*pluginPanel
		rows   int
		want   []int
	}{
		"room for all":                 {[]*pluginPanel{plain(2), plain(1), framed(4)}, 9, []int{2, 1, 4}},
		"long ones give way":           {[]*pluginPanel{plain(20), plain(1), plain(3)}, 8, []int{4, 1, 3}},
		"the first gets the odd row":   {[]*pluginPanel{plain(20), plain(20)}, 5, []int{3, 2}},
		"frames need three rows":       {[]*pluginPanel{framed(9), plain(9)}, 5, []int{4, 1}},
		"the last ones are left out":   {[]*pluginPanel{plain(1), plain(1), plain(1)}, 2, []int{1, 1, 0}},
		"what fits comes before order": {[]*pluginPanel{plain(1), framed(3), plain(1)}, 2, []int{1, 0, 1}},
		"no room":                      {[]*pluginPanel{plain(1)}, -4, []int{0}},
	} {
		sharePanelRows(tc.panels, tc.rows)
		var got []int
		for _, p := range tc.panels {
			got = append(got, p.rows)
		}
		require.Equal(t, tc.want, got, name)
	}
}

// chatRows are the rows of the chat on screen.
func (p *pluginUI) chatRows(frame string) []string {
	return strings.Split(frame, "\n")[p.layout.main.Min.Y:p.layout.main.Max.Y]
}

// The layout follows a panel that grows and shrinks, and the chat stays
// where the user reads.
func TestPanelHeightFollowsItsContent(t *testing.T) {
	t.Parallel()
	for _, region := range []string{"top", "bottom", "above_editor", "below_editor"} {
		t.Run(region, func(t *testing.T) {
			t.Parallel()
			p := newPanelUI(t, 140, 42, fmt.Sprintf(`
				local lines = 1
				crush.ui.panel(%q, function()
					local list = {}
					for i = 1, lines do list[i] = "row " .. i .. " of " .. lines end
					return list
				end)
				crush.on("set.lines", function(ev) lines = ev.n end)
			`, region))
			p.session.Todos = nil
			p.updateLayoutAndSize()
			p.chat.ScrollToBottom()
			editor := p.layout.editor.Dy()
			rows := func(n int) string {
				t.Helper()
				before := p.layout.main.Dy() + p.pluginScreen.panels[0].rows
				p.emit("set.lines", lua.Event{"n": n})
				frame := p.shows(fmt.Sprintf("row %d of %d", n, n))
				require.Equal(t, n, p.pluginScreen.panels[0].rows)
				require.Equal(t, before, p.layout.main.Dy()+n, "the chat gives and gets the rows")
				require.Equal(t, editor, p.layout.editor.Dy())
				return frame
			}
			p.shows("row 1 of 1")
			for _, n := range []int{5, 2, 9, 1} {
				frame := rows(n)
				require.True(t, p.chat.Follow())
				chat := p.chatRows(frame)
				require.Contains(t, chat[len(chat)-1], "line 199", "at the bottom it stays at the bottom")
			}

			// Scrolled up, the rows that were on screen don't move.
			p.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 5, Y: 10}, DeltaY: -50})
			before := strings.Split(p.screen(), "\n")
			y := findPainted(t, strings.Join(before[15:], "\n"), "line").Y + 15
			reading := func(lines []string) string { return strings.TrimSpace(ansi.Truncate(lines[y], 30, "")) }
			for _, n := range []int{5, 3, 9, 1, 2, 4, 1} {
				after := strings.Split(rows(n), "\n")
				require.False(t, p.chat.Follow())
				require.Equal(t, reading(before), reading(after))
			}
			require.Equal(t, before, strings.Split(p.screen(), "\n"))
		})
	}
}

// At its top, the chat stays there when a panel appears above it.
func TestTopOfTheChatStaysOnScreen(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 100, 30, `
		local panel
		crush.on("panel.add", function() panel = crush.ui.panel("top", { "one", "two" }) end)
		crush.on("panel.remove", function() panel.remove() end)
	`)
	p.chat.ScrollToTop()
	require.Contains(t, p.chatRows(p.screen())[0], "line 0")
	p.emit("panel.add", nil)
	require.Contains(t, p.chatRows(p.shows("two"))[0], "line 0")
	p.emit("panel.remove", nil)
	frame := p.showsNo("two")
	require.Contains(t, p.chatRows(frame)[0], "line 0")
}

// A frame that is kept for scrolling must not outlive what a panel showed.
func TestPanelChangesWhileScrolling(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		local n = 0
		crush.ui.panel("top", function() return "count " .. n end)
		crush.ui.panel("sidebar", function() return "aside " .. n end)
		crush.ui.panel("overlay", function() return "above " .. n end)
		crush.ui.panel("status", function() return "small " .. n end)
		crush.on("count.up", function() n = n + 1 end)
	`)
	wheel := func(lines float64) {
		p.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 5, Y: 10}, DeltaY: lines})
	}
	for n := range 5 {
		// Frames for all these positions are kept from before the change.
		p.until("drawing it at all positions", func() bool {
			shown := 0
			for _, lines := range []float64{-3, 3, -3, 3} {
				wheel(lines)
				frame := p.screen()
				for _, text := range []string{"count", "aside", "above", "small"} {
					shown += strings.Count(frame, fmt.Sprintf("%s %d", text, n))
				}
			}
			return shown == 16
		})
		hits := p.frames.hits
		for _, lines := range []float64{-3, 3, -3, 3} {
			wheel(lines)
			viewChecked(t, p.UI, "scrolling")
		}
		require.Equal(t, hits+4, p.frames.hits, "frames are reused between the changes")
		p.emit("count.up", nil)
	}
}

// The width a view gets is that of its region, and the height is 0 unless the
// plugin fixed it. On a short screen a fixed height becomes less, and the view
// knows.
func TestViewsKnowTheirSize(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		local function size(name) return function(w, h) return name .. "=" .. w .. "x" .. h end end
		for _, region in ipairs { "top", "above_editor", "sidebar" } do crush.ui.panel(region, size(region)) end
		crush.ui.panel("bottom", { view = size("bottom"), height = 9, border = true })
		crush.ui.panel("overlay", { view = size("overlay"), width = 30, height = 5 })
		crush.ui.panel("top", { view = size("big"), min_width = 100, min_height = 40 })
	`)
	p.shows("top=140x0", "above_editor=106x0", "sidebar=29x0", "bottom=136x7", "overlay=30x5", "big=140x0")
	p.session.Todos = nil
	p.resize(80, 24)
	p.shows("top=80x0", "above_editor=78x0", "bottom=76x", "overlay=30x")
	p.showsNo("bottom=76x7") // A third of 24 rows is for all of them.
	p.showsNo("big=")

	// Asking for another height in every frame would redraw the view forever.
	p.settle()
}

// What the user can't get to is not drawn, which must not change what they can.
func TestLongPanels(t *testing.T) {
	t.Parallel()
	const items = `
		local items = {}
		for i = 1, 10000 do items[i] = "item " .. i end
		items[900] = "item 900 is the widest"
		`
	p := newPanelUI(t, 140, 42, items+`crush.ui.panel("sidebar", { view = crush.ui.list(items), after = "channels" })`)
	p.sidebarOffset = p.sidebarMaxOffsetVal
	require.Contains(t, p.screen(), "item 1000")
	require.Equal(t, panelMaxRows, p.pluginScreen.panels[0].rows)

	p = newPanelUI(t, 140, 42, items+`crush.ui.panel("above_editor", { view = crush.ui.list(items), max_height = 4 })`)
	require.Contains(t, p.shown, "item 4")
	require.NotContains(t, p.shown, "item 5")
	require.Equal(t, 4, p.pluginScreen.panels[0].block.Visible)

	p = newPanelUI(t, 140, 42, items+`crush.ui.panel("top", { view = crush.ui.list(items, { selected = 5000 }), height = 5 })`)
	require.Contains(t, p.shown, "item 5000")
	require.Equal(t, 5, p.pluginScreen.panels[0].rows)

	p = newPanelUI(t, 140, 42, items+`crush.ui.panel("overlay", crush.ui.list(items))`)
	require.Equal(t, len("  item 900 is the widest"), p.pluginScreen.panels[0].area.Dx())
}

func TestVisibleRowsOfPanels(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		panel lua.Panel
		want  int
	}{
		"no more than the screen":        {lua.Panel{Region: lua.RegionTop}, 42},
		"the sidebar scrolls":            {lua.Panel{Region: lua.RegionSidebar}, panelMaxRows},
		"no more than it may have":       {lua.Panel{Region: lua.RegionSidebar, MaxHeight: 9}, 9},
		"without the frame":              {lua.Panel{Region: lua.RegionBottom, MaxHeight: 9, Border: true}, 7},
		"at least one":                   {lua.Panel{Region: lua.RegionBottom, MaxHeight: 1, Border: true}, 1},
		"an overlay of a width":          {lua.Panel{Region: lua.RegionOverlay, Width: 20}, 42},
		"an overlay as wide as its view": {lua.Panel{Region: lua.RegionOverlay, MaxHeight: 9}, panelMaxRows},
	} {
		require.Equal(t, tc.want, (&pluginPanel{Panel: &tc.panel}).visibleRows(42), name)
	}
}

// However often plugins change something, that leads to 60 frames a second at
// most. The last change always shows.
func TestPluginsCauseSixtyFramesASecond(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		local n, busy = 0, true
		crush.ui.panel("status", function() return "n = " .. n end)
		crush.on("loop.start", function()
			while busy do
				n = n + 1
				crush.ui.panel("top", "comes and goes").remove()
				crush.sleep(0)
			end
			n = "the last"
		end)
		crush.on("loop.stop", function() busy = false end)`)
	p.settle()
	start, frames := time.Now(), 0
	done := p.fire(t.Context(), "loop.start", nil)
	for time.Since(start) < time.Second/2 || frames < 2 {
		select {
		case msg := <-p.msgs:
			switch msg.(type) {
			case pluginRedrawMsg, pluginsChangedMsg:
				frames++
			}
			p.update(msg)
		case <-time.After(time.Millisecond):
		}
	}
	// One of them may be from before.
	require.LessOrEqual(t, frames, int(time.Since(start)/pluginFrame)+2)
	p.emit("loop.stop", nil)
	p.result(done)
	p.shows("n = the last")
}

func TestPanelsComeAndGo(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		local ui, handles = crush.ui, {}
		crush.on("panels.add", function()
			for _, region in ipairs { "top", "bottom", "above_editor", "below_editor", "sidebar", "status", "overlay" } do
				handles[#handles + 1] = ui.panel(region, "in " .. region)
			end
			handles[#handles + 1] = ui.hide { "logo", "help", "pills" }
		end)
		crush.on("panels.remove", function() for _, handle in ipairs(handles) do handle.remove() end handles = {} end)
	`)
	bare, layout := p.screen(), p.layout
	shown := []string{"in top", "in bottom", "in above_editor", "in below_editor", "in sidebar", "in status", "in overlay"}
	back := func() bool { return p.shown == bare }

	p.emit("panels.add", nil)
	p.shows(shown...)
	p.showsNo("Write the parser")
	p.emit("panels.remove", nil)
	p.until("taking it all back", back)
	require.Equal(t, layout, p.layout)

	p.emit("panels.add", nil)
	p.shows(shown...)
	p.plugins.SetEnabled(t.Context(), "test", false)
	p.until("taking it all back", back)
	require.Equal(t, layout, p.layout, "nothing is left of a plugin that unloads")
}

func TestPanelsStayDuringAReload(t *testing.T) {
	p := newPanelUI(t, 140, 42, `
		crush.sleep(0.05)
		crush.ui.panel("top", "panel on top")
		crush.ui.hide("help")`)
	before := p.shows("panel on top")
	p.eachFrame = func() {
		require.Equal(t, before, p.shown)
		go p.send(pluginsChangedMsg{}) // The UI looks at the plugins all the time.
	}
	p.update(pluginsChangedMsg{})
	p.await("loading the plugin again", func() { p.plugins.Reload(context.Background()) })
}

func TestPanelOrder(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 48, `
		local ui = crush.ui
		ui.panel("top", { view = "last", order = 10 })
		ui.panel("top", "second")
		ui.panel("top", "third")
		ui.panel("top", { view = "first", order = -1 })
		ui.panel("status", { view = "right 2", align = "right" })
		ui.panel("status", { view = "left 1" })
		ui.panel("status", { view = "right 1", align = "right", order = -1 })
		ui.panel("status", { view = "left 2" })
		ui.panel("sidebar", { view = "x", title = "By default" })
		ui.panel("sidebar", { view = "x", title = "At the end", after = "channels" })
		ui.panel("sidebar", { view = "x", title = "At the start", before = "session" })
		ui.panel("sidebar", { view = "x", title = "After LSPs", after = "lsp" })
		ui.panel("sidebar", { view = "x", title = "Even before", before = "session", order = -1 })
	`)
	lines := strings.Split(p.screen(), "\n")
	for i, want := range []string{"first", "second", "third", "last"} {
		require.True(t, strings.HasPrefix(lines[i], want), lines[i])
	}
	status := lines[p.layout.status.Min.Y]
	require.True(t, strings.HasPrefix(status, " left 1  left 2  "), status)
	require.True(t, strings.HasSuffix(status, "  right 1  right 2"), status)
	require.Less(t, strings.Index(status, "right 2"), p.layout.sidebar.Min.X)

	var order []string
	for line := range strings.SplitSeq(ansi.Strip(p.sidebarContent), "\n") {
		if title, _, ok := strings.Cut(line, " ──"); ok {
			order = append(order, title)
		} else if strings.Contains(line, "Session title") {
			order = append(order, "Session")
		}
	}
	require.Equal(t, []string{
		"Even before", "At the start", "Session", "By default", "Modified Files", "LSPs", "After LSPs", "MCPs", "Skills", "Channels", "At the end",
	}, order)
}

// hideableParts are the names that crush.ui.hide knows, as it lists them.
func hideableParts(t *testing.T) []string {
	t.Helper()
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `crush.ui.hide("?")`}, lua.Options{}, nil)
	_, list, ok := strings.Cut(m.Plugins()[0].Err.Error(), "the parts are ")
	require.True(t, ok)
	return strings.FieldsFunc(strings.ReplaceAll(strings.TrimSuffix(list, ")"), " and ", ", "), func(r rune) bool { return r == ',' || r == ' ' })
}

// Every part that a plugin can hide goes away somewhere, and comes back just
// as it was.
func TestHiddenParts(t *testing.T) {
	t.Parallel()
	parts := hideableParts(t)
	require.Contains(t, parts, "sidebar.channels")
	for _, part := range parts {
		t.Run(part, func(t *testing.T) {
			t.Parallel()
			hidden := false
			for state, enter := range map[string]func(p *pluginUI){
				"landing": (*pluginUI).land,
				"chat":    func(p *pluginUI) {},
				"compact": func(p *pluginUI) { p.resize(100, 40) },
				"details": func(p *pluginUI) { p.resize(100, 40); p.detailsOpen = true },
			} {
				p := newPanelUI(t, 140, 48, fmt.Sprintf(`
					crush.on("hide.it", function() crush.ui.hide(%[1]q) end)
					crush.on("show.it", function() crush.ui.show(%[1]q) end)
				`, part))
				enter(p)
				before := p.screen()
				p.emit("hide.it", nil)
				p.until("hiding it", func() bool { return p.pluginScreen.hidden.Has(part) })
				if after := p.screen(); after != before {
					hidden = true
					require.True(t, p.layout.main.Dx() >= 60 && p.layout.main.Dy() >= 10, state)
				}
				p.emit("show.it", nil)
				p.until("showing it", func() bool { return !p.pluginScreen.hidden.Has(part) })
				require.Equal(t, before, p.screen(), state)
			}
			require.True(t, hidden, "hiding %s changes nothing", part)
		})
	}
}

// The space of what is hidden goes to the others.
func TestHiddenPartsMakeRoom(t *testing.T) {
	t.Parallel()
	bare := newPanelUI(t, 140, 48, ``)
	hiding := func(source string) *pluginUI { return newPanelUI(t, 140, 48, source) }

	p := hiding(`crush.ui.hide("sidebar")`)
	require.Equal(t, bare.layout.main.Dx()+32, p.layout.main.Dx())
	require.Equal(t, bare.layout.editor.Dx()+32, p.layout.editor.Dx())
	require.Zero(t, p.layout.sidebar)
	require.NotContains(t, p.screen(), "Session title")
	p.focus = uiFocusSidebar
	p.screen()
	require.Equal(t, uiFocusMain, p.focus, "what is not there can't keep the focus")

	p = hiding(`crush.ui.hide("help")`)
	require.Equal(t, bare.layout.main.Dy()+1, p.layout.main.Dy())
	require.NotContains(t, p.screen(), "NORMAL")
	p.status.Show(util.InfoMsg{Msg: "Still here"})
	require.Contains(t, strings.Split(p.screen(), "\n")[47], "Still here", "messages show without the help")

	p = hiding(`crush.ui.hide("pills")`)
	require.Greater(t, p.layout.main.Dy(), bare.layout.main.Dy())

	p = hiding(`crush.ui.hide("editor.icon")`)
	require.Equal(t, 3, findPainted(t, p.screen(), "Ready!").X, "as far in as the text of the chat")
	width := p.textarea.Width()
	p.typeText("!ls")
	require.Contains(t, p.screen(), "  !  ls", "the shell mode still shows")
	require.Equal(t, width-2, p.textarea.Width())

	p = hiding(`crush.ui.hide("sidebar.logo")`)
	bare.screen()
	p.screen()
	require.Equal(t, bare.sidebarContentHeight+lipgloss.Height(bare.sidebarDrawLogo), p.sidebarContentHeight)

	bare.resize(100, 30)
	p = hiding(`crush.ui.hide("header")`)
	p.resize(100, 30)
	require.Equal(t, bare.layout.main.Dy()+2, p.layout.main.Dy())

	bare.land()
	p = hiding(`crush.ui.hide("landing")`)
	p.resize(100, 30)
	p.land()
	require.Equal(t, bare.layout.main.Dy()+5, p.layout.main.Dy())
	require.Empty(t, strings.TrimSpace(strings.Join(p.chatRows(p.screen()), "")))
}

// A panel in the place of a part that is hidden replaces it.
func TestPanelsReplaceHiddenParts(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		crush.ui.hide { "sidebar", "help" }
		crush.ui.panel("sidebar", "my sidebar")
		crush.ui.panel("bottom", "my footer")
	`)
	frame := p.shows("my sidebar", "my footer")
	require.Equal(t, 31, p.layout.sidebar.Dx())
	at := findPainted(t, frame, "my sidebar")
	require.Equal(t, p.layout.sidebar.Min, at, "it is all there is in the sidebar")
	require.Equal(t, image.Pt(0, 41), findPainted(t, frame, "my footer"))
	require.NotContains(t, frame, "Session title")
	require.NotContains(t, frame, "tab")

	// A start screen of its own can have it all.
	p = newPanelUI(t, 100, 30, `
		crush.ui.hide("landing")
		local rows = {}
		for i = 1, 100 do rows[i] = "row " .. i end
		crush.ui.panel("landing", rows)
	`)
	p.land()
	frame = p.screen()
	require.Equal(t, image.Pt(2, 1), findPainted(t, frame, "row 1"))
	require.Equal(t, p.layout.editor.Min.Y-1, findPainted(t, frame, "row 22").Y)

	// A segment of the status line keeps the line.
	p = newPanelUI(t, 140, 42, `crush.ui.hide("help") crush.ui.panel("status", "my status")`)
	require.Equal(t, image.Pt(1, 40), findPainted(t, p.screen(), "my status"))
}

// Compact mode has the panels of the sidebar in its details, in columns like
// Crush's own sections.
func TestDetailsShowSidebarPanels(t *testing.T) {
	t.Parallel()
	for _, size := range []image.Point{{100, 30}, {80, 24}, {119, 50}} {
		p := newPanelUI(t, size.X, size.Y, `
			local something
			crush.ui.panel("sidebar", { view = { "one", "two" }, title = "Deploys",
				on_click = function(x, y) crush.notify("clicked " .. x .. "," .. y) end })
			crush.ui.panel("sidebar", { view = function() return something end, title = "Sometimes" })
			crush.ui.panel("sidebar", { view = "x", title = "Third", after = "skills" })
			crush.ui.panel("sidebar", { view = "x", title = "Fourth", after = "skills", border = true })
			crush.on("some.thing", function(ev) something = ev.text end)
		`)
		p.detailsOpen = true
		frame := p.shows("Deploys", "Modified Files", "LSPs", "MCPs", "Skills", "Third", "Fourth")
		require.NotContains(t, frame, "Sometimes", "nothing to show, no column")
		require.Equal(t, findPainted(t, frame, "Deploys").Y, findPainted(t, frame, "Modified Files").Y)
		require.Greater(t, findPainted(t, frame, "Fourth").Y, findPainted(t, frame, "LSPs").Y, "a second row keeps the columns wide")

		p.emit("some.thing", lua.Event{"text": "text"})
		p.shows("Sometimes", "Fourth")
		p.emit("some.thing", nil)
		p.until("leaving it out again", func() bool { return p.shown == frame })

		at := findPainted(t, frame, "two")
		p.click(at.X+1, at.Y, tea.MouseLeft)
		p.shows("clicked 2,2")
	}
}

// Whether a panel shows something decides how wide the columns of the details
// are. A view for which the width decides whether it shows something must not
// be asked for two of them by turns, forever.
func TestDetailsWithViewsThatDependOnTheWidth(t *testing.T) {
	t.Parallel()
	const wide, narrow = `
		crush.ui.panel("sidebar", function(w) if w >= 22 then return "wide enough" end end)`, `
		crush.ui.panel("sidebar", function(w) if w < 22 then return "narrow enough" end end)`
	open := func(t *testing.T, size image.Point, source string) *pluginUI {
		p := newPanelUI(t, size.X, size.Y, source)
		p.detailsOpen = true
		p.resize(size.X, size.Y)
		p.settle()
		return p
	}
	headings := func(t *testing.T, frame string) string {
		return strings.Split(frame, "\n")[findPainted(t, frame, "Modified Files").Y]
	}
	for name, source := range map[string]string{"wide": wide, "narrow": narrow, "either": wide + narrow} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, size := range []image.Point{{118, 29}, {110, 29}, {100, 30}, {80, 24}} {
				if frame := open(t, size, source).shown; !strings.Contains(frame, "enough") {
					require.Equal(t, headings(t, open(t, size, "").shown), headings(t, frame), "a panel that shows nothing takes no room")
				}
			}
		})
	}
}

func TestPanelClicks(t *testing.T) {
	t.Parallel()
	source := `
		local ui = crush.ui
		local function click(name) return function(x, y, button) crush.notify(name .. " " .. x .. "," .. y .. " " .. button) end end
		ui.panel("top", { view = { "top one", "top two" }, title = "Title", on_click = click("top") })
		ui.panel("above_editor", { view = { "framed one", "framed two" }, border = true, on_click = click("framed") })
		ui.panel("status", { view = "segment", align = "right", on_click = click("segment") })
		ui.panel("sidebar", { view = { "aside one", "aside two" }, before = "files", on_click = click("aside") })
		ui.panel("overlay", { view = { "over one", "over two" }, border = true, on_click = click("over") })
		ui.panel("overlay", { view = "deaf", anchor = "left", width = 20 })
	`
	for text, want := range map[string]string{
		"top two": "top 1,2", "framed two": "framed 1,2", "segment": "segment 1,1", "aside two": "aside 1,2", "over one": "over 1,1",
	} {
		for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight, tea.MouseMiddle} {
			p := newPanelUI(t, 140, 42, source)
			at := findPainted(t, p.screen(), text)
			p.click(at.X, at.Y, button)
			p.shows(want + " " + button.String())
			require.Equal(t, uiFocusEditor, p.focus, text)
		}
	}

	// The title and the border count as next to the view.
	for text, want := range map[string]string{"Title": "top 1,0", "Framed": "framed 2,0"} {
		p := newPanelUI(t, 140, 42, strings.Replace(source, `"framed two" }, border`, `"framed two" }, title = "Framed", border`, 1))
		at := findPainted(t, p.screen(), text)
		p.click(at.X, at.Y, tea.MouseLeft)
		p.shows(want)
		if text == "Framed" {
			p.click(at.X-3, at.Y+3, tea.MouseLeft)
			p.shows("framed 0,3")
		}
	}

	// Of a sidebar that is scrolled, the part on screen counts.
	p := newPanelUI(t, 140, 42, source+`ui.panel("sidebar", { view = function(w) return "tall" end, height = 60, after = "channels" })`)
	p.shows("aside two")
	p.sidebarOffset = 4
	at := findPainted(t, p.screen(), "aside two")
	p.click(at.X+2, at.Y, tea.MouseLeft)
	p.shows("aside 3,2 left")
	at = findPainted(t, p.screen(), "Modified Files")
	p.click(at.X, at.Y, tea.MouseLeft)
	require.Equal(t, uiFocusSidebar, p.focus, "elsewhere, the sidebar takes the focus")
}

// What is behind a panel does not notice a click on it, whether the plugin
// wants to know or not.
func TestClicksDontReachWhatIsBehindAPanel(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `crush.ui.panel("overlay", { view = "over the chat", anchor = "left", width = 30, height = 5, border = true })`)
	at := findPainted(t, p.screen(), "over the chat")
	drag := func(from image.Point) {
		p.Update(tea.MouseClickMsg{X: from.X, Y: from.Y, Button: tea.MouseLeft})
		p.Update(tea.MouseMotionMsg{X: 60, Y: from.Y + 4, Button: tea.MouseLeft})
	}
	for _, on := range []image.Point{at, at.Sub(image.Pt(0, 1)), at.Add(image.Pt(0, 1)), at.Add(image.Pt(0, 2))} {
		drag(on)
		require.False(t, p.chat.HasHighlight(), "a click at %v selects the text behind", on)
		require.Equal(t, uiFocusEditor, p.focus)
		p.Update(tea.MouseReleaseMsg{X: 60, Y: on.Y + 4, Button: tea.MouseLeft})
	}

	// Above it, the chat works as ever.
	drag(findPainted(t, p.screen(), "line"))
	require.True(t, p.chat.HasHighlight())
	p.chat.ClearMouse()

	// Under a dialog, the dialog has the mouse.
	p.dialog.OpenDialog(stubDialog{})
	require.False(t, p.clickPanel(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft}))
}

// Dragging from a panel must not scroll the chat, which dragging a selection
// past its edges does.
func TestDraggingFromAPanelDoesNotScroll(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `crush.ui.panel("top", { "one", "two", "three" }) crush.ui.panel("above_editor", "above")`)
	p.chat.ScrollBy(-50)
	p.screen()
	offset := p.chat.Offset()
	for _, y := range []int{0, p.layout.editor.Min.Y - 1} {
		p.Update(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
		p.Update(tea.MouseMotionMsg{X: 6, Y: y, Button: tea.MouseLeft})
		p.Update(tea.MouseReleaseMsg{X: 6, Y: y, Button: tea.MouseLeft})
		require.Equal(t, offset, p.chat.Offset())
	}
	p.Update(tea.MouseClickMsg{X: 5, Y: findPainted(t, p.screen(), "line").Y, Button: tea.MouseLeft})
	p.Update(tea.MouseMotionMsg{X: 5, Y: 3, Button: tea.MouseLeft})
	require.Less(t, p.chat.Offset(), offset, "the edge is where the chat starts, below the panel")
}

func TestOverlays(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		for _, anchor in ipairs { "top_left", "top", "top_right", "left", "center", "right", "bottom_left", "bottom", "bottom_right" } do
			crush.ui.panel("overlay", { view = "<" .. anchor .. ">", anchor = anchor })
		end
		crush.ui.panel("overlay", { view = "moved", x = 3, y = 4 })
		crush.ui.panel("overlay", { view = "from the right", anchor = "top_right", x = -2, y = 2 })
	`)
	frame := p.screen()
	main := p.layout.main
	main.Max.X-- // The scrollbar stays visible.
	at := func(text string) image.Rectangle {
		start := findPainted(t, frame, text)
		return image.Rectangle{Min: start, Max: start.Add(image.Pt(len(text), 1))}
	}
	require.Equal(t, main.Min, at("<top_left>").Min)
	require.Equal(t, main.Max, at("<bottom_right>").Max)
	require.Equal(t, image.Pt(main.Max.X, main.Min.Y+1), at("<top_right>").Max)
	require.Equal(t, image.Pt(main.Min.X, main.Max.Y-1), at("<bottom_left>").Min)
	for _, text := range []string{"<top>", "<center>", "<bottom>"} {
		middle := at(text)
		require.InDelta(t, middle.Min.X-main.Min.X, main.Max.X-middle.Max.X, 1, text)
	}
	require.Equal(t, at("<left>").Min.Y, at("<right>").Min.Y)
	require.InDelta(t, main.Min.Y+main.Dy()/2, at("<center>").Min.Y, 1)
	require.Equal(t, main.Min.Add(image.Pt(3, 4)), at("moved").Min)
	require.Equal(t, image.Pt(main.Max.X-2, main.Min.Y+3), at("from the right").Max)
}

// Where there is no width to fill, a background or a border ends with what is
// in it.
func TestPanelsAsWideAsWhatTheyShow(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		crush.ui.panel("status", crush.ui.text(" main ", { bg = "info" }))
		crush.ui.panel("overlay", crush.ui.box("done"))
	`)
	p.screen()
	var widths []int
	for _, panel := range p.pluginScreen.panels {
		widths = append(widths, panel.area.Dx())
	}
	require.Equal(t, []int{6, 8}, widths)
}

func TestOverlaysAreBelowDialogs(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		crush.ui.panel("overlay", { view = string.rep(string.rep("#", 50) .. "\n", 16), anchor = "center" })
	`)
	p.dialog.OpenDialog(dialog.NewQuit(p.com, 0))
	frame := p.screen()
	require.Contains(t, frame, "Are you sure you want to quit?")
	question := strings.Split(frame, "\n")[findPainted(t, frame, "Are you sure").Y]
	require.Contains(t, question, "###", "the panel stays while a dialog is open")
	require.Contains(t, question, "│ Are you sure you want to quit? │")
}

// The docked terminal keeps its size as well, and the panels move out of its
// way.
func TestPanelsAroundTheTerminal(t *testing.T) {
	t.Parallel()
	for _, size := range []image.Point{{140, 42}, {100, 30}, {80, 24}} {
		bare := newPanelUI(t, size.X, size.Y, ``)
		p := newPanelUI(t, size.X, size.Y, panelsEverywhere)
		for _, u := range []*UI{bare.UI, p.UI} {
			u.activeTerminal = &activeTerminalSession{}
			u.updateLayoutAndSize()
		}
		require.Equal(t, bare.layout.terminal.Dy(), p.layout.terminal.Dy())
		areas := []image.Rectangle{p.layout.main, p.layout.terminal, p.layout.pills, p.layout.editor}
		for _, panel := range p.pluginScreen.panels {
			if panel.rows > 0 && panel.Region != lua.RegionOverlay && panel.Region != lua.RegionSidebar {
				areas = append(areas, panel.area)
			}
		}
		for i, area := range areas {
			for _, other := range areas[i+1:] {
				require.False(t, area.Overlaps(other), "%v: %v overlaps %v", size, area, other)
			}
		}
		require.False(t, p.clickPanel(tea.MouseClickMsg{X: 5, Y: p.layout.terminal.Min.Y, Button: tea.MouseLeft}))
	}
}

// The screens that set Crush up are not for plugins.
func TestPanelsStayOutOfTheSetup(t *testing.T) {
	t.Parallel()
	bare := newPanelUI(t, 100, 30, ``)
	p := newPanelUI(t, 100, 30, panelsEverywhere+`ui.hide { "logo", "help", "landing" }`)
	for _, state := range []uiState{uiOnboarding, uiInitialize} {
		bare.setState(state, uiFocusEditor)
		p.setState(state, uiFocusEditor)
		require.Equal(t, bare.screen(), p.screen())
	}
}

// A plugin that fails may have been meant to add the only provider. The user
// has to see that although the setup is at the bottom of the screen too.
func TestMessagesDuringTheSetup(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 80, 24, ``)
	p.setState(uiOnboarding, uiFocusEditor)
	require.Nil(t, p.openModelsDialog())
	want := strings.Split(p.screen(), "\n")
	p.status.Show(util.InfoMsg{Type: util.InfoTypeError, Msg: "Plugin local did not load"})
	got := strings.Split(p.screen(), "\n")
	row := p.layout.status.Min.Y
	require.Contains(t, got[row], " ERROR  Plugin local did not load")
	require.Empty(t, strings.TrimSpace(want[row]), "the message covers nothing")
	want[row] = got[row]
	require.Equal(t, want, got)
}

// Overlays leave some of the chat to read.
func TestLargeOverlayLeavesTheChatReadable(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 140, 42, `
		crush.ui.panel("overlay", { view = string.rep("wide ", 100), width = 1000, height = 1000 })
		crush.ui.panel("overlay", { view = "tall", width = 10, height = 1000, anchor = "left" })
	`)
	p.screen()
	wide, tall := p.pluginScreen.panels[0].area, p.pluginScreen.panels[1].area
	require.Equal(t, image.Pt(p.layout.main.Dx()-1, p.layout.main.Dy()/2), wide.Size())
	require.Equal(t, image.Pt(10, p.layout.main.Dy()), tall.Size())
}

func TestStatusPanelsStandNextToMessages(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 80, 24, `
		crush.ui.panel("status", { "12:30", "never seen" })
		crush.ui.panel("status", { view = string.rep("long ", 50), align = "right" })
		crush.ui.panel("status", "no room")
	`)
	line := func() string { return strings.Split(p.screen(), "\n")[p.layout.status.Min.Y] }
	require.Contains(t, line(), " 12:30   ▼ NORMAL")
	p.status.Show(util.InfoMsg{Type: util.InfoTypeError, Msg: strings.Repeat("message ", 20)})
	got := line()
	require.True(t, strings.HasPrefix(got, " 12:30 "), got)
	require.Contains(t, got, "message message")
	require.Contains(t, got, "…   long long")
	require.NotContains(t, p.screen(), "never seen")
	require.NotContains(t, p.screen(), "no room")
	require.GreaterOrEqual(t, p.layout.status.Dx(), 36)

	// The mode menu opens where the badge is now.
	require.Equal(t, 8, p.modeMenuAnchor().X)
}

func TestPlaceholdersOfPlugins(t *testing.T) {
	t.Parallel()
	p := newPanelUI(t, 100, 30, `
		local texts = crush.ui.placeholder { ready = "What are we\n building?", working = { "On it", "On it" } }
		crush.on("texts.remove", function() texts.remove() end)
	`)
	p.Update(neutralMsg{})
	require.Contains(t, p.screen(), "What are we building?")
	p.work()
	require.Contains(t, p.screen(), "On it")
	p.randomizePlaceholders()
	require.Equal(t, "On it", p.workingPlaceholder)

	p.emit("texts.remove", nil)
	p.showsNo("On it")
	require.Contains(t, workingPlaceholders, p.workingPlaceholder)
	require.Contains(t, readyPlaceholders, p.readyPlaceholder)
}

// Not parallel: the look of the animations is the same for all of them.
func TestWorkingLookOfPlugins(t *testing.T) {
	t.Cleanup(func() { anim.SetLook(nil) })
	p := newPanelUI(t, 140, 42, `
		local ui = crush.ui
		crush.on("look.set", function(ev)
			if ev.kind == "frames" then ui.working { frames = { "-", ui.text("++"), "=" }, interval = 0.12 } end
			if ev.kind == "text" then ui.working { text = function(s) return "Busy for " .. math.floor(s / 60) .. " minutes" end } end
			if ev.kind == "both" then ui.working { frames = { "@" }, text = "Pondering" } end
			if ev.kind == "spinner" then ui.working { frames = { ui.spinner { size = 3 } }, text = function() return ui.spinner { "Spinning", size = 9 } end } end
			if ev.kind == "still" then ui.working(false) end
			if ev.kind == "nothing" then ui.working { frames = {}, text = "" } end
			if ev.kind == "reset" then ui.working() end
		end)
	`)
	now := time.Unix(1200, 0) // Three pictures of 0.1 s each start over then.
	p.animClock.now = func() time.Time { return now }
	common.StartTurnAt("s", time.Now().Add(-65*time.Minute-30*time.Second))
	t.Cleanup(func() { common.StopTurn("s") })
	thinking := &message.Message{ID: "m", Role: message.Assistant, Parts: []message.ContentPart{message.ReasoningContent{Thinking: "hm"}}}
	item := chat.NewAssistantMessageItem(p.com.Styles, thinking)
	setChatMessages(t, p.chat, item, chat.NewPendingAssistantItem(p.com.Styles, "s"))
	p.pending = pendingTurn{sessionID: "s"}
	p.work()

	tick := func() string {
		p.Update(animTickMsg{gen: p.animClock.gen})
		return p.screen()
	}
	look := func(kind string, want ...string) string {
		t.Helper()
		p.emit("look.set", lua.Event{"kind": kind})
		p.until("showing "+kind, func() bool {
			frame := tick()
			if len(want) == 0 {
				return !strings.Contains(frame, "Thinking")
			}
			return strings.Contains(frame, want[0])
		})
		return tick()
	}

	frame := look("frames", "-  Thinking 1h 5m") // All pictures are as wide as the widest.
	require.Contains(t, frame, "-  To-Do", "the todos spin the same way")
	for _, want := range []string{"-  ", "++ ", "++ ", "=  ", "=  ", "-  ", "-  "} {
		now = now.Add(anim.FrameInterval())
		require.Contains(t, tick(), want+"Thinking 1h 5m", "0.12 s are two ticks")
	}

	frame = look("text", "Busy for 65 minutes")
	require.NotContains(t, frame, "Thinking")
	require.NotContains(t, frame, "1h 5m")

	frame = look("both", "@ Pondering")
	require.NotContains(t, frame, "1h 5m")

	// A spinner in the look does not have that look, or drawing it would
	// never end.
	frame = look("spinner", " Spinning")
	require.Regexp(t, `\S{3} \S{9} Spinning`, frame)

	frame = look("still", " Thinking 1h 5m...")
	require.Contains(t, frame, styles.SpinnerIcon+" To-Do")
	now = now.Add(time.Second / 2)
	require.Equal(t, frame, tick())

	look("nothing")
	frame = look("reset", "Thinking 1h 5m")
	require.NotContains(t, frame, "1h 5m...")
	_, custom := anim.LookFrame()
	require.False(t, custom)

	look("both", "@ Pondering")
	p.plugins.SetEnabled(t.Context(), "test", false)
	p.until("spinning as ever", func() bool { _, custom := anim.LookFrame(); return !custom })
}

// Whatever a plugin comes up with, the screen stays in one piece.
func TestPanelsWithGarbage(t *testing.T) {
	t.Parallel()
	for name, view := range map[string]string{
		"nothing":         `nil`,
		"empty":           `""`,
		"empty list":      `{}`,
		"wide characters": `string.rep("漢", 500)`,
		"many lines":      `string.rep("line\n", 3000)`,
		"a long line":     `string.rep("x", 5000)`,
		"invalid UTF-8":   `"\255\254 text \200"`,
		"emoji":           `string.rep("👨‍👩‍👧‍👦", 100)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPanelUI(t, 140, 42, `
				local garbage = `+view+`
				for _, region in ipairs { "top", "bottom", "above_editor", "below_editor", "sidebar", "status", "landing", "overlay" } do
					crush.ui.panel(region, garbage)
					crush.ui.panel(region, function() return garbage end)
					if region ~= "status" then
						crush.ui.panel(region, { view = garbage, border = true, title = type(garbage) == "string" and garbage or nil, height = 7 })
					end
				end`)
			bare := newPanelUI(t, 140, 42, ``)
			for _, size := range []image.Point{{140, 42}, {80, 24}, {5, 5}, {0, 0}} {
				for _, landing := range []bool{false, true} {
					p.resize(size.X, size.Y)
					p.setState(uiChat, uiFocusEditor)
					if landing {
						p.setState(uiLanding, uiFocusEditor)
					}
					bare.setState(p.state, uiFocusEditor)
					bare.resize(size.X, size.Y)
					lines := strings.Split(p.screen(), "\n")
					require.LessOrEqual(t, len(lines), max(size.Y, 1))
					for _, line := range lines {
						require.LessOrEqual(t, ansi.StringWidth(line), size.X)
					}
					require.Equal(t, bare.layout.editor.Size(), p.layout.editor.Size())
				}
			}
		})
	}
}

func BenchmarkViewWithPanels(b *testing.B) {
	for name, source := range map[string]string{"none": ``, "everywhere": panelsEverywhere} {
		b.Run(name, func(b *testing.B) {
			p := newPanelUI(b, 140, 42, source)
			p.View()
			b.ReportAllocs()
			for b.Loop() {
				p.beginFrameUpdate()
				p.View()
			}
		})
	}
}
