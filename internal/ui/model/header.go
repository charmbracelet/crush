package model

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/usage"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	headerDiag           = "╱"
	minHeaderDiags       = 3
	leftPadding          = 1
	rightPadding         = 1
	diagToDetailsSpacing = 1 // space between diagonal pattern and details section
)

type header struct {
	// cached logo and compact logo
	logo        string
	compactLogo string

	com           *common.Common
	width         int
	compact       bool
	detailsBounds uv.Rectangle
}

// newHeader creates a new header model.
func newHeader(com *common.Common) *header {
	h := &header{
		com: com,
	}
	h.refresh()
	return h
}

// refresh rebuilds cached logo strings using the current styles. Call
// after the theme changes.
func (h *header) refresh() {
	t := h.com.Styles
	isHyper := h.com.IsHyper()
	charm := "Charm™"
	if !isHyper {
		charm = " " + charm
	}
	name := "CRUSH"
	if isHyper {
		name = "HYPERCRUSH"
	}
	h.compactLogo = t.Header.Charm.Render(charm) + " " +
		styles.ApplyBoldForegroundGrad(t.Header.LogoGradCanvas, name, t.Header.LogoGradFromColor, t.Header.LogoGradToColor) + " "
	// Force drawHeader to re-render the wide logo on the next frame.
	h.width = 0
	h.logo = ""
}

// drawHeader draws the header for the given session. lspErrorCount comes
// from the UI's memoized LSP state: drawing runs on every frame and must not
// probe the workspace (a synchronous HTTP round-trip in client/server mode).
// detailsToggle shows the keystroke that opens the details panel; views
// without that panel leave it out.
func (h *header) drawHeader(
	scr uv.Screen,
	area uv.Rectangle,
	session *session.Session,
	compact bool,
	detailsOpen bool,
	detailsToggle bool,
	width int,
	lspErrorCount int,
	hyperCredits *int,
	usageMeters []usage.Meter,
	gitBranch string,
	runningSubAgents int,
	backgroundJobs int,
	contextWindow int64,
	detailsHovered bool,
) {
	h.detailsBounds = uv.Rectangle{}
	t := h.com.Styles
	if width != h.width || compact != h.compact {
		h.logo = renderLogo(h.com.Styles, compact, h.com.IsHyper(), width)
	}

	h.width = width
	h.compact = compact

	if !compact || session == nil {
		uv.NewStyledString(h.logo).Draw(scr, area)
		return
	}

	if session.ID == "" {
		return
	}

	var b strings.Builder
	b.WriteString(h.compactLogo)

	availDetailWidth := width - leftPadding - rightPadding - lipgloss.Width(b.String()) - minHeaderDiags - diagToDetailsSpacing
	details, hintOffset := renderHeaderDetails(
		h.com,
		session,
		lspErrorCount,
		detailsOpen,
		detailsToggle,
		availDetailWidth,
		hyperCredits,
		usageMeters,
		gitBranch,
		runningSubAgents,
		backgroundJobs,
		contextWindow,
		detailsHovered,
	)

	remainingWidth := width -
		lipgloss.Width(b.String()) -
		lipgloss.Width(details) -
		leftPadding -
		rightPadding -
		diagToDetailsSpacing

	if remainingWidth > 0 {
		b.WriteString(t.Header.Diagonals.Render(
			strings.Repeat(headerDiag, max(minHeaderDiags, remainingWidth)),
		))
		b.WriteString(" ")
	}

	// Only the complete, visible hint is interactive; truncation can remove it.
	hint := keyhint.Label("ctrl+d") + " open"
	if detailsOpen {
		hint = keyhint.Label("ctrl+d") + " close"
	}
	if hintOffset >= 0 {
		x := area.Min.X + leftPadding + lipgloss.Width(b.String()) + hintOffset
		y := area.Min.Y
		bounds := uv.Rect(x, y, ansi.StringWidth(hint), 1)
		if bounds.In(area) && bounds.In(scr.Bounds()) {
			h.detailsBounds = bounds
		}
	}
	b.WriteString(details)

	view := uv.NewStyledString(
		t.Header.Wrapper.Padding(0, rightPadding, 0, leftPadding).Render(b.String()),
	)
	view.Draw(scr, area)
}

