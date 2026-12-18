package dialog

import (
	"image"
	_ "image/jpeg" // register JPEG format
	_ "image/png"  // register PNG format
	"os"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/filepicker"
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/ui/common"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// FilePickerID is the identifier for the FilePicker dialog.
const FilePickerID = "filepicker"

// FilePicker is a dialog that allows users to select files or directories.
type FilePicker struct {
	com *common.Common

	imgEnc                      fimage.Encoding
	imgPrevWidth, imgPrevHeight int
	cellSizeW, cellSizeH        int

	fp              filepicker.Model
	help            help.Model
	previewingImage bool // indicates if an image is being previewed
	isTmux          bool

	// previewKey is the preview last requested; a load is scheduled only
	// when it changes. previewGen is bumped with it so loads for previews
	// the user has already moved past skip decoding.
	previewKey filePickerPreviewKey
	previewGen atomic.Uint64

	// pointer is the pointer over the picker; shown is how many rows the
	// list showed when last drawn, and picked which of them is highlighted,
	// or -1.
	pointer       pickerPointer
	shown, picked int

	km struct {
		Select,
		Down,
		Up,
		Forward,
		Backward,
		Navigate,
		Close key.Binding
	}
}

// CellSize returns the cell size used for image rendering.
func (f *FilePicker) CellSize() fimage.CellSize {
	return fimage.CellSize{
		Width:  f.cellSizeW,
		Height: f.cellSizeH,
	}
}

var _ Dialog = (*FilePicker)(nil)

// NewFilePicker creates a new [FilePicker] dialog.
func NewFilePicker(com *common.Common) (*FilePicker, tea.Cmd) {
	f := new(FilePicker)
	f.com = com

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()

	f.help = help

	f.km.Select = key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "accept"),
	)
	f.km.Down = key.NewBinding(
		key.WithKeys("down", "j"),
		key.WithHelp("↓/j", "move down"),
	)
	f.km.Up = key.NewBinding(
		key.WithKeys("up", "k"),
		key.WithHelp("↑/k", "move up"),
	)
	f.km.Forward = key.NewBinding(
		key.WithKeys("right", "l"),
		key.WithHelp("→/l", "move forward"),
	)
	f.km.Backward = key.NewBinding(
		key.WithKeys("left", "h"),
		key.WithHelp("←/h", "move backward"),
	)
	f.km.Navigate = key.NewBinding(
		key.WithKeys("right", "l", "left", "h", "up", "k", "down", "j"),
		key.WithHelp("↑/↓/←/→", "navigate"),
	)
	f.km.Close = CloseKey

	fp := filepicker.New()
	fp.AllowedTypes = common.AllowedImageTypes
	fp.ShowPermissions = false
	fp.ShowSize = false
	fp.AutoHeight = false
	fp.Styles = com.Styles.FilePicker
	fp.Cursor = ""
	fp.CurrentDirectory = f.WorkingDir()

	f.fp = fp

	return f, f.fp.Init()
}

// SetImageCapabilities sets the image capabilities for the [FilePicker].
func (f *FilePicker) SetImageCapabilities(caps *common.Capabilities) {
	if caps != nil {
		if caps.SupportsKittyGraphics() {
			f.imgEnc = fimage.EncodingKitty
		}
		f.cellSizeW, f.cellSizeH = caps.CellSize()
		_, f.isTmux = caps.Env.LookupEnv("TMUX")
	}
}

// WorkingDir returns the current working directory of the [FilePicker].
func (f *FilePicker) WorkingDir() string {
	wd := f.com.Workspace.WorkingDir()
	if len(wd) > 0 {
		return wd
	}

	cwd, err := os.Getwd()
	if err != nil {
		return home.Dir()
	}

	return cwd
}

// ShortHelp returns the short help key bindings for the [FilePicker] dialog.
func (f *FilePicker) ShortHelp() []key.Binding {
	return dialogHelp(f.km.Select, f.km.Close, f.km.Navigate)
}

