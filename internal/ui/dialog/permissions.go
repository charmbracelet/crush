package dialog

import (
	"image"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
)

// PermissionsID is the identifier for the permissions dialog.
const PermissionsID = "permissions"

// PermissionAction represents the user's response to a permission request.
type PermissionAction string

const (
	PermissionAllow           PermissionAction = "allow"
	PermissionAllowForSession PermissionAction = "allow_session"
	PermissionDeny            PermissionAction = "deny"
)

// Permissions represents a dialog for permission requests.
type Permissions struct {
	com          *common.Common
	windowWidth  int // Terminal window dimensions.
	windowHeight int
	fullscreen   bool // true when dialog is fullscreen

	permission     permission.PermissionRequest
	selectedOption int // 0: Allow, 1: Allow for session, 2: Deny

	viewport      viewport.Model
	viewportDirty bool // true when viewport content needs to be re-rendered
	viewportWidth int
	// contentCache holds rendered non-diff content by width; see
	// renderContent.
	contentCache map[int]string

	// Diff view state.
	diffSplitMode        *bool // nil means use default based on width
	defaultDiffSplitMode bool  // default split mode based on width
	diffXOffset          int   // horizontal scroll offset for diff view
	unifiedDiffContent   string
	splitDiffContent     string

	// bar is the content's scrollbar, buttons where each button was last
	// drawn on the screen, hovered the one under the pointer, counted from
	// 1; 0 for none, and pressed the one a held press began on.
	bar     viewBar
	buttons []image.Rectangle
	hovered int
	pressed common.ButtonPress

	help   help.Model
	keyMap permissionsKeyMap
}

type permissionsKeyMap struct {
	Left             key.Binding
	Right            key.Binding
	Tab              key.Binding
	Select           key.Binding
	Allow            key.Binding
	AllowSession     key.Binding
	Deny             key.Binding
	Close            key.Binding
	ToggleDiffMode   key.Binding
	ToggleFullscreen key.Binding
	ScrollUp         key.Binding
	ScrollDown       key.Binding
	ScrollLeft       key.Binding
	ScrollRight      key.Binding
	Choose           key.Binding
	Scroll           key.Binding
}

func defaultPermissionsKeyMap() permissionsKeyMap {
	return permissionsKeyMap{
		Left: key.NewBinding(
			key.WithKeys("left", "h"),
			key.WithHelp("←", "previous"),
		),
		Right: key.NewBinding(
			key.WithKeys("right", "l"),
			key.WithHelp("→", "next"),
		),
		Tab: key.NewBinding(
			key.WithKeys("tab"),
			key.WithHelp("tab", "next option"),
		),
		Select: key.NewBinding(
			// ctrl+y is deliberately absent: it is the global yolo-mode
			// toggle, and dialogs see keys first, so accepting it here
			// turns "stop asking me" into "approve this one".
			key.WithKeys("enter"),
			key.WithHelp("enter", "confirm"),
		),
		Allow: key.NewBinding(
			key.WithKeys("a", "A", "ctrl+a"),
			key.WithHelp("a", "allow"),
		),
		AllowSession: key.NewBinding(
			key.WithKeys("s", "S", "ctrl+s"),
			key.WithHelp("s", "allow session"),
		),
		Deny: key.NewBinding(
			key.WithKeys("d", "D"),
			key.WithHelp("d", "deny"),
		),
		// Esc refuses the request, so say so rather than "exit".
		Close: escKey("deny"),
		ToggleDiffMode: key.NewBinding(
			key.WithKeys("t"),
			key.WithHelp("t", "toggle diff view"),
		),
		ToggleFullscreen: key.NewBinding(
			key.WithKeys("f"),
			key.WithHelp("f", "toggle fullscreen"),
		),
		ScrollUp: key.NewBinding(
			key.WithKeys("shift+up", "K"),
			key.WithHelp("shift+↑", "scroll up"),
		),
		ScrollDown: key.NewBinding(
			key.WithKeys("shift+down", "J"),
			key.WithHelp("shift+↓", "scroll down"),
		),
		ScrollLeft: key.NewBinding(
			key.WithKeys("shift+left", "H"),
			key.WithHelp("shift+←", "scroll left"),
		),
		ScrollRight: key.NewBinding(
			key.WithKeys("shift+right", "L"),
			key.WithHelp("shift+→", "scroll right"),
		),
		Choose: key.NewBinding(
			key.WithKeys("left", "right"),
			key.WithHelp("←/→", "choose"),
		),
		Scroll: key.NewBinding(
			key.WithKeys("shift+left", "shift+down", "shift+up", "shift+right"),
			key.WithHelp("shift+←↓↑→", "scroll"),
		),
	}
}

