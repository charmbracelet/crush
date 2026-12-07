package chat

import (
	"strings"

	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// panelHeaderKind selects how a panel's optional header row is drawn.
type panelHeaderKind int

const (
	panelHeaderNone panelHeaderKind = iota
	panelHeaderTitle
	panelHeaderPath
)

// panelHeader describes the optional first row of a [panel]. A title row
// shows one label; a path row shows a label followed by a truncated path,
// mirroring OpenCode's BlockTool header variants.
type panelHeader struct {
	kind  panelHeaderKind
	title string
	label string
	path  string
}

// panel is a raised block with a heavy left rule, an optional header, a body,
// and an error line. It ports OpenCode's `BlockTool` and is shared by tool
// panels and message blocks.
type panel struct {
	header     panelHeader
	spinner    string
	permission bool
	errorText  string
	clickable  bool
	hovered    bool
	body       string
}

// Render draws the panel at the given total width, including its border and
// padding. A zero width renders nothing.
func (p panel) Render(sty *styles.Styles, width int) string {
	if width <= 0 {
		return ""
	}

	chrome := sty.Tool.Panel
	switch {
	case p.permission:
		chrome = sty.Tool.PanelWarning
	case p.clickable && p.hovered:
		chrome = sty.Tool.PanelHover
	}

	var children []string
	if header := p.renderHeader(sty, width); header != "" {
		children = append(children, header)
	}
	if body := strings.TrimRight(p.body, "\n"); body != "" {
		children = append(children, body)
	}
	if p.errorText != "" {
		children = append(children, sty.Tool.PanelError.Render(p.errorText))
	}
	if len(children) == 0 {
		return ""
	}

	return Block{Chrome: chrome, Body: strings.Join(children, "\n\n")}.Render(width)
}

// renderHeader draws the optional header row inside the panel's content area.
func (p panel) renderHeader(sty *styles.Styles, width int) string {
	if p.header.kind == panelHeaderNone {
		return ""
	}

	headerStyle := sty.Tool.PanelHeader
	if p.permission {
		headerStyle = sty.Tool.PanelHeaderWarning
	}

	inner := max(0, width-sty.Tool.Panel.GetHorizontalFrameSize())
	spinnerWidth := 0
	if p.spinner != "" {
		spinnerWidth = ansi.StringWidth(p.spinner) + 1
	}

	var header string
	switch p.header.kind {
	case panelHeaderTitle:
		var b strings.Builder
		if p.spinner != "" {
			b.WriteString(p.spinner)
			b.WriteByte(' ')
		}
		b.WriteString(headerStyle.Render(strings.TrimPrefix(p.header.title, "# ")))
		header = b.String()

	case panelHeaderPath:
		var (
			b     strings.Builder
			wrote bool
		)
		write := func(s string) {
			if wrote {
				b.WriteByte(' ')
			}
			b.WriteString(s)
			wrote = true
		}
		if p.spinner != "" {
			write(p.spinner)
		}
		if p.header.label != "" {
			write(headerStyle.Render(p.header.label))
		}

		// Lay out the header as spinner + label + path, each separated by
		// one column, and give the path whatever remains.
		labelWidth := ansi.StringWidth(p.header.label)
		if p.header.label != "" {
			labelWidth++
		}
		maxPath := max(0, inner-spinnerWidth-labelWidth)
		if path := truncatePanelPath(p.header.path, maxPath); path != "" {
			write(headerStyle.Render(path))
		}
		header = b.String()

	default:
		return ""
	}

	// A tiny panel can be narrower than the spinner and label alone; clip
	// the assembled row so it never overflows the block.
	return ansi.Truncate(header, inner, "…")
}

// truncatePanelPath keeps the tail of a path so the file name survives. The
// ellipsis counts against max.
func truncatePanelPath(path string, max int) string {
	if max <= 0 {
		return ""
	}
	if ansi.StringWidth(path) <= max {
		return path
	}
	if max == 1 {
		return "…"
	}
	return ansi.TruncateLeft(path, ansi.StringWidth(path)-(max-1), "…")
}
