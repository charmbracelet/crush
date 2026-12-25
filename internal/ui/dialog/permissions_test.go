package dialog

import (
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newTestPermissions(t *testing.T) *Permissions {
	t.Helper()
	return newTestPermissionsWithDanger(t, "")
}

// newTestPermissionsWithDanger builds a dialog for a request flagged with
// the given danger reason. An empty reason means an ordinary request.
func newTestPermissionsWithDanger(t *testing.T, danger string) *Permissions {
	t.Helper()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}
	perm := permission.PermissionRequest{
		ID:         "perm-test",
		ToolCallID: "tool-call-test",
		ToolName:   "bash",
		Danger:     danger,
	}
	return NewPermissions(com, perm)
}

// TestPermissions_ActionKeysResolve verifies that action keys produce the
// correct permission response.
func TestPermissions_ActionKeysResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key    tea.KeyPressMsg
		action PermissionAction
	}{
		{keyMsg('a'), PermissionAllow},
		{keyMsg('A'), PermissionAllow},
		{keyMsg('d'), PermissionDeny},
		{keyMsg('D'), PermissionDeny},
		{keyMsg('s'), PermissionAllowForSession},
		{keyMsg('S'), PermissionAllowForSession},
	}

	for _, tc := range tests {
		p := newTestPermissions(t)
		action := p.HandleMsg(tc.key)
		resp, ok := action.(ActionPermissionResponse)
		require.Truef(t, ok, "key %q should produce ActionPermissionResponse", tc.key.Text)
		require.Equal(t, tc.action, resp.Action)
	}
}

// TestPermissions_NavigationCyclesOptions verifies that tab and arrow keys
// cycle through the three permission options.
func TestPermissions_NavigationCyclesOptions(t *testing.T) {
	t.Parallel()

	p := newTestPermissions(t)
	require.Equal(t, 0, p.selectedOption)

	// Tab cycles forward.
	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, 1, p.selectedOption)

	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, 2, p.selectedOption)

	// Wrap around.
	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, 0, p.selectedOption)

	// Left cycles backward.
	p.HandleMsg(keyMsg('h'))
	require.Equal(t, 2, p.selectedOption)
}

// TestPermissions_EnterConfirmsSelection verifies that enter confirms the
// currently selected option.
func TestPermissions_EnterConfirmsSelection(t *testing.T) {
	t.Parallel()

	p := newTestPermissions(t)
	p.selectedOption = 1 // Allow for session.

	action := p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	resp, ok := action.(ActionPermissionResponse)
	require.True(t, ok)
	require.Equal(t, PermissionAllowForSession, resp.Action)
}

// TestPermissions_DefaultSelectionAvoidsApprovingDangerousRequests verifies
// that an ordinary request starts on Allow while a dangerous one starts on
// Deny, so a reflexive enter refuses instead of approving.
func TestPermissions_DefaultSelectionAvoidsApprovingDangerousRequests(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		danger string
		action PermissionAction
	}{
		{"ordinary request", "", PermissionAllow},
		{"dangerous request", "sudo", PermissionDeny},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := newTestPermissionsWithDanger(t, tc.danger)
			require.Equal(t, optionIndex(tc.action), p.selectedOption)

			// The selection is only meaningful if confirming it lands on
			// the matching action.
			action := p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			resp, ok := action.(ActionPermissionResponse)
			require.True(t, ok)
			require.Equal(t, tc.action, resp.Action)
		})
	}
}

