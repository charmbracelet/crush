package model

// composerFrameWidth is the number of columns the composer frame consumes on
// the left. The bottom edge adds a row that replaces the old bottom margin.
const composerFrameWidth = 1

// frameComposer wraps the editor body in the composer frame. The body must
// already be sized to width-composerFrameWidth so the frame fits inside the
// editor area.
func (m *UI) frameComposer(width int, body string) string {
	var style = m.com.Styles.Editor.Frame
	switch {
	case m.bangMode && m.focus == uiFocusEditor:
		style = m.com.Styles.Editor.FrameShell
	case m.bangMode:
		style = m.com.Styles.Editor.FrameShellBlurred
	case m.focus != uiFocusEditor:
		style = m.com.Styles.Editor.FrameBlurred
	}
	return style.Width(width).Render(body)
}