// permissionOption describes one button in the dialog. The slice index is
// what selectedOption holds, so the buttons, the keyboard cursor, and the
// action they resolve to cannot drift apart.
type permissionOption struct {
	text           string
	underlineIndex int
	action         PermissionAction
}

// permissionOptions are the dialog's buttons in display order.
var permissionOptions = []permissionOption{
	{"Allow", 0, PermissionAllow},
	{"Allow for Session", 10, PermissionAllowForSession},
	{"Deny", 0, PermissionDeny},
}

// optionIndex returns the position of the button that resolves to action.
func optionIndex(action PermissionAction) int {
	for i, o := range permissionOptions {
		if o.action == action {
			return i
		}
	}
	return 0
}

// defaultSelectedOption picks the button the cursor starts on. A flagged
// request starts on Deny so that answering the prompt by reflex refuses
// instead of approving.
func defaultSelectedOption(perm permission.PermissionRequest) int {
	if perm.Danger != "" {
		return optionIndex(PermissionDeny)
	}
	return optionIndex(PermissionAllow)
}

var _ Dialog = (*Permissions)(nil)

// PermissionsOption configures the permissions dialog.
type PermissionsOption func(*Permissions)

// WithDiffMode sets the initial diff mode (split or unified).
func WithDiffMode(split bool) PermissionsOption {
	return func(p *Permissions) {
		p.diffSplitMode = &split
	}
}

// SetDiffMode changes the diff mode of an open dialog. Without one, the width
// decides.
func (p *Permissions) SetDiffMode(mode string) {
	p.diffSplitMode = nil
	if mode != "" {
		WithDiffMode(mode == config.DiffModeSplit)(p)
	}
	p.viewportDirty = true
}

// workingDir returns the session's working directory, or "" when the dialog
// has no workspace attached.
func (p *Permissions) workingDir() string {
	if p.com == nil || p.com.Workspace == nil {
		return ""
	}
	return p.com.Workspace.WorkingDir()
}

// NewPermissions creates a new permissions dialog.
func NewPermissions(com *common.Common, perm permission.PermissionRequest, opts ...PermissionsOption) *Permissions {
	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()

	km := defaultPermissionsKeyMap()

	// Configure viewport with matching keybindings.
	vp := viewport.New()
	vp.KeyMap = viewport.KeyMap{
		Up:    km.ScrollUp,
		Down:  km.ScrollDown,
		Left:  km.ScrollLeft,
		Right: km.ScrollRight,
		// Disable other viewport keys to avoid conflicts with dialog shortcuts.
		PageUp:       key.NewBinding(key.WithDisabled()),
		PageDown:     key.NewBinding(key.WithDisabled()),
		HalfPageUp:   key.NewBinding(key.WithDisabled()),
		HalfPageDown: key.NewBinding(key.WithDisabled()),
	}

	p := &Permissions{
		com:            com,
		permission:     perm,
		selectedOption: defaultSelectedOption(perm),
		viewport:       vp,
		help:           h,
		keyMap:         km,
	}

	for _, opt := range opts {
		opt(p)
	}

	return p
}

// Calculate usable content width (dialog border + horizontal padding).
func (p *Permissions) calculateContentWidth(width int) int {
	t := p.com.Styles
	const dialogHorizontalPadding = 2
	return width - t.Dialog.View.GetHorizontalFrameSize() - dialogHorizontalPadding
}

// ID implements [Dialog].
func (*Permissions) ID() string {
	return PermissionsID
}