// renderHeaderDetails returns the details and the visible hint's column offset,
// or -1 when truncation removes any of the hint.
func renderHeaderDetails(
	com *common.Common,
	session *session.Session,
	lspErrorCount int,
	detailsOpen bool,
	detailsToggle bool,
	availWidth int,
	hyperCredits *int,
	usageMeters []usage.Meter,
	gitBranch string,
	runningSubAgents int,
	backgroundJobs int,
	contextWindow int64,
	hovered bool,
) (string, int) {
	t := com.Styles

	var parts []string

	// Subagents work out of sight in compact mode, so the header carries
	// a live count of how many are still going.
	if runningSubAgents > 0 {
		parts = append(parts, t.Header.Percentage.Render(fmt.Sprintf(
			"%s %d", subAgentSpinner(time.Now()), runningSubAgents,
		)))
	}

	if backgroundJobs > 0 {
		parts = append(parts, t.Header.Percentage.Render(backgroundJobsLabel(backgroundJobs)))
	}

	if lspErrorCount > 0 {
		parts = append(parts, t.LSP.ErrorDiagnostic.Render(fmt.Sprintf("%s%d", nerdfont.Glyph(styles.LSPErrorIcon, "E"), lspErrorCount)))
	}

	// The window of the current session's model, which may not be the default.
	if contextWindow > 0 {
		percentage := (float64(session.CompletionTokens+session.PromptTokens) / float64(contextWindow)) * 100
		percentageText := fmt.Sprintf("%d%%", int(percentage))
		if session.EstimatedUsage {
			percentageText = "~" + percentageText
		}
		formattedPercentage := t.Header.Percentage.Render(percentageText)
		parts = append(parts, formattedPercentage)
	}

	if com.IsHyper() && hyperCredits != nil {
		hc := t.Header.HypercreditIcon.Render(styles.HypercreditIcon) + " " + t.Header.Percentage.Render(common.FormatCredits(*hyperCredits))
		parts = append(parts, hc)
	}

	// Show the meters the model in use draws from by tag and share used.
	if len(usageMeters) > 0 {
		segments := make([]string, 0, len(usageMeters))
		for _, meter := range usageMeters {
			if meter.IsFraction() {
				segments = append(segments, fmt.Sprintf("%s %d%%", meter.Tag(), meter.PercentUsed()))
			} else {
				// An amount rather than a share, such as a credit balance.
				segments = append(segments, fmt.Sprintf("%s %g", meter.Tag(), meter.Left))
			}
		}
		quota := t.Header.HypercreditIcon.Render(styles.HypercreditIcon) + " " +
			t.Header.Percentage.Render(strings.Join(segments, " · "))
		parts = append(parts, quota)
	}

	const keystroke = "ctrl+d"
	keystrokeLabel := keyhint.Label(keystroke)
	keyStyle, tipStyle := t.Header.Keystroke, t.Header.KeystrokeTip
	if hovered {
		keyStyle = keyStyle.Underline(true)
		tipStyle = tipStyle.Underline(true)
	}
	switch {
	case !detailsToggle:
	case detailsOpen:
		parts = append(parts, keyStyle.Render(keystrokeLabel)+tipStyle.Render(" close"))
	default:
		parts = append(parts, keyStyle.Render(keystrokeLabel)+tipStyle.Render(" open "))
	}

	dot := t.Header.Separator.Render(" • ")
	metadata := strings.Join(parts, dot)
	metadata = dot + metadata

	const dirTrimLimit = 4
	workingDir := com.Workspace.WorkingDir()
	cwd := t.Header.WorkingDir.Render(fsext.DirTrim(fsext.PrettyPath(workingDir), dirTrimLimit))

	if gitBranch != "" {
		// Reserve space for the separator between branch and path and
		// at least some of the path.
		branchSep := " "
		metadataWidth := lipgloss.Width(metadata)
		maxBranchWidth := max(0, availWidth-metadataWidth-lipgloss.Width(cwd)-lipgloss.Width(branchSep))
		if maxBranchWidth > 0 {
			truncBranch := ansi.Truncate(gitBranch, maxBranchWidth, "…")
			cwd = t.Header.GitBranch.Render(truncBranch) + branchSep + cwd
		}
	}

	result := cwd + metadata
	hintOffset := -1
	if detailsToggle && lipgloss.Width(result) <= availWidth {
		hintOffset = lipgloss.Width(result) - lipgloss.Width(parts[len(parts)-1])
	}
	return ansi.Truncate(result, max(0, availWidth), "…"), hintOffset
}

// backgroundJobsLabel counts background jobs, as in "1 job" or "3 jobs".
func backgroundJobsLabel(n int) string {
	if n == 1 {
		return "1 job"
	}
	return fmt.Sprintf("%d jobs", n)
}