// TestPermissions_CtrlYDoesNotRespond verifies that ctrl+y, the global
// yolo-mode toggle, does not resolve the dialog. Dialogs see keys before
// the global handler, so accepting it here would silently approve whatever
// is on screen.
func TestPermissions_CtrlYDoesNotRespond(t *testing.T) {
	t.Parallel()

	for _, danger := range []string{"", "sudo"} {
		p := newTestPermissionsWithDanger(t, danger)
		action := p.HandleMsg(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
		require.Nil(t, action, "ctrl+y should not resolve the permission dialog")
	}
}

// TestPermissions_DangerousButtonsLookDifferent verifies that the approving
// buttons are styled distinctly on a dangerous request, so the prompt does
// not look identical to a routine one.
func TestPermissions_DangerousButtonsLookDifferent(t *testing.T) {
	t.Parallel()

	ordinary := newTestPermissionsWithDanger(t, "")
	dangerous := newTestPermissionsWithDanger(t, "sudo")

	// Compare the same selection so only the danger styling differs.
	ordinary.selectedOption = optionIndex(PermissionAllow)
	dangerous.selectedOption = optionIndex(PermissionAllow)

	require.NotEqual(t, strings.Join(ordinary.buttonViews(0), "  "), strings.Join(dangerous.buttonViews(0), "  "))
}

// TestPermissions_EscapeDenies verifies that escape denies the request.
func TestPermissions_EscapeDenies(t *testing.T) {
	t.Parallel()

	p := newTestPermissions(t)
	action := p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	resp, ok := action.(ActionPermissionResponse)
	require.True(t, ok)
	require.Equal(t, PermissionDeny, resp.Action)
}

// TestPermissions_TallerViewportClampsOffset verifies that growing the
// dialog's height while scrolled to the bottom does not leave the viewport
// scrolled past the end with blank rows under the content.
func TestPermissions_TallerViewportClampsOffset(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = "line " + strconv.Itoa(i)
	}
	p := NewPermissions(com, permission.PermissionRequest{
		ID:          "perm-test",
		ToolName:    "custom_tool",
		Description: strings.Join(lines, "\n"),
	})

	p.Draw(uv.NewScreenBuffer(250, 25), image.Rect(0, 0, 250, 25))
	p.viewport.GotoBottom()
	p.Draw(uv.NewScreenBuffer(250, 60), image.Rect(0, 0, 250, 60))

	maxOffset := max(0, p.viewport.TotalLineCount()-p.viewport.Height())
	require.LessOrEqual(t, p.viewport.YOffset(), maxOffset)
}

// TestPermissions_BashSessionButtonNamesProgram verifies that the session
// button names the program when its grant covers every call of it, and keeps
// the plain label when the grant is keyed to the exact command.
func TestPermissions_BashSessionButtonNamesProgram(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s}

	buttons := func(program string) string {
		p := NewPermissions(com, permission.PermissionRequest{
			ID:       "perm-test",
			ToolName: tools.BashToolName,
			Params: tools.BashPermissionsParams{
				Command:        "git commit -m x",
				SessionProgram: program,
			},
		})
		return ansi.Strip(strings.Join(p.buttonViews(0), "  "))
	}

	require.Contains(t, buttons("git"), "Allow git for Session")
	require.Contains(t, buttons(""), "Allow for Session")
	require.NotContains(t, buttons(""), "git")
}

// A plugin can take the place of a tool that the dialog draws in its own
// way, and then says in words what it asks for.
func TestPermissions_ReplacedToolShowsItsText(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	for _, name := range []string{tools.BashToolName, tools.EditToolName, tools.WriteToolName, tools.ViewToolName, tools.FetchToolName} {
		p := NewPermissions(com, permission.PermissionRequest{
			ID: "perm-test", ToolName: name, Description: "Run on the server", Params: "where: prod",
		})
		scr := uv.NewScreenBuffer(80, 24)
		p.Draw(scr, scr.Bounds())
		screen := ansi.Strip(scr.Render())
		require.Contains(t, screen, "Run on the server", name)
		require.Contains(t, screen, "where: prod", name)
	}
}

// The tool of an MCP server has nothing to say for itself, but a plugin in its
// place may have a question.
func TestPermissions_ReplacedMCPToolShowsItsQuestion(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	const name = "mcp__db__query"
	draw := func(description string, params any) string {
		p := NewPermissions(com, permission.PermissionRequest{ID: "perm-test", ToolName: name, Description: description, Params: params})
		scr := uv.NewScreenBuffer(80, 24)
		p.Draw(scr, scr.Bounds())
		return ansi.Strip(scr.Render())
	}
	screen := draw(name+"\n\nThis drops the production database. Really?", "sql: drop table users")
	require.Contains(t, screen, "This drops the production database.")
	require.Contains(t, screen, "sql: drop table users")

	screen = draw(tools.MCPToolDescription(name), `{"sql":"select 1"}`)
	require.NotContains(t, screen, "following parameters")
	require.Contains(t, screen, `"sql": "select 1"`)
}