// ToolCallID returns the tool call ID associated with this dialog's
// permission request.
func (p *Permissions) ToolCallID() string {
	return p.permission.ToolCallID
}

// RequestID returns the ID of the permission request this dialog answers.
func (p *Permissions) RequestID() string {
	return p.permission.ID
}

// HandleMsg implements [Dialog].
func (p *Permissions) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, p.keyMap.Close):
			// Escape denies the permission request.
			return p.respond(PermissionDeny)
		case key.Matches(msg, p.keyMap.Right), key.Matches(msg, p.keyMap.Tab):
			p.selectedOption = (p.selectedOption + 1) % len(permissionOptions)
		case key.Matches(msg, p.keyMap.Left):
			// Step forward by one short of a full cycle to avoid negative
			// modulo.
			p.selectedOption = (p.selectedOption + len(permissionOptions) - 1) % len(permissionOptions)
		case key.Matches(msg, p.keyMap.Select):
			return p.selectCurrentOption()
		case key.Matches(msg, p.keyMap.Allow):
			return p.respond(PermissionAllow)
		case key.Matches(msg, p.keyMap.AllowSession):
			return p.respond(PermissionAllowForSession)
		case key.Matches(msg, p.keyMap.Deny):
			return p.respond(PermissionDeny)
		case key.Matches(msg, p.keyMap.ToggleDiffMode):
			if p.hasDiffView() {
				newMode := !p.isSplitMode()
				p.diffSplitMode = &newMode
				p.viewportDirty = true
			}
		case key.Matches(msg, p.keyMap.ToggleFullscreen):
			if p.hasDiffView() {
				p.fullscreen = !p.fullscreen
			}
		case key.Matches(msg, p.keyMap.ScrollDown):
			p.viewport, _ = p.viewport.Update(msg)
		case key.Matches(msg, p.keyMap.ScrollUp):
			p.viewport, _ = p.viewport.Update(msg)
		case key.Matches(msg, p.keyMap.ScrollLeft):
			if p.hasDiffView() {
				p.scrollLeft()
			} else {
				p.viewport, _ = p.viewport.Update(msg)
			}
		case key.Matches(msg, p.keyMap.ScrollRight):
			if p.hasDiffView() {
				p.scrollRight()
			} else {
				p.viewport, _ = p.viewport.Update(msg)
			}
		}
	case common.CoalescedWheelMsg:
		// The wheel scrolls the request as far as it turned, both ways
		// at once, while the pointer is over it. Only a diff is wider
		// than the dialog.
		if !p.bar.wheelOver(msg.Mouse.X, msg.Mouse.Y) {
			break
		}
		p.viewport.SetYOffset(p.viewport.YOffset() + int(msg.DeltaY))
		if steps := int(msg.DeltaX); steps != 0 && p.hasDiffView() {
			p.diffXOffset = max(0, p.diffXOffset+steps*horizontalScrollStep)
			p.viewportDirty = true
		}
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		// A click on a button chooses it, as its key does, once it is
		// released over the button it was pressed on.
		if top, ok := p.bar.update(msg, p.viewport.YOffset(), p.viewport.TotalLineCount()); ok {
			p.viewport.SetYOffset(top)
		} else if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft {
			p.pressed.Press(p.buttonAt(click.X, click.Y))
		} else if motion, ok := msg.(tea.MouseMotionMsg); ok {
			p.pressed.Point(p.buttonAt(motion.X, motion.Y))
		} else if release, ok := msg.(tea.MouseReleaseMsg); ok {
			if i := p.pressed.Release(release.Button, p.buttonAt(release.X, release.Y)); i >= 0 {
				return p.respond(permissionOptions[i].action)
			}
		}
	default:
		// Pass unhandled keys to viewport for non-diff content scrolling.
		if !p.hasDiffView() {
			p.viewport, _ = p.viewport.Update(msg)
			p.viewportDirty = true
		}
	}

	return nil
}

// Hover implements [HoverDialog].
func (p *Permissions) Hover(x, y int) bool {
	hovered := p.buttonAt(x, y) + 1
	changed := hovered != p.hovered
	p.hovered = hovered
	return p.bar.hover(x, y) || changed
}

