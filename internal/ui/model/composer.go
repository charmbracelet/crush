package model

import (
	"cmp"
	"fmt"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
)

// composerFrameWidth is the number of columns the composer frame consumes on
// the left. The bottom edge adds a row that replaces the old bottom margin.
const composerFrameWidth = 1

// composerChromeHeight is the number of extra rows the composer adds around
// the textarea: a top padding row, the metadata row with its own padding row,
// the bottom edge, and the footer below the frame.
const composerChromeHeight = 5

// composerBodyPadding is the left and right inset of the composer body. The
// prompt tightens on narrow terminals so the text keeps enough room.
func (m *UI) composerBodyPadding() int {
	if m.width < 44 {
		return 1
	}
	return 2
}

// composerAttachmentRows reports the rows the attachment chip strip occupies.
func (m *UI) composerAttachmentRows() int {
	if !m.composerChromeRows() || m.attachments == nil || len(m.attachments.List()) == 0 {
		return 0
	}
	return 1
}

// composerPreviewGap is the blank row separating thumbnails from chips.
func (m *UI) composerPreviewGap() int {
	if m.composerPreviewRows() > 0 && m.composerAttachmentRows() > 0 {
		return 1
	}
	return 0
}

// composerRowsAboveTextarea is the number of body rows between the top
// padding row and the textarea.
func (m *UI) composerRowsAboveTextarea() int {
	return m.composerPreviewRows() + m.composerPreviewGap() + m.composerAttachmentRows()
}