func TestPermissions_FetchSessionButtonNamesSite(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	p := NewPermissions(&common.Common{Styles: &s}, permission.PermissionRequest{
		ID: "perm-test", ToolName: tools.FetchToolName, Params: tools.FetchPermissionsParams{URL: "https://Example.com:443/a"},
	})
	require.Contains(t, ansi.Strip(strings.Join(p.buttonViews(0), "  ")), "Allow example.com for Session")
}

type permissionsTestWorkspace struct{ workspace.Workspace }

func (permissionsTestWorkspace) WorkingDir() string { return "/tmp" }

// TestPermissions_SmallWindowShowsContent verifies that in a window too
// small for the normal layout the request content (the command or diff the
// user is approving) stays visible and the whole dialog fits the area.
// Previously the fixed chrome left a zero or negative viewport, so the user
// approved blind, and at the smallest sizes the buttons and border were
// clipped.
func TestPermissions_SmallWindowShowsContent(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}

	reqs := map[string]struct {
		req  permission.PermissionRequest
		want string
	}{
		"bash": {permission.PermissionRequest{
			ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
			Params: tools.BashPermissionsParams{Command: "rm -rf /tmp/foo", Description: "Remove foo"},
		}, "rm -rf /tmp/foo"},
		"edit": {permission.PermissionRequest{
			ID: "p", ToolName: tools.EditToolName, Path: "/tmp",
			Params: tools.EditPermissionsParams{FilePath: "/tmp/a.go", OldContent: "a\nb\n", NewContent: "a\nc\n"},
		}, "@@"},
	}
	for name, tc := range reqs {
		for _, sz := range [][2]int{{40, 14}, {30, 10}} {
			p := NewPermissions(com, tc.req)
			lines := drawFits(t, p, sz[0], sz[1])
			text := strings.Join(lines, "\n")
			require.Containsf(t, text, tc.want, "%s at %dx%d hides the content:\n%s", name, sz[0], sz[1], text)
			require.Contains(t, text, "Deny")
			require.GreaterOrEqual(t, p.viewport.Height(), 3, "%s at %dx%d", name, sz[0], sz[1])
		}
	}
}

// TestPermissions_EscapeHelpSaysDeny verifies the help bar labels esc by
// what it does: it refuses the request rather than just closing a view.
func TestPermissions_EscapeHelpSaysDeny(t *testing.T) {
	t.Parallel()

	p := newTestPermissions(t)
	for _, b := range p.ShortHelp() {
		if b.Help().Key == "esc" {
			require.Equal(t, "deny", b.Help().Desc)
			return
		}
	}
	t.Fatal("esc missing from help")
}

// TestPermissions_NarrowHelpKeepsEsc verifies esc is listed right after
// the confirm key, so a narrow help line still says how to deny.
func TestPermissions_NarrowHelpKeepsEsc(t *testing.T) {
	t.Parallel()
	p := newTestPermissions(t)
	for _, w := range []int{40, 30} {
		text := strings.Join(drawFits(t, p, w, 30), "\n")
		require.Containsf(t, text, "esc deny", "esc missing from the help at %d columns:\n%s", w, text)
	}
}

// TestPermissions_TypicalContentFitsWithoutScrolling verifies that on a
// 30-row screen a short MCP params blob is shown whole. Previously the
// dialog was capped at half the screen, leaving a three-row viewport that
// showed only the opening brace.
func TestPermissions_TypicalContentFitsWithoutScrolling(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	p := NewPermissions(com, permission.PermissionRequest{
		ID:       "p",
		ToolName: "mcp_github_create_issue",
		Path:     "/tmp",
		Params:   `{"owner":"charmbracelet","repo":"crush","title":"Bug","body":"text"}`,
	})
	text := strings.Join(drawFits(t, p, 100, 30), "\n")
	require.Contains(t, text, `"title": "Bug"`)
	require.Contains(t, text, "}")
	require.False(t, p.canScroll(), "content should fit without scrolling:\n%s", text)
}

