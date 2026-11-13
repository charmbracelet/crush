package dialog

import (
	"fmt"
	"image"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Permissions dialog sizing constants.
const (
	// diffMaxWidth is the maximum width for diff views.
	diffMaxWidth = 180
	// diffSizeRatio is the size ratio for diff views relative to window.
	diffSizeRatio = 0.8
	// simpleMaxWidth is the maximum width for simple content dialogs.
	simpleMaxWidth = 100
	// simpleSizeRatio is the size ratio for simple content dialogs.
	simpleSizeRatio = 0.6
	// simpleHeightRatio caps the height of simple content dialogs. They
	// shrink to fit their content, so the cap only matters for long
	// content, which should still get enough rows to read without
	// scrolling.
	simpleHeightRatio = 0.8
	// splitModeMinWidth is the minimum width to enable split diff mode.
	splitModeMinWidth = 140
	// minWindowWidth is the minimum window width before forcing fullscreen.
	minWindowWidth = 77
	// minWindowHeight is the minimum window height before forcing fullscreen.
	minWindowHeight = 20
)

// dialogSize returns the outer dialog width and maximum height for the
// given screen area, and whether the window is too small so the dialog
// must fill it. Diff views get more room than simple prompts.
func (p *Permissions) dialogSize(area uv.Rectangle) (width, maxHeight int, forceFullscreen bool) {
	forceFullscreen = area.Dx() <= minWindowWidth || area.Dy() <= minWindowHeight
	switch {
	case forceFullscreen || (p.fullscreen && p.hasDiffView()):
		width, maxHeight = area.Dx(), area.Dy()
	case p.hasDiffView():
		// Wide for side-by-side diffs, capped for readability.
		width = min(int(float64(area.Dx())*diffSizeRatio), diffMaxWidth)
		maxHeight = int(float64(area.Dy()) * diffSizeRatio)
	default:
		// Narrower for simple content like commands and URLs.
		width = min(int(float64(area.Dx())*simpleSizeRatio), simpleMaxWidth)
		maxHeight = int(float64(area.Dy()) * simpleHeightRatio)
	}
	return width, maxHeight, forceFullscreen
}

// contentViewportHeight returns the height for the scrollable content
// viewport given the height taken by the fixed chrome (fixedHeight) and
// the content's natural height. Simple prompts shrink to fit their
// content; diff and fullscreen views always take all remaining height.
func (p *Permissions) contentViewportHeight(maxHeight, fixedHeight, contentHeight int) int {
	// Never more than the room the chrome leaves, so the buttons and the
	// bottom border stay on screen in a short window.
	room := max(maxHeight-fixedHeight, 1)
	if p.hasDiffView() {
		return room
	}
	// A small window makes the dialog as large as the window, but simple
	// content still shrinks to fit rather than padding out empty rows.
	return min(max(contentHeight, minContentLines), room)
}

// minContentLines is how many rows of the request content (the command or
// diff) the dialog tries to keep visible when the window is short.
const minContentLines = 3

// permChrome is the fixed chrome around the content viewport: the header,
// the button row(s) and the help line (empty when dropped), and whether
// blank rows separate the parts.
type permChrome struct {
	header, buttons, help string
	// gapAbove and gapBelow frame the content box with a blank row on
	// either side; helpGap separates the buttons from the help line.
	gapAbove, gapBelow, helpGap bool
}

func (c permChrome) parts(content string) []string {
	gap := func(on bool) []string {
		if on {
			return []string{""}
		}
		return nil
	}
	parts := []string{c.header}
	if content != "" {
		parts = append(append(append(parts, gap(c.gapAbove)...), content), gap(c.gapBelow)...)
	}
	parts = append(parts, c.buttons)
	if c.help != "" {
		parts = append(append(parts, gap(c.helpGap)...), c.help)
	}
	return parts
}

func (c permChrome) height() int {
	return lipgloss.Height(strings.Join(c.parts(" "), "\n")) - 1
}

// isBlankLine reports whether a rendered line shows nothing.
func isBlankLine(l string) bool {
	return strings.TrimSpace(ansi.Strip(l)) == ""
}

// fitChrome frees rows for the content. While the content can show in
// full, only the help gap and stacked buttons give way. Below that the
// content scrolls, and only when even minContent does not fit does more
// go, one row at a time: the header's blank rows, the gap above the box,
// the help line, the gap below the box, and last the header lines.
func fitChrome(innerHeight, wantContent, minContent int, c permChrome, compact string) permChrome {
	minContent = max(minContent, 1)
	wantContent = max(wantContent, minContent)
	short := func(c permChrome, n int) bool { return innerHeight-c.height() < n }
	stacked := compact != "" && lipgloss.Height(c.buttons) > 1
	if short(c, wantContent) {
		c.helpGap = false
	}
	if short(c, wantContent) && stacked {
		c.buttons = compact
	}
	for short(c, minContent) && dropFirstBlankLine(&c.header) {
	}
	if short(c, minContent) {
		c.gapAbove = false
	}
	if short(c, minContent) {
		c.help = ""
	}
	if short(c, minContent) {
		c.gapBelow = false
	}
	if short(c, minContent) {
		lines := strings.Split(c.header, "\n")
		keep := innerHeight - lipgloss.Height(c.buttons) - minContent
		c.header = strings.Join(lines[:max(1, min(len(lines), keep))], "\n")
	}
	return c
}

// dropFirstBlankLine removes the first blank line from block and reports
// whether there was one. The header's first blank sits under the title,
// so later ones (around a danger warning) last longest.
func dropFirstBlankLine(block *string) bool {
	lines := strings.Split(*block, "\n")
	for i, l := range lines {
		if isBlankLine(l) {
			*block = strings.Join(slices.Delete(lines, i, i+1), "\n")
			return true
		}
	}
	return false
}

func (p *Permissions) renderHeader(contentWidth int) string {
	t := p.com.Styles

	// The dialog frame already pads the content, so drop the title's
	// own horizontal padding to line it up with the body and help.
	titleStyle := t.Dialog.Title.PaddingLeft(0).PaddingRight(0)
	title := common.DialogTitle(t, "Permission Required", contentWidth-titleStyle.GetHorizontalFrameSize(), t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)
	title = titleStyle.Render(title)

	lines := []string{title}

	// Add warning for dangerous commands, naming what tripped the check so
	// the user can judge it rather than just be alarmed by it. The reason
	// names a shell construct where it cannot name a command, and those
	// run long, so the line wraps rather than clipping: a warning cut off
	// mid-phrase is worse than one that costs a second line.
	if p.permission.Danger != "" {
		warning := lipgloss.NewStyle().
			Foreground(t.Status.WarnIndicator.GetBackground()).
			Width(contentWidth).
			Render(ansi.Wordwrap("⚠ Potentially dangerous: "+p.permission.Danger, contentWidth, ""))
		lines = append(lines, "", warning)
	}

	lines = append(lines, "")

	// Tool info.
	toolLine := p.renderToolName(contentWidth)
	lines = append(lines, toolLine)

	// Show generic Path only for tools that don't render their own file/path line.
	switch p.permission.ToolName {
	case tools.EditToolName, tools.WriteToolName, tools.MultiEditToolName,
		tools.ViewToolName, tools.ReplaceSymbolToolName,
		tools.DownloadToolName, tools.LSToolName:
		// These tools show their own File/Directory line below.
	default:
		lines = append(lines, p.renderKeyValue("Path", fsext.PrettyPath(p.permission.Path), contentWidth))
	}

	// Add tool-specific header info.
	switch p.permission.ToolName {
	case tools.BashToolName:
		if params, ok := p.permission.Params.(tools.BashPermissionsParams); ok {
			lines = append(lines, p.renderKeyValue("Desc", params.Description, contentWidth))
		}
	case tools.TerminalToolName:
		if params, ok := p.permission.Params.(tools.TerminalPermissionsParams); ok {
			mode := "interactive terminal (you will drive the command)"
			switch p.permission.Action {
			case "write":
				mode = "typing into a running interactive terminal"
			case "take":
				mode = "handing your terminal to the agent: it gets the keyboard, you watch (" + TerminalHandKey + " takes it back)"
			}
			lines = append(lines, p.renderKeyValue("Desc", params.Description, contentWidth))
			lines = append(lines, p.renderKeyValue("Mode", mode, contentWidth))
		}
	case tools.DownloadToolName:
		if params, ok := p.permission.Params.(tools.DownloadPermissionsParams); ok {
			lines = append(lines, p.renderKeyValue("URL", params.URL, contentWidth))
			lines = append(lines, p.renderKeyValue("File", fsext.PrettyPath(params.FilePath), contentWidth))
		}
	case tools.EditToolName, tools.WriteToolName, tools.MultiEditToolName, tools.ViewToolName, tools.ReplaceSymbolToolName:
		var filePath string
		switch params := p.permission.Params.(type) {
		case tools.EditPermissionsParams:
			filePath = params.FilePath
		case tools.WritePermissionsParams:
			filePath = params.FilePath
		case tools.MultiEditPermissionsParams:
			filePath = params.FilePath
		case tools.ViewPermissionsParams:
			filePath = params.FilePath
		case tools.ReplaceSymbolPermissionsParams:
			filePath = params.FilePath
		}
		if filePath != "" {
			lines = append(lines, p.renderKeyValue("File", fsext.PrettyPath(filePath), contentWidth))
		}
	case tools.LSToolName:
		if params, ok := p.permission.Params.(tools.LSPermissionsParams); ok {
			lines = append(lines, p.renderKeyValue("Directory", fsext.PrettyPath(params.Path), contentWidth))
		}
	}

	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

func (p *Permissions) renderKeyValue(key, value string, width int) string {
	t := p.com.Styles
	keyStyle := t.Dialog.Permissions.KeyText
	valueStyle := t.Dialog.Permissions.ValueText

	keyStr := keyStyle.Render(key)
	valueStr := valueStyle.Width(width - lipgloss.Width(keyStr) - 1).Render(" " + value)

	return lipgloss.JoinHorizontal(lipgloss.Left, keyStr, valueStr)
}

func (p *Permissions) renderToolName(width int) string {
	toolName := p.permission.ToolName

	if parts, ok := mcpname.Parse(toolName); ok {
		toolName = fmt.Sprintf("%s %s %s", prettyName(parts.Server), styles.ArrowRightIcon, prettyName(parts.Tool))
	}

	return p.renderKeyValue("Tool", toolName, width)
}

// prettyName converts snake_case or kebab-case to Title Case.
func prettyName(name string) string {
	name = strings.ReplaceAll(name, "_", " ")
	name = strings.ReplaceAll(name, "-", " ")
	return stringext.Capitalize(name)
}

// buttonOpts describes the permission buttons with the given horizontal
// padding (zero keeps the default). On a flagged request the approving
// buttons are painted in the negative style, because approving is the
// destructive choice here and it should not wear the same inviting
// highlight it does on an ordinary prompt.
func (p *Permissions) buttonOpts(padding int) []common.ButtonOpts {
	opts := make([]common.ButtonOpts, len(permissionOptions))
	for i, o := range permissionOptions {
		text, underline := o.text, o.underlineIndex
		if o.action == PermissionAllowForSession {
			text, underline = p.sessionButtonLabel(o)
		}
		opts[i] = common.ButtonOpts{
			Text:           text,
			UnderlineIndex: underline,
			Selected:       p.selectedOption == i,
			Dangerous:      p.permission.Danger != "" && o.action != PermissionDeny,
			Padding:        padding,
		}
	}
	return opts
}

// sessionButtonLabel returns the "allow for session" button's text and
// underline position. When the session grant for a shell command covers
// every call of its program, the button names the program so the user can
// see how far the approval reaches.
func (p *Permissions) sessionButtonLabel(o permissionOption) (string, int) {
	params, ok := p.permission.Params.(tools.BashPermissionsParams)
	if !ok || params.SessionProgram == "" {
		return o.text, o.underlineIndex
	}
	prefix := "Allow " + params.SessionProgram + " for "
	return prefix + "Session", ansi.StringWidth(prefix)
}

// permButtons is a rendered block of permission buttons, the options it
// was drawn with, and where each button sits in it, so clicks and hover
// follow the layout the dialog drew.
type permButtons struct {
	view  string
	opts  []common.ButtonOpts
	rects []image.Rectangle
}

func (p *Permissions) renderButtons(contentWidth int, fullscreen bool) permButtons {
	// Center when stacked or when the dialog fills the screen; otherwise
	// hug the right edge next to the content. Right-aligning across a
	// full-screen width leaves the buttons stranded in the corner.
	align := lipgloss.Right
	if fullscreen {
		align = lipgloss.Center
	}
	return p.layoutButtons(contentWidth, 0, "  ", align)
}

// layoutButtons lays the buttons out in contentWidth with the given
// padding: in a row joined by spacing and placed by align, or one per
// line and centered when the row does not fit. Each line is cut to
// contentWidth, so narrow buttons stay on one row each.
func (p *Permissions) layoutButtons(contentWidth, padding int, spacing string, align lipgloss.Position) permButtons {
	contentWidth = max(1, contentWidth)
	b := permButtons{opts: p.buttonOpts(padding), rects: make([]image.Rectangle, len(permissionOptions))}
	views := make([]string, len(b.opts))
	for i, o := range b.opts {
		views[i] = common.Button(p.com.Styles, o)
	}
	// left is where a line width wide starts under align.
	left := func(align lipgloss.Position, width int) int {
		if align == lipgloss.Center {
			return (contentWidth - width) / 2
		}
		return contentWidth - width
	}
	lines := []string{strings.Join(views, spacing)}
	if lipgloss.Width(lines[0]) > contentWidth {
		lines, align = views, lipgloss.Center
		for i, view := range views {
			width := min(contentWidth, lipgloss.Width(view))
			x := left(align, width)
			b.rects[i] = image.Rect(x, i, x+width, i+1)
		}
	} else {
		x := left(align, lipgloss.Width(lines[0]))
		for i, view := range views {
			b.rects[i] = image.Rect(x, 0, x+lipgloss.Width(view), 1)
			x += lipgloss.Width(view) + lipgloss.Width(spacing)
		}
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, contentWidth, "")
	}
	b.view = lipgloss.NewStyle().Width(contentWidth).Align(align).Render(strings.Join(lines, "\n"))
	return b
}