// FullHelp returns the full help key bindings for the [FilePicker] dialog.
func (f *FilePicker) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{
			f.km.Select,
			f.km.Down,
			f.km.Up,
			f.km.Forward,
		},
		{
			f.km.Backward,
			f.km.Close,
		},
	}
}

// ID returns the identifier of the [FilePicker] dialog.
func (f *FilePicker) ID() string {
	return FilePickerID
}

// HandleMsg updates the [FilePicker] dialog based on the given message.
func (f *FilePicker) HandleMsg(msg tea.Msg) Action {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, f.km.Close):
			return ActionClose{}
		}
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		picked := f.picked
		k, ok := f.pointer.update(f.rows(), msg)
		f.move(f.picked - picked)
		if ok {
			return f.HandleMsg(k)
		}
	case common.CoalescedWheelMsg:
		if image.Pt(msg.Mouse.X, msg.Mouse.Y).In(f.pointer.box) {
			f.move(int(msg.DeltaY))
		}
	}

	var cmd tea.Cmd
	f.fp, cmd = f.fp.Update(msg)
	// The UI discards the actions returned for these messages, so a load
	// scheduled there would never run while its key stayed recorded,
	// leaving the preview stuck. The file list ignores them, so nothing
	// about the preview changes on those anyway.
	if !actionDiscarded(msg) {
		if loadCmd := f.updatePreview(); loadCmd != nil {
			cmds = append(cmds, loadCmd)
		}
	}
	if cmd != nil {
		cmds = append(cmds, cmd)
	}

	if didSelect, path := f.fp.DidSelectFile(msg); didSelect {
		return ActionFilePickerSelected{Path: path}
	}
	if _, ok := msg.(tea.MouseClickMsg); ok {
		return ActionHighlight{tea.Batch(cmds...)}
	}

	return ActionCmd{tea.Batch(cmds...)}
}

// actionDiscarded reports whether the UI drops the action a dialog returns
// for msg: it routes mouse motion and mouse release messages to dialogs
// without dispatching what they return.
func actionDiscarded(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		return true
	}
	return false
}

// Hover implements [HoverDialog].
func (f *FilePicker) Hover(x, y int) bool { return f.pointer.hover(f.rows(), x, y) }

// rows is the file list as last drawn, for the pointer: any row showing a
// file a click highlights.
func (f *FilePicker) rows() rowWindow {
	top, count := 0, f.shown
	if f.picked < 0 {
		count = 0
	}
	return rowWindow{top: &top, selected: &f.picked, count: count, width: f.pointer.rows.Dx(), height: count}
}

// move moves the highlight n files down, or up when n is negative, as the
// arrow keys do, scrolling the list to keep it in view.
func (f *FilePicker) move(n int) {
	k := tea.KeyPressMsg{Code: tea.KeyDown}
	if n < 0 {
		k.Code, n = tea.KeyUp, -n
	}
	for range n {
		f.fp, _ = f.fp.Update(k)
	}
}

// shownFiles returns the rows of the list view, cut to width so that none
// wraps, and which of them is highlighted, or -1: the list starts every
// other row with a blank cursor.
func shownFiles(view string, width int, blank string, highlighted bool) ([]string, int) {
	rows := strings.Split(view, "\n")
	picked := -1
	for i, row := range rows {
		if ansi.StringWidth(strings.TrimRight(ansi.Strip(row), " ")) > width {
			rows[i] = ansi.Truncate(row, width, "…")
		}
		if picked < 0 && highlighted && !strings.HasPrefix(row, blank) {
			picked = i
		}
	}
	return rows, picked
}

const (
	filePickerMinWidth  = 70
	filePickerMinHeight = 10
	// filePickerMinPreviewHeight is the shortest image preview worth
	// showing; below it the preview is hidden to leave room for files.
	filePickerMinPreviewHeight = 5
)