// TestPermissions_NarrowSimpleContentShrinks verifies that on a narrow
// screen a short command keeps the dialog to its content height instead
// of filling the screen with empty rows, and that the title lines up
// with the body.
func TestPermissions_NarrowSimpleContentShrinks(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	p := NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
		Params: tools.BashPermissionsParams{Command: "go test ./...", Description: "Run tests"},
	})
	lines := drawFits(t, p, 60, 30)
	var rows []string
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, l)
		}
	}
	require.Less(t, len(rows), 20, "dialog padded to fill the screen:\n%s", strings.Join(lines, "\n"))

	col := func(sub string) int {
		for _, l := range lines {
			if i := strings.Index(l, sub); i >= 0 {
				return ansi.StringWidth(l[:i])
			}
		}
		return -1
	}
	require.Equal(t, col("Tool"), col("Permission Required"), "title not aligned with body")
}

// TestPermissions_ShortContentFitsShortWindow verifies one- and two-line
// requests never outgrow a short window: the content viewport's minimum
// height must give way to the room the chrome leaves.
func TestPermissions_ShortContentFitsShortWindow(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}

	for _, cmd := range []string{"ls", "ls\npwd"} {
		for _, w := range []int{60, 100} {
			for h := 5; h <= 20; h++ {
				p := NewPermissions(com, permission.PermissionRequest{
					ID:       "perm-test",
					ToolName: tools.BashToolName,
					Params:   tools.BashPermissionsParams{Command: cmd},
				})
				drawFits(t, p, w, h)
			}
		}
	}
}

// TestPermissions_ShortWindowKeepsHelp verifies a short window keeps the
// help line while the request still gets its minimum rows; the request
// scrolls rather than the way out disappearing.
func TestPermissions_ShortWindowKeepsHelp(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	p := NewPermissions(com, permission.PermissionRequest{
		ID:       "perm-test",
		ToolName: "mcp_linear_create_issue",
		Params:   `{"title":"a","team":"b","priority":1}`,
	})
	out := strings.Join(drawFits(t, p, 60, 14), "\n")
	require.Contains(t, out, "esc deny")
	require.Contains(t, out, `"priority"`)
}

// TestPermissions_ContentMemoizedPerWidth verifies non-diff content is
// rendered once per width instead of on every frame, stays bounded, and is
// dropped when the styles change.
func TestPermissions_ContentMemoizedPerWidth(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = "echo line " + strconv.Itoa(i)
	}
	p := NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
		Params: tools.BashPermissionsParams{Command: strings.Join(lines, "\n")},
	})

	p.Draw(uv.NewScreenBuffer(100, 30), image.Rect(0, 0, 100, 30))
	require.NotEmpty(t, p.contentCache)
	require.LessOrEqual(t, len(p.contentCache), maxContentCacheWidths)
	// Compared without color: Chroma gives each regex match 250ms, so on a
	// loaded runner a token can come out highlighted differently.
	for w, out := range p.contentCache {
		require.Equal(t, ansi.Strip(p.renderToolContent(w)), ansi.Strip(out))
	}

	// A marker in the cache shows later frames reuse it.
	for w := range p.contentCache {
		p.contentCache[w] = "cached"
	}
	p.Draw(uv.NewScreenBuffer(100, 30), image.Rect(0, 0, 100, 30))
	for w := range p.contentCache {
		require.Equal(t, "cached", p.renderContent(w))
	}

	// Other sizes replace the cache rather than growing it.
	for _, w := range []int{60, 70, 80, 90} {
		p.Draw(uv.NewScreenBuffer(w, 30), image.Rect(0, 0, w, 30))
		require.LessOrEqual(t, len(p.contentCache), maxContentCacheWidths)
	}

	p.RefreshStyles()
	require.Empty(t, p.contentCache)

	// Diffs keep their own viewport-keyed cache.
	d := NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.EditToolName, Path: "/tmp",
		Params: tools.EditPermissionsParams{FilePath: "/tmp/a.go", OldContent: "a\nb\n", NewContent: "a\nc\n"},
	})
	d.Draw(uv.NewScreenBuffer(100, 30), image.Rect(0, 0, 100, 30))
	require.Empty(t, d.contentCache)
}

