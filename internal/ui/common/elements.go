package common

import (
	"cmp"
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// PrettyPath formats a file path with home directory shortening and applies
// muted styling.
func PrettyPath(t *styles.Styles, path string, width int) string {
	formatted := home.Short(path)
	return t.Sidebar.WorkingDir.Width(width).Render(formatted)
}

// PrettyPathWithBranch formats a file path with an optional git branch prefix.
// When a branch is present, it is displayed on its own line above the path.
func PrettyPathWithBranch(t *styles.Styles, path, branch string, width int) string {
	formatted := home.Short(path)
	if branch != "" {
		branchLine := t.Sidebar.WorkingDir.Width(width).Render(branch)
		pathLine := t.Sidebar.WorkingDir.Width(width).Render(formatted)
		return branchLine + "\n" + pathLine
	}
	return t.Sidebar.WorkingDir.Width(width).Render(formatted)
}

// PrettyPathInline formats a file path with an optional git branch on the same
// line, truncating to fit the given width.
func PrettyPathInline(t *styles.Styles, path, branch string, width int) string {
	formatted := home.Short(path)
	if branch != "" {
		formatted = branch + " " + formatted
	}
	formatted = ansi.Truncate(formatted, width, "…")
	return t.Sidebar.WorkingDir.Width(width).Render(formatted)
}

// FormatReasoningEffort formats a reasoning effort level for display.
func FormatReasoningEffort(effort string) string {
	if effort == "xhigh" {
		return "X-High"
	}
	return cases.Title(language.English).String(effort)
}

// ModelContextInfo contains token usage and cost information for a model.
type ModelContextInfo struct {
	ContextUsed    int64
	ModelContext   int64
	Cost           float64
	EstimatedUsage bool
}

// ModelInfo renders model information including name, provider, reasoning
// settings, and optional context usage/cost.
func ModelInfo(t *styles.Styles, modelName, providerName, reasoningInfo string, context *ModelContextInfo, width int, hyperCredits *int, usageMeters []usage.Meter) string {
	modelIcon := t.ModelInfo.Icon.Render(styles.ModelIcon)
	modelName = t.ModelInfo.Name.Render(ansi.Truncate(modelName, max(0, width-lipgloss.Width(modelIcon)-1), "…"))

	// Build first line with model name and optionally provider on the same line
	var firstLine string
	if providerName != "" {
		providerInfo := t.ModelInfo.Provider.Render(fmt.Sprintf("via %s", providerName))
		modelWithProvider := fmt.Sprintf("%s %s %s", modelIcon, modelName, providerInfo)

		// Check if it fits on one line
		if lipgloss.Width(modelWithProvider) <= width {
			firstLine = modelWithProvider
		} else {
			// If it doesn't fit, put provider on next line
			firstLine = fmt.Sprintf("%s %s", modelIcon, modelName)
		}
	} else {
		firstLine = fmt.Sprintf("%s %s", modelIcon, modelName)
	}

	parts := []string{firstLine}

	// If provider didn't fit on first line, add it as second line
	if providerName != "" && !strings.Contains(firstLine, "via") {
		providerInfo := fmt.Sprintf("via %s", providerName)
		parts = append(parts, t.ModelInfo.ProviderFallback.Render(providerInfo))
	}

	if reasoningInfo != "" {
		parts = append(parts, t.ModelInfo.Reasoning.Render(reasoningInfo))
	}

	if context != nil {
		formattedInfo := formatTokensAndCost(t, context.ContextUsed, context.ModelContext, context.Cost, context.EstimatedUsage)
		parts = append(parts, lipgloss.NewStyle().PaddingLeft(2).Render(formattedInfo))
	}

	if providerName == hyper.DisplayName && hyperCredits != nil {
		hcInfo := t.ModelInfo.HypercreditIcon.Render(styles.HypercreditIcon)
		hcInfo += " "
		hcInfo += t.ModelInfo.HypercreditText.Render(fmt.Sprintf("%s Hypercredits", FormatCredits(*hyperCredits)))
		parts = append(parts, "", hcInfo)
	}

	// One line per limit the model in use draws from, spelled out with the
	// refill time, since the sidebar has the room the header does not.
	for _, meter := range usageMeters {
		info := t.ModelInfo.HypercreditIcon.Render(styles.HypercreditIcon)
		info += " "
		info += t.ModelInfo.HypercreditText.Render(meter.Summary())
		parts = append(parts, "", info)
	}

	return lipgloss.NewStyle().Width(width).Render(
		lipgloss.JoinVertical(lipgloss.Left, parts...),
	)
}

// formatTokensAndCost formats token usage and cost with appropriate units
// (K/M) and percentage of context window.
func formatTokensAndCost(t *styles.Styles, tokens, contextWindow int64, cost float64, estimated bool) string {
	var formattedTokens string
	switch {
	case tokens >= 1_000_000:
		formattedTokens = fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	case tokens >= 1_000:
		formattedTokens = fmt.Sprintf("%.1fK", float64(tokens)/1_000)
	default:
		formattedTokens = fmt.Sprintf("%d", tokens)
	}

	if strings.HasSuffix(formattedTokens, ".0K") {
		formattedTokens = strings.Replace(formattedTokens, ".0K", "K", 1)
	}
	if strings.HasSuffix(formattedTokens, ".0M") {
		formattedTokens = strings.Replace(formattedTokens, ".0M", "M", 1)
	}

	var percentage float64
	if contextWindow > 0 {
		percentage = (float64(tokens) / float64(contextWindow)) * 100
	}

	formattedCost := t.ModelInfo.Cost.Render(fmt.Sprintf("$%.2f", cost))

	formattedTokens = t.ModelInfo.TokenCount.Render(fmt.Sprintf("(%s)", formattedTokens))
	percentageText := fmt.Sprintf("%d%%", int(percentage))
	if estimated {
		percentageText = "~" + percentageText
	}
	formattedPercentage := t.ModelInfo.TokenPercentage.Render(percentageText)
	formattedTokens = fmt.Sprintf("%s %s", formattedPercentage, formattedTokens)
	if percentage > 80 {
		formattedTokens = fmt.Sprintf("%s %s", nerdfont.Glyph(styles.LSPWarningIcon, "W"), formattedTokens)
	}

	return fmt.Sprintf("%s %s", formattedTokens, formattedCost)
}

// FormatCredits formats an integer with comma separators for thousands.
func FormatCredits(n int) string {
	s := strconv.FormatInt(int64(n), 10)
	if n < 1000 {
		return s
	}
	// Calculate how many digits before the first comma.
	firstGroup := len(s) % 3
	if firstGroup == 0 {
		firstGroup = 3
	}
	var b []byte
	for i := 0; i < len(s); i++ {
		if i > 0 && i == firstGroup {
			b = append(b, ',')
			firstGroup += 3
		}
		b = append(b, s[i])
	}
	return string(b)
}

// StatusOpts defines options for rendering a status line with icon, title,
// description, and optional extra content.
type StatusOpts struct {
	Icon             string // if empty no icon will be shown
	Title            string
	TitleColor       color.Color
	Description      string
	DescriptionColor color.Color
	ExtraContent     string // additional content to append after the description
}

// Status renders a status line with icon, title, description, and extra
// content. The description is truncated if it exceeds the available width.
func Status(t *styles.Styles, opts StatusOpts, width int) string {
	icon := opts.Icon
	title := opts.Title
	description := opts.Description

	titleColor := cmp.Or(opts.TitleColor, t.Resource.DefaultTitleFg)
	descriptionColor := cmp.Or(opts.DescriptionColor, t.Resource.DefaultDescFg)

	// The title gets first claim on the row after the icon and any extra
	// content; truncating it keeps long names from wrapping inside narrow
	// columns. Extra content that cannot fit beside a title is dropped.
	iconWidth := 0
	if icon != "" {
		iconWidth = lipgloss.Width(icon) + 1
	}
	extra := opts.ExtraContent
	extraContentWidth := 0
	if extra != "" {
		extraContentWidth = lipgloss.Width(extra) + 1
		if width-iconWidth-extraContentWidth < 2 {
			extra, extraContentWidth = "", 0
		}
	}
	title = ansi.Truncate(title, max(0, width-iconWidth-extraContentWidth), "…")
	title = t.Resource.RowTitleBase.Foreground(titleColor).Render(title)

	if description != "" {
		descWidth := width - iconWidth - lipgloss.Width(title) - 1 - extraContentWidth
		if descWidth < 2 {
			description = ""
		} else {
			description = ansi.Truncate(description, descWidth, "…")
			description = t.Resource.RowDescBase.Foreground(descriptionColor).Render(description)
		}
	}

	var content []string
	if icon != "" {
		content = append(content, icon)
	}
	content = append(content, title)
	if description != "" {
		content = append(content, description)
	}
	if extra != "" {
		content = append(content, extra)
	}

	return strings.Join(content, " ")
}

// Section renders a section header with a title and a horizontal line filling
// the remaining width.
func Section(t *styles.Styles, text string, width int, info ...string) string {
	char := styles.SectionSeparator
	length := lipgloss.Width(text) + 1
	remainingWidth := width - length

	var infoText string
	if len(info) > 0 {
		infoText = strings.Join(info, " ")
		if len(infoText) > 0 {
			infoText = " " + infoText
			remainingWidth -= lipgloss.Width(infoText)
		}
	}

	text = t.Section.Title.Render(text)
	if remainingWidth > 0 {
		text = text + " " + t.Section.Line.Render(strings.Repeat(char, remainingWidth)) + infoText
	}
	return text
}

// DialogTitle renders a dialog title with a decorative line filling the
// remaining width. When the title alone exceeds the available width it is
// truncated with an ellipsis so it never wraps.
func DialogTitle(t *styles.Styles, title string, width int, fromColor, toColor color.Color) string {
	if width > 0 && lipgloss.Width(title) > width {
		return ansi.Truncate(title, width, "…")
	}
	char := "╱"
	length := lipgloss.Width(title) + 1
	remainingWidth := width - length
	if remainingWidth > 0 {
		lines := strings.Repeat(char, remainingWidth)
		lines = styles.ApplyForegroundGrad(t.Dialog.TitleLineBase, lines, fromColor, toColor)
		title = title + " " + lines
	}
	return title
}

// FormatAge formats how long ago something happened in at most a few
// cells, such as "now", "5m", "3h", "2d", "3w" or "1y", so lists of
// sessions keep their titles wide.
func FormatAge(age time.Duration) string {
	switch {
	case age < time.Minute:
		return "now"
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age/time.Minute))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age/time.Hour))
	case age < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(age/(24*time.Hour)))
	case age < 365*24*time.Hour:
		return fmt.Sprintf("%dw", int(age/(7*24*time.Hour)))
	default:
		return fmt.Sprintf("%dy", int(age/(365*24*time.Hour)))
	}
}

// TruncateMiddle shortens plain text s to width cells by replacing its
// middle with an ellipsis, keeping the start and the end that tell similar
// titles apart. It maps matched, the byte offsets of search matches in s,
// onto the result and drops the matches it cuts.
func TruncateMiddle(s string, width int, matched []int) (string, []int) {
	cells := ansi.StringWidth(s)
	if cells <= width {
		return s, matched
	}
	if width <= 0 {
		return "", nil
	}
	suffix := (width - 1) / 2
	start := ansi.Truncate(s, width-1-suffix, "")
	end := ansi.Cut(s, cells-suffix, cells)
	if ansi.StringWidth(end) > suffix {
		// Cutting inside a wide character includes it; step past it so the
		// result never exceeds width.
		end = ansi.Cut(s, cells-suffix+1, cells)
	}
	head, tail := len(start), len(s)-len(end)
	kept := make([]int, 0, len(matched))
	for _, index := range matched {
		switch {
		case index < head:
			kept = append(kept, index)
		case index >= tail:
			kept = append(kept, index-tail+head+len("…"))
		}
	}
	return start + "…" + end, kept
}