// buttonAt returns the index of the button at x, y, or -1.
func (p *Permissions) buttonAt(x, y int) int {
	for i, r := range p.buttons {
		if image.Pt(x, y).In(r) {
			return i
		}
	}
	return -1
}

func (p *Permissions) selectCurrentOption() tea.Msg {
	if p.selectedOption < 0 || p.selectedOption >= len(permissionOptions) {
		// Only reachable through a bug, and refusing is the safe way to
		// be wrong.
		return p.respond(PermissionDeny)
	}
	return p.respond(permissionOptions[p.selectedOption].action)
}

func (p *Permissions) respond(action PermissionAction) tea.Msg {
	return ActionPermissionResponse{
		Permission: p.permission,
		Action:     action,
	}
}

func (p *Permissions) hasDiffView() bool {
	switch p.permission.ToolName {
	case tools.EditToolName, tools.WriteToolName, tools.ReplaceSymbolToolName:
		return !p.describedAsText()
	}
	return false
}

// describedAsText reports whether the request says what the call does in
// words, as that of a plugin does even if it took the place of a tool that
// the dialog knows.
func (p *Permissions) describedAsText() bool {
	_, ok := p.permission.Params.(string)
	return ok
}

func (p *Permissions) isSplitMode() bool {
	if p.diffSplitMode != nil {
		return *p.diffSplitMode
	}
	return p.defaultDiffSplitMode
}

const horizontalScrollStep = 5

func (p *Permissions) scrollLeft() {
	p.diffXOffset = max(0, p.diffXOffset-horizontalScrollStep)
	p.viewportDirty = true
}

func (p *Permissions) scrollRight() {
	p.diffXOffset += horizontalScrollStep
	p.viewportDirty = true
}