// TestFitChromeKeepsBoxGapsWhenContentScrolls verifies the blank rows
// framing the content box survive when the content scrolls anyway, and go
// only when even the minimum content would not fit.
func TestFitChromeKeepsBoxGapsWhenContentScrolls(t *testing.T) {
	t.Parallel()
	c := permChrome{header: "title\n\ntool", buttons: "buttons", help: "help", gapAbove: true, gapBelow: true, helpGap: true}

	// Content that cannot fit scrolls, keeping the help, the box gaps and
	// the header's spacing while the minimum still fits.
	got := fitChrome(14, 40, 3, c, "")
	require.True(t, got.gapAbove)
	require.True(t, got.gapBelow)
	require.Equal(t, "help", got.help)
	require.Equal(t, "title\n\ntool", got.header)

	// Content that fits with everything shown keeps everything.
	got = fitChrome(14, 6, 3, c, "")
	require.True(t, got.gapAbove)
	require.True(t, got.gapBelow)
	require.Equal(t, "help", got.help)
	require.Equal(t, "title\n\ntool", got.header)
}

// TestFitChromeShedsSpacersOneRowAtATime verifies a short window gives up
// one row at a time, in order: help gap, the header's blank row, the gap
// above the box, help, then the gap below, and leaves no row unused.
func TestFitChromeShedsSpacersOneRowAtATime(t *testing.T) {
	t.Parallel()
	c := permChrome{header: "title\n\ntool", buttons: "buttons", help: "help", gapAbove: true, gapBelow: true, helpGap: true}
	for inner := 11; inner >= 6; inner-- {
		got := fitChrome(inner, 3, 3, c, "")
		require.Equalf(t, inner, got.height()+3, "rows used at inner height %d", inner)
	}

	got := fitChrome(9, 3, 3, c, "")
	require.Equal(t, "title\ntool", got.header)
	require.True(t, got.gapAbove)
	require.Equal(t, "help", got.help)

	got = fitChrome(8, 3, 3, c, "")
	require.False(t, got.gapAbove)
	require.Equal(t, "help", got.help)

	got = fitChrome(7, 3, 3, c, "")
	require.Empty(t, got.help)
	require.True(t, got.gapBelow)

	got = fitChrome(6, 3, 3, c, "")
	require.False(t, got.gapBelow)
}

// TestPermissions_ShortWindowUsesEveryRow verifies a short window drops
// the header's blank row before the gaps framing the content, rather than
// leaving the content box touching its neighbors and a row unused.
func TestPermissions_ShortWindowUsesEveryRow(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	req := permission.PermissionRequest{
		ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
		Params: tools.BashPermissionsParams{Command: strings.Repeat("echo hello world && ", 20) + "true", Description: "Long"},
	}
	blank := func(l string) bool { return strings.Trim(l, "│ ") == "" }
	for _, h := range []int{12, 11} {
		lines := drawFits(t, NewPermissions(com, req), 100, h)
		text := strings.Join(lines, "\n")
		require.Containsf(t, lines[h-1], "╰", "the dialog fills every row:\n%s", text)
		buttons := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Deny") })
		require.Truef(t, blank(lines[buttons-1]), "a blank row separates the command from the buttons:\n%s", text)
		if h == 11 {
			require.Falsef(t, blank(lines[2]), "the header's blank row goes before the last box gap:\n%s", text)
		}
	}
}