// frameComposer wraps the editor body in the composer frame. The body must
// already be sized to width-composerFrameWidth so the frame fits inside the
// editor area.
func (m *UI) frameComposer(width int, body string) string {
	style := m.com.Styles.Editor.Frame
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

// composerChromeRows reports whether the chat composer reserves its metadata
// and footer rows. The home prompt and inline editors own their own chrome.
func (m *UI) composerChromeRows() bool {
	return m.state == uiChat && m.activeInline == nil
}

// composerMeta is the data the metadata row can show, mirroring OpenCode's
// agent, auto, model, provider, variant, speed, and limit display.
type composerMeta struct {
	agent    string
	auto     bool
	model    string
	provider string
	variant  string
	speed    string
	limit    string
}

// composerMetaDisplay gathers the metadata for the selected model.
func (m *UI) composerMetaDisplay() composerMeta {
	var d composerMeta
	if m.bangMode {
		d.agent = "Shell"
	}
	model := m.selectedLargeModel()
	if model == nil {
		return d
	}
	if d.agent == "" {
		d.agent = titlecase(model.Agent)
	}
	d.auto = m.permModeCached().SkipsPrompts()
	d.provider = m.providerDisplayName(model.ModelCfg.Provider)
	d.model = cmp.Or(model.CatwalkCfg.Name, model.ModelCfg.Model)
	d.variant = composerVariant(model)
	if model.CatwalkCfg.ContextWindow > 0 {
		d.limit = formatContextWindow(model.CatwalkCfg.ContextWindow)
	}
	return d
}

// composerMetaLayout fits the metadata into width, dropping fields in the
// same order as OpenCode: auto permissions, the provider, then the provider's
// short form, and finally truncating the model name.
func (m *UI) composerMetaLayout(width int, d composerMeta) composerMeta {
	narrow := m.width < 44
	agent := d.agent
	if narrow {
		agent = ""
	}
	provider := d.provider
	if narrow {
		provider = ""
	}

	full := d
	full.agent = agent
	full.provider = provider
	short := provider
	if i := strings.LastIndex(provider, " / "); i >= 0 {
		short = provider[i+3:]
	}

	candidates := []composerMeta{
		full,
		{agent: agent, model: d.model, provider: provider, variant: d.variant, speed: d.speed, limit: d.limit},
		{agent: agent, model: d.model, provider: short, variant: d.variant, speed: d.speed, limit: d.limit},
		{agent: agent, model: d.model, variant: d.variant, speed: d.speed, limit: d.limit},
	}
	for _, candidate := range candidates {
		if composerMetaWidth(candidate) <= width {
			return candidate
		}
	}

	prefix := 0
	if agent != "" {
		prefix = ansi.StringWidth(agent + " · ")
	}
	suffix := 0
	if d.variant != "" {
		suffix += ansi.StringWidth(" · " + d.variant)
	}
	if d.speed != "" {
		suffix += ansi.StringWidth(" · " + d.speed)
	}
	if d.limit != "" {
		suffix += ansi.StringWidth("  " + d.limit)
	}
	out := composerMeta{
		agent:   agent,
		model:   truncateMeta(d.model, max(9, width-prefix-suffix)),
		variant: d.variant,
		speed:   d.speed,
		limit:   d.limit,
	}
	return out
}

// composerMetaWidth is the flat width of a metadata layout.
func composerMetaWidth(d composerMeta) int {
	return ansi.StringWidth(composerMetaPlain(d))
}

// composerMetaPlain renders a metadata layout without styling, for measuring.
func composerMetaPlain(d composerMeta) string {
	var parts []string
	if d.agent != "" {
		parts = append(parts, d.agent)
	}
	if d.auto {
		parts = append(parts, "auto")
	}
	if d.model != "" {
		if d.agent != "" {
			parts = append(parts, "·")
		}
		parts = append(parts, d.model)
	}
	if d.provider != "" {
		parts = append(parts, d.provider)
	}
	if d.variant != "" {
		parts = append(parts, "·", d.variant)
	}
	if d.speed != "" {
		parts = append(parts, "·", d.speed)
	}
	text := strings.Join(parts, " ")
	if d.limit != "" {
		text += "  " + d.limit
	}
	return text
}

// composerMetadataRow renders the agent, provider, model, reasoning, and
// context limit line inside the composer body.
func (m *UI) composerMetadataRow(width int) string {
	if width <= 0 {
		return ""
	}
	t := m.com.Styles
	d := m.composerMetaDisplay()
	if m.bangMode {
		style := t.Editor.MetadataAgentShell
		if m.focus != uiFocusEditor {
			style = style.UnsetBold()
		}
		return ansi.Truncate(style.Render(d.agent), width, "")
	}
	if d.agent == "" && !d.auto && d.model == "" && d.limit == "" {
		return ""
	}
	d = m.composerMetaLayout(width, d)

	gap := func() string { return t.Editor.MetadataModel.UnsetForeground().Render(" ") }
	dim := t.Editor.MetadataDot
	base := t.Editor.MetadataModel

	var b strings.Builder
	write := func(s string) { b.WriteString(s) }

	if d.agent != "" {
		write(t.Editor.MetadataAgent.Render(d.agent))
	}
	if d.auto {
		if d.agent != "" {
			write(gap())
		}
		write(dim.Render("auto"))
	}
	if d.model != "" {
		if d.agent != "" || d.auto {
			write(gap())
			write(dim.Render("·"))
			write(gap())
		}
		write(base.Render(d.model))
		if d.provider != "" {
			write(gap())
			write(dim.Render(d.provider))
		}
		if d.variant != "" {
			write(gap())
			write(dim.Render("·"))
			write(gap())
			write(t.Editor.FooterWarn.Render(d.variant))
		}
		if d.speed != "" {
			write(gap())
			write(dim.Render("·"))
			write(gap())
			write(base.Render(d.speed))
		}
		if d.limit != "" {
			write(gap())
			write(gap())
			write(t.Editor.MetadataLimit.Render(d.limit))
		}
	}
	return ansi.Truncate(b.String(), width, "")
}

// composerFooterRow renders the run state while the agent or a subagent
// works, or the working directory and branch while everything is idle. It
// sits below the frame.
func (m *UI) composerFooterRow(width int) string {
	if width <= 0 {
		return ""
	}
	t := m.com.Styles

	// A subagent keeps the session busy even after the main agent returns,
	// so the footer must keep saying so rather than fall back to cwd:branch
	// (DESIGN.md §7.2).
	subagents := m.subAgentsRunning
	mainBusy := m.isAgentBusy()
	if mainBusy || subagents > 0 {
		spinner := t.Editor.MetadataAgent.Render("[⋯]")
		if m.bangMode {
			spinner = t.Editor.MetadataAgentShell.Render("[⋯]")
		}
		var parts []string
		if mainBusy {
			key := t.Editor.MetadataModel.Render("esc ")
			label := t.Editor.Footer.Render("interrupt")
			if m.isCanceling {
				spinner = t.Editor.FooterWarn.Render("[⋯]")
				key = t.Editor.FooterWarn.Render("esc ")
				label = t.Editor.FooterWarn.Render("again to interrupt")
			}
			parts = append(parts, key+label)
		}
		if subagents > 0 {
			parts = append(parts, t.Editor.Footer.Render(subagentWorkingLabel(subagents)))
		}
		line := spinner + " " + strings.Join(parts, "  ")
		if mainBusy && !m.isCanceling {
			if _, ok := m.chat.BackgroundableShell(); ok {
				line += "  " + t.Editor.Footer.Render("Press ") +
					t.Editor.MetadataModel.Render(m.backgroundKeyLabel()) +
					t.Editor.Footer.Render(" to run this in the background")
			}
		}
		return ansi.Truncate(line, width, "…")
	}

	label := home.Short(m.com.Workspace.WorkingDir())
	if branch := m.gitBranchLabel(); branch != "" {
		label += ":" + branch
	}
	if source := m.composerSourceLabel(); source != "" {
		label += "  " + source
	}
	return t.Editor.Footer.Render(ansi.Truncate(label, width, "…"))
}

// subagentWorkingLabel names the subagents the footer is waiting on, using
// the singular for one.
func subagentWorkingLabel(n int) string {
	if n == 1 {
		return "1 subagent working"
	}
	return fmt.Sprintf("%d subagents working", n)
}

// composerSourceLabel summarizes the attachments feeding the prompt, or ""
// when there is no source. It never invents editor context: Crush has no IDE
// integration (DESIGN.md §7.2).
func (m *UI) composerSourceLabel() string {
	if m.attachments == nil {
		return ""
	}
	list := m.attachments.List()
	switch len(list) {
	case 0:
		return ""
	case 1:
		if name := list[0].FileName; name != "" {
			return name
		}
		return "1 attachment"
	default:
		return fmt.Sprintf("%d attachments", len(list))
	}
}

// backgroundKeyLabel returns the configured key that moves a running shell
// to the background.
func (m *UI) backgroundKeyLabel() string {
	if help := m.keyMap.Chat.Background.Help(); help.Key != "" {
		return help.Key
	}
	return strings.Join(m.keyMap.Chat.Background.Keys(), "/")
}

// providerDisplayName returns the configured provider name, falling back to
// its ID when the provider is not in the config.
func (m *UI) providerDisplayName(id string) string {
	if id == "" {
		return ""
	}
	if cfg := m.com.Config(); cfg != nil {
		if provider, ok := cfg.Providers.Get(id); ok {
			return cmp.Or(provider.Name, id)
		}
	}
	return id
}

// composerVariant renders the active reasoning level for the metadata row.
func composerVariant(model *workspace.AgentModel) string {
	if model == nil || !model.CatwalkCfg.CanReason() {
		return ""
	}
	if len(model.CatwalkCfg.Reasoning.EffortLevels) == 0 {
		if model.ModelCfg.Think {
			return "Thinking"
		}
		return ""
	}
	effort := cmp.Or(model.ModelCfg.ReasoningEffort, model.CatwalkCfg.Reasoning.DefaultEffortLevel)
	return common.FormatReasoningEffort(effort)
}

// titlecase upper-cases the first rune of an agent ID.
func titlecase(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// truncateMeta shortens a metadata field to width, dropping the trailing
// space before the ellipsis.
func truncateMeta(text string, width int) string {
	if ansi.StringWidth(text) <= width {
		return text
	}
	out := ""
	for _, r := range text {
		if ansi.StringWidth(out+string(r))+1 > width {
			break
		}
		out += string(r)
	}
	return strings.TrimRight(out, " ") + "…"
}

// formatContextWindow renders a token limit with K/M units.
func formatContextWindow(tokens int64) string {
	switch {
	case tokens >= 1_000_000:
		return fmt.Sprintf("%.1fM context", float64(tokens)/1_000_000)
	case tokens >= 1_000:
		return fmt.Sprintf("%dK context", tokens/1_000)
	default:
		return fmt.Sprintf("%d context", tokens)
	}
}

// composerBodyStyle is the styled surface the prompt body sits on. Its width
// includes the horizontal padding.
func (m *UI) composerBodyStyle(width int) lipgloss.Style {
	pad := m.composerBodyPadding()
	bodyWidth := max(0, width-composerFrameWidth)
	return m.com.Styles.Editor.ComposerBody.
		Width(bodyWidth).
		Padding(0, pad).
		PaddingTop(1)
}

// composerAutocompleteVisible reports whether the completion popup fits. Like
// OpenCode, a prompt shorter than 14 rows keeps the popup out of the way.
func (m *UI) composerAutocompleteVisible() bool {
	if m.isHome() || !m.completionsOpen || !m.completions.HasItems() {
		return false
	}
	return m.layout.editor.Dy() >= 14
}