// Draw implements [Dialog].
func (p *Permissions) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := p.com.Styles
	width, maxHeight, forceFullscreen := p.dialogSize(area)
	dialogStyle := t.Dialog.View.Width(width).Padding(0, 1)
	// The dialog fills the screen when forced small or when a diff is
	// expanded; center the buttons then instead of hugging the far edge.
	fullscreen := forceFullscreen || (p.fullscreen && p.hasDiffView())

	contentWidth := p.calculateContentWidth(width)
	header := p.renderHeader(contentWidth)
	buttons := p.renderButtons(contentWidth, fullscreen)
	// Pack the hints to the content width so they truncate cleanly instead
	// of overflowing. The dialog frame supplies the padding, so this renders
	// the hint line without the extra help view inset that renderDialogHelp
	// applies for RenderContext dialogs.
	helpView := shortHelpLine(&p.help, p.ShortHelp(), contentWidth)

	p.defaultDiffSplitMode = width >= splitModeMinWidth

	// Pre-render content to measure its actual height, then fit the
	// scrollable viewport into whatever height the fixed chrome leaves.
	renderedContent := p.renderContent(contentWidth)
	contentHeight := lipgloss.Height(renderedContent)
	// Diffs always fill the remaining height, and their pre-rendered
	// height can be stale here, so they always ask for the full minimum.
	minContent := min(contentHeight, minContentLines)
	if p.hasDiffView() {
		minContent = minContentLines
	}
	// The compact row replaces stacked buttons in a short window, when it
	// fits the content width.
	var compact buttonBlock
	compactViews := p.buttonViews(1)
	if row := strings.Join(compactViews, " "); lipgloss.Width(row) <= contentWidth {
		compact = layoutButtons(compactViews, " ", contentWidth, lipgloss.Center)
	}
	// Simple content asks for its full height; diffs only for the minimum,
	// since they fill whatever is left anyway.
	wantContent := contentHeight
	if p.hasDiffView() {
		wantContent = minContent
	}
	chrome := fitChrome(maxHeight-dialogStyle.GetVerticalFrameSize(), wantContent, minContent,
		permChrome{header: header, buttons: buttons.view, help: helpView, gapAbove: true, gapBelow: true, helpGap: true}, compact.view)
	fixedHeight := chrome.height() + dialogStyle.GetVerticalFrameSize()
	availableHeight := p.contentViewportHeight(maxHeight, fixedHeight, contentHeight)

	// Determine if scrollbar is needed.
	needsScrollbar := p.hasDiffView() || contentHeight > availableHeight
	viewportWidth := contentWidth
	if needsScrollbar {
		viewportWidth = contentWidth - 1 // Reserve space for scrollbar.
	}

	if p.viewport.Width() != viewportWidth {
		// Mark content as dirty if width has changed.
		p.viewportDirty = true
		renderedContent = p.renderContent(viewportWidth)
	}

	var content string
	p.viewport.SetWidth(viewportWidth)
	p.viewport.SetHeight(availableHeight)
	if p.viewportDirty {
		p.viewport.SetContent(renderedContent)
		p.viewportWidth = p.viewport.Width()
		p.viewportDirty = false
	} else {
		// SetHeight does not clamp the offset; only SetContent does. Re-set
		// it so a taller viewport does not stay scrolled past the end.
		p.viewport.SetYOffset(p.viewport.YOffset())
	}
	content = p.viewport.View()
	if needsScrollbar {
		content = joinScrollbar(t, &p.bar.ScrollBar, content, availableHeight, p.viewport.TotalLineCount(), p.viewport.YOffset())
	}

	innerContent := lipgloss.JoinVertical(lipgloss.Left, chrome.parts(content)...)
	view := dialogStyle.Render(innerContent)
	DrawCenterCursor(scr, area, view, nil)

	// Record where the scrollbar and the buttons were drawn. The style's
	// width is the view's, so only its height needs measuring.
	h := strings.Count(view, "\n") + 1
	box := common.CenterRect(area, min(width, area.Dx()), min(h, area.Dy()))
	x := box.Min.X + dialogStyle.GetMarginLeft() + dialogStyle.GetBorderLeftSize() + dialogStyle.GetPaddingLeft()
	y := box.Min.Y + dialogStyle.GetMarginTop() + dialogStyle.GetBorderTopSize() + dialogStyle.GetPaddingTop() +
		lipgloss.Height(chrome.header)
	p.bar.area, p.bar.view = image.Rectangle{}, image.Rectangle{}
	if content != "" {
		if chrome.gapAbove {
			y++
		}
		p.bar.view = image.Rect(x, y, x+viewportWidth, y+availableHeight).Intersect(box)
		if needsScrollbar && p.viewport.TotalLineCount() > availableHeight {
			p.bar.area = image.Rect(x+viewportWidth, y, x+viewportWidth+1, y+availableHeight).Intersect(box)
			p.bar.paintGrip(scr, t)
		}
		y += lipgloss.Height(content)
		if chrome.gapBelow {
			y++
		}
	}
	p.buttons = buttons.spots
	if chrome.buttons != buttons.view {
		p.buttons = compact.spots
	}
	for i, r := range p.buttons {
		p.buttons[i] = r.Add(image.Pt(x, y)).Intersect(box)
	}
	return nil
}

func (p *Permissions) canScroll() bool {
	if p.hasDiffView() {
		// Diff views can always scroll.
		return true
	}
	// For non-diff content, check if viewport has scrollable content.
	return !p.viewport.AtTop() || !p.viewport.AtBottom()
}

// ShortHelp implements [help.KeyMap].
func (p *Permissions) ShortHelp() []key.Binding {
	// A narrow help line moves esc to the front on its own.
	bindings := []key.Binding{p.keyMap.Choose, p.keyMap.Select, p.keyMap.Close}

	if p.canScroll() {
		bindings = append(bindings, p.keyMap.Scroll)
	}

	if p.hasDiffView() {
		bindings = append(
			bindings,
			p.keyMap.ToggleDiffMode,
			p.keyMap.ToggleFullscreen,
		)
	}

	return bindings
}

// FullHelp implements [help.KeyMap].
func (p *Permissions) FullHelp() [][]key.Binding {
	return [][]key.Binding{p.ShortHelp()}
}