// TestPermissionsPointer verifies that a click on a button answers as its
// key does once released over the button pressed, so dragging off cancels
// it, that the button under the pointer lights up, that the content's
// scrollbar drags, and that a click elsewhere answers nothing.
func TestPermissionsPointer(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	var cmd strings.Builder
	for i := range 60 {
		cmd.WriteString("echo " + strconv.Itoa(i) + "\n")
	}
	p := NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
		Params: tools.BashPermissionsParams{Command: cmd.String()},
	})
	area := image.Rect(0, 0, 100, 30)
	scr := uv.NewScreenBuffer(100, 30)
	p.Draw(scr, area)

	require.Len(t, p.buttons, len(permissionOptions))
	for i, r := range p.buttons {
		require.Equalf(t, permissionOptions[i].text[:1], scr.CellAt(r.Min.X+2, r.Min.Y).Content, "button %d is where the pointer looks for it", i)
	}
	deny := p.buttons[optionIndex(PermissionDeny)]
	plain := scr.CellAt(deny.Min.X+2, deny.Min.Y).Style
	require.True(t, p.Hover(deny.Min.X, deny.Min.Y), "moving onto a button lights it")
	require.False(t, p.Hover(deny.Max.X-1, deny.Min.Y), "moving within it changes nothing")
	p.Draw(scr, area)
	require.NotEqual(t, plain, scr.CellAt(deny.Min.X+2, deny.Min.Y).Style)

	allow := p.buttons[optionIndex(PermissionAllow)]
	require.Nil(t, p.HandleMsg(click(allow.Min.X, allow.Min.Y, tea.MouseLeft)), "a press answers nothing yet")
	require.Nil(t, p.HandleMsg(release(deny.Min.X, deny.Min.Y)), "letting go off the button pressed answers nothing")
	require.Nil(t, p.HandleMsg(release(allow.Min.X, allow.Min.Y)), "nor does a release with no press")
	p.HandleMsg(click(allow.Min.X, allow.Min.Y, tea.MouseLeft))
	require.Nil(t, p.HandleMsg(tea.MouseReleaseMsg{X: allow.Min.X, Y: allow.Min.Y, Button: tea.MouseRight}),
		"letting go of another button answers nothing")
	answer, ok := p.HandleMsg(release(allow.Max.X-1, allow.Min.Y)).(ActionPermissionResponse)
	require.True(t, ok, "a click on a button answers")
	require.Equal(t, PermissionAllow, answer.Action)
	p.HandleMsg(click(0, 0, tea.MouseLeft))
	require.Nil(t, p.HandleMsg(release(0, 0)), "a click outside answers nothing")

	bar := p.bar.area
	require.Equal(t, styles.ScrollbarThumb, scr.CellAt(bar.Min.X, bar.Min.Y).Content, "the bar is drawn where the pointer grabs it")
	require.True(t, p.Hover(bar.Min.X, bar.Min.Y), "the bar lights up under the pointer")
	p.HandleMsg(click(bar.Min.X, bar.Max.Y-1, tea.MouseLeft))
	p.HandleMsg(tea.MouseReleaseMsg{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft})
	require.True(t, p.viewport.AtBottom(), "a press at the end of the track scrolls to the end")
	p.HandleMsg(click(bar.Min.X, bar.Max.Y-1, tea.MouseLeft))
	p.HandleMsg(tea.MouseMotionMsg{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft})
	require.True(t, p.viewport.AtTop(), "dragging the thumb to the top scrolls to the top")
	p.Draw(scr, area)
	require.Equal(t, styles.ScrollbarLit, scr.CellAt(bar.Min.X, bar.Min.Y).Content, "the thumb stays lit while dragged")
}