// Draw renders the [FilePicker] dialog as a string.
func (f *FilePicker) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := f.com.Styles
	width := max(0, min(filePickerMinWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	innerWidth := width - t.Dialog.View.GetHorizontalFrameSize()

	const gap = 1
	rc := NewRenderContext(t, width)
	rc.Gap = gap
	rc.Title = "Add Image"
	rc.Help = renderDialogHelp(t, &f.help, f, innerWidth)
	// Give the file list its rows first so it is never pushed off-screen.
	avail := max(0, area.Dy()-rc.ChromeHeight())
	height := min(filePickerMinHeight, avail)

	// Preview in the height left. Once it is down to its minimum the file
	// list gives up rows to keep it, down to as many rows as the preview's
	// minimum, so the preview is not dropped while the list still has
	// rows to spare; below that the preview is hidden. The size is
	// recorded even before the directory has loaded, so the message that
	// lists it already schedules the preview load: no later message is
	// guaranteed to follow.
	previewFrame := t.Dialog.ImagePreview.GetVerticalFrameSize()
	imgPrevHeight := min(
		filePickerMinHeight*2-previewFrame,
		avail-height-gap-previewFrame,
	)
	if short := filePickerMinPreviewHeight - imgPrevHeight; short > 0 {
		if spare := height - filePickerMinPreviewHeight; spare >= short {
			height -= short
			imgPrevHeight = filePickerMinPreviewHeight
		} else {
			imgPrevHeight = 0
		}
	}
	imgPrevWidth := innerWidth - t.Dialog.ImagePreview.GetHorizontalFrameSize()
	f.imgPrevWidth = imgPrevWidth
	f.imgPrevHeight = imgPrevHeight
	f.setListHeight(height)

	// A name too long for the list is cut rather than wrapped, so that
	// each file keeps to one row, as the pointer counts on. Each row
	// starts with two columns of cursor.
	cut := func(s string) string { return ansi.Truncate(s, innerWidth-2, "…") }
	styles := t.FilePicker
	styles.File = styles.File.Width(innerWidth).Transform(cut)
	styles.Directory = styles.Directory.Width(innerWidth).Transform(cut)
	styles.Selected = styles.Selected.PaddingLeft(1).Width(innerWidth).Transform(cut)
	styles.DisabledSelected = styles.DisabledSelected.PaddingLeft(1).Width(innerWidth).Transform(cut)
	f.fp.Styles = styles

	// Show the preview only once there is something highlighted.
	if imgPrevHeight > 0 && f.fp.HighlightedPath() != "" {
		imgPreview := t.Dialog.ImagePreview.Align(lipgloss.Center).Width(innerWidth).Render(f.imagePreview(imgPrevWidth, imgPrevHeight))
		rc.AddPart(imgPreview)
	}

	// Trim only trailing blank rows: leading spaces are the list's own
	// left padding (e.g. before "Empty directory").
	blank := styles.Cursor.Render(" ") + " "
	rows, picked := shownFiles(strings.TrimRight(f.fp.View(), " \n"), innerWidth, blank, f.fp.HighlightedPath() != "")
	f.shown, f.picked = len(rows), picked
	files := strings.Join(rows, "\n")
	if f.pointer.lit = f.pointer.litRow(f.rows()); f.pointer.lit > 0 {
		files = lightRow(files, f.pointer.lit-1, t.Dialog.HoverItem)
	}
	rc.AddPart(files)

	view := rc.Render()

	DrawCenter(scr, area, view)

	// The files are the last part, above the help.
	w, h := lipgloss.Size(view)
	box := common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	vs := rc.ViewStyle
	bottom := box.Max.Y - vs.GetMarginBottom() - vs.GetBorderBottomSize() - vs.GetPaddingBottom()
	if rc.Help != "" {
		bottom -= lipgloss.Height(rc.Help) + gap
	}
	left := box.Min.X + vs.GetMarginLeft() + vs.GetBorderLeftSize() + vs.GetPaddingLeft()
	f.pointer.box = box
	f.pointer.rows = image.Rect(left, bottom-f.shown, left+innerWidth, bottom).Intersect(box)
	return nil
}

// setListHeight sizes the file list to height rows. The list's own
// SetHeight only ever lowers the last visible row, so a list that shrank
// would stay short once there is room again; a window size message makes
// it recompute the visible rows from the first one. The picker's height is
// managed here, so the message changes nothing else.
func (f *FilePicker) setListHeight(height int) {
	f.fp.SetHeight(height)
	f.fp, _ = f.fp.Update(tea.WindowSizeMsg{Height: height})
}

// imagePreview returns the image preview section of the [FilePicker] dialog.
func (f *FilePicker) imagePreview(imgPrevWidth, imgPrevHeight int) string {
	if !f.previewingImage {
		// Until an image is ready, show a quiet hint centered in the
		// preview area instead of a solid block.
		hint := f.com.Styles.Dialog.ImagePreview.UnsetPadding().Render(
			ansi.Truncate("No preview", imgPrevWidth, "…"))
		return lipgloss.Place(imgPrevWidth, imgPrevHeight, lipgloss.Center, lipgloss.Center, hint)
	}

	if id := f.fp.HighlightedPath(); id != "" {
		r := f.imgEnc.Render(id, imgPrevWidth, imgPrevHeight)
		return r
	}

	return ""
}

// filePickerPreviewKey identifies an image preview at a given size.
type filePickerPreviewKey struct {
	path          string
	width, height int
}

// filePickerPreviewLoadedMsg is sent once a preview load has finished, so
// the picker re-checks whether its preview is ready.
type filePickerPreviewLoadedMsg struct{}

// updatePreview refreshes the preview state for the highlighted file and
// returns a command loading its image when it is not cached yet. Decoding
// happens in the command, never on the UI goroutine.
func (f *FilePicker) updatePreview() tea.Cmd {
	selFile := f.fp.HighlightedPath()
	allowed := selFile != "" && f.isAllowedImage(selFile)

	var key filePickerPreviewKey
	if allowed && f.imgPrevWidth > 0 && f.imgPrevHeight > 0 {
		key = filePickerPreviewKey{path: selFile, width: f.imgPrevWidth, height: f.imgPrevHeight}
	}

	f.previewingImage = key != (filePickerPreviewKey{}) &&
		fimage.HasTransmitted(key.path, key.width, key.height)

	if key == f.previewKey {
		return nil
	}
	f.previewKey = key
	gen := f.previewGen.Add(1)
	if key == (filePickerPreviewKey{}) || f.previewingImage {
		return nil
	}
	return f.loadPreview(key, gen)
}

// isAllowedImage reports whether the path has an image extension the picker
// can preview.
func (f *FilePicker) isAllowedImage(path string) bool {
	lower := strings.ToLower(path)
	for _, allowedExt := range f.fp.AllowedTypes {
		if strings.HasSuffix(lower, allowedExt) {
			return true
		}
	}
	return false
}

// loadPreview decodes and transmits the image for key, then reports back
// with [filePickerPreviewLoadedMsg]. A load the user has already moved past
// is dropped before it decodes anything.
func (f *FilePicker) loadPreview(key filePickerPreviewKey, gen uint64) tea.Cmd {
	return tea.Sequence(
		f.previewLoader(key, gen),
		func() tea.Msg { return filePickerPreviewLoadedMsg{} },
	)
}

// previewLoader returns the command half of [FilePicker.loadPreview] that
// decodes and transmits the image. It only reads state captured up front
// and the atomic generation, so it is safe to run off the UI goroutine.
func (f *FilePicker) previewLoader(key filePickerPreviewKey, gen uint64) tea.Cmd {
	enc, cs, tmux := f.imgEnc, f.CellSize(), f.isTmux
	return func() tea.Msg {
		if f.previewGen.Load() != gen {
			return nil
		}
		img, err := loadImage(key.path)
		if err != nil {
			return nil
		}
		if cmd := enc.Transmit(key.path, img, cs, key.width, key.height, tmux); cmd != nil {
			return cmd()
		}
		return nil
	}
}

func loadImage(path string) (img image.Image, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	img, _, err = image.Decode(file)
	if err != nil {
		return nil, err
	}

	return img, nil
}
