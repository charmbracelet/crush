package dialog

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// questionLook is how the questions of a request are presented, which depends
// on who asks them.
type questionLook struct {
	header      func(sty *styles.Styles, focused bool, text string, width int) string
	description func(sty *styles.Styles, desc string, width int) string
	custom      bool // the user may add answers and notes of their own
	decline     bool // the user may refuse to answer
	spaced      bool // a blank row follows each choice
	textLimit   int  // of a free-text answer, or 0 for none
}

// lookOf returns the look of a request's questions.
func lookOf(req question.Request) questionLook {
	if req.MCPServer == "" {
		return questionLook{header: questionHeader, description: questionDescription, custom: true, spaced: true, textLimit: 1000}
	}
	return questionLook{
		header:      serverHeader(req),
		description: plainDescription,
		decline:     true,
		spaced:      !slices.ContainsFunc(req.Questions, func(q question.Question) bool { return len(q.Choices) > question.MaxChoices }),
	}
}

// serverHeader renders headers that name the MCP server asking like its tool
// calls do.
func serverHeader(req question.Request) func(*styles.Styles, bool, string, int) string {
	return func(sty *styles.Styles, focused bool, text string, width int) string {
		before, after, ok := strings.Cut(text, req.Asker())
		if !ok {
			return questionHeader(sty, focused, text, width)
		}
		style := sty.Editor.QuestionUnselected
		line := sty.Tool.MCPName.Render(stringext.PrettyName(req.MCPServer)) + style.Render(after)
		if before != "" {
			line = style.Render(before) + line
		}
		icon := questionIconPrompt(sty, focused)
		line = lipgloss.Wrap(line, max(1, width-lipgloss.Width(icon)), "")
		return strings.Join(hangIndent(icon, strings.Split(line, "\n")), "\n")
	}
}

// plainDescription renders a description as it is, since the markdown of an
// MCP server could hide text or pass for Crush's.
func plainDescription(sty *styles.Styles, desc string, width int) string {
	var lines []string
	for line := range strings.SplitSeq(desc, "\n") {
		text, quoted := strings.CutPrefix(line, "> ")
		if !quoted {
			lines = append(lines, wrapHanging(line, width, questionGutter, sty.Editor.QuestionBody)...)
			continue
		}
		// Every row of a quote is marked, however it wraps.
		for _, row := range wrapLines(text, width-len(questionGutter)-2) {
			lines = append(lines, questionGutter+sty.Editor.QuestionBody.Render("> ")+sty.Editor.QuestionUnselected.Render(row))
		}
	}
	return strings.Join(lines, "\n")
}