// TestPermissionsButtonsClickableAtEverySize verifies that every button the
// dialog draws answers a click across its whole painted width and no
// further: in a row, filling the screen at even and odd widths, stacked in
// a narrow window, and in the compact row of a short one.
func TestPermissionsButtonsClickableAtEverySize(t *testing.T) {
	t.Parallel()
	for _, size := range []image.Point{{160, 60}, {70, 35}, {71, 35}, {24, 35}, {40, 12}, {41, 12}} {
		for _, danger := range []string{"", "Dangerous shell operation"} {
			t.Run(fmt.Sprintf("%v/danger=%t", size, danger != ""), func(t *testing.T) {
				t.Parallel()
				p := newTestPermissionsWithDanger(t, danger)
				scr := drawScreen(p, image.Rectangle{Max: size})
				answer := func(x, y int) Action {
					p.HandleMsg(click(x, y, tea.MouseLeft))
					return p.HandleMsg(release(x, y))
				}
				for _, option := range permissionOptions {
					at := paintedTextPoint(t, scr, option.text)
					bg := scr.CellAt(at.X, at.Y).Style.Bg
					left, right := at.X, at.X
					for left > 0 && scr.CellAt(left-1, at.Y).Style.Bg == bg {
						left--
					}
					for right+1 < size.X && scr.CellAt(right+1, at.Y).Style.Bg == bg {
						right++
					}
					for _, x := range []int{left, right} {
						got, ok := answer(x, at.Y).(ActionPermissionResponse)
						require.Truef(t, ok, "a click at x=%d on %q answers", x, option.text)
						require.Equal(t, option.action, got.Action)
					}
					require.Nilf(t, answer(left-1, at.Y), "a click left of %q answers nothing", option.text)
					require.Nilf(t, answer(right+1, at.Y), "a click right of %q answers nothing", option.text)
				}
			})
		}
	}
}

// wheelAt is a wheel turned at x, y by dx columns and dy rows, as the
// input filter gathers it, with the button of its last turn.
func wheelAt(x, y int, dx, dy float64) common.CoalescedWheelMsg {
	button := tea.MouseWheelDown
	switch {
	case dx > 0:
		button = tea.MouseWheelRight
	case dx < 0:
		button = tea.MouseWheelLeft
	case dy < 0:
		button = tea.MouseWheelUp
	}
	return common.CoalescedWheelMsg{Mouse: tea.Mouse{X: x, Y: y, Button: button}, DeltaX: dx, DeltaY: dy}
}

// TestPermissionsWheel verifies that the wheel scrolls the request by as
// far as it turned, on a diff sideways and down at once, and only while
// the pointer is over the request or its scrollbar.
func TestPermissionsWheel(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	com := &common.Common{Styles: &s, Workspace: permissionsTestWorkspace{}}
	var cmd strings.Builder
	for i := range 60 {
		cmd.WriteString("echo " + strconv.Itoa(i) + "\n")
	}
	p := NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.BashToolName, Path: "/tmp",
		Params: tools.BashPermissionsParams{Command: cmd.String()},
	})
	scr := drawScreen(p, image.Rect(0, 0, 100, 30))
	for _, off := range []image.Point{{}, paintedTextPoint(t, scr, "Deny")} {
		p.HandleMsg(wheelAt(off.X, off.Y, 0, 6))
		require.Zerof(t, p.viewport.YOffset(), "the wheel at %v scrolls nothing", off)
	}
	at := paintedTextPoint(t, scr, "echo 0")
	p.HandleMsg(wheelAt(at.X, at.Y, 0, 6))
	require.Equal(t, 6, p.viewport.YOffset(), "over the request it scrolls as far as it turned")
	p.HandleMsg(wheelAt(p.bar.area.Min.X, p.bar.area.Min.Y, 0, -2))
	require.Equal(t, 4, p.viewport.YOffset(), "and over its scrollbar")

	var old, updated strings.Builder
	for i := range 60 {
		line := strconv.Itoa(i) + strings.Repeat(" wide", 40) + "\n"
		old.WriteString(line)
		updated.WriteString("changed " + line)
	}
	p = NewPermissions(com, permission.PermissionRequest{
		ID: "p", ToolName: tools.EditToolName,
		Params: tools.EditPermissionsParams{FilePath: "/tmp/a.go", OldContent: old.String(), NewContent: updated.String()},
	})
	drawScreen(p, image.Rect(0, 0, 100, 30))
	p.HandleMsg(wheelAt(p.bar.area.Min.X-1, p.bar.area.Min.Y, 1, 3))
	require.Equal(t, horizontalScrollStep, p.diffXOffset, "a diagonal turn scrolls a diff sideways")
	require.Equal(t, 3, p.viewport.YOffset(), "and down")
}
