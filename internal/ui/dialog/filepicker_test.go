package dialog

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestFilePickerFitsArea verifies the file picker keeps its file list, help
// and border on screen at short sizes instead of being filled by the image
// preview, and never draws a solid placeholder block.
func TestFilePickerFitsArea(t *testing.T) {
	t.Parallel()
	for _, sz := range [][2]int{{100, 30}, {40, 30}, {100, 12}} {
		fp, _ := NewFilePicker(newPickerTestCommon())
		lines := drawFits(t, fp, sz[0], sz[1])
		require.NotContains(t, strings.Join(lines, "\n"), "█")
	}
}

// TestFilePickerPreviewLoadsOnce verifies the highlighted image is loaded by
// a single command rather than on every message, that loads the user moved
// past are dropped, and that the preview shows once the load reports back.
func TestFilePickerPreviewLoadsOnce(t *testing.T) {
	t.Parallel()

	dir, path := writeTestPNG(t)
	fp, initCmd := newPreviewTestPicker(dir)
	fp.HandleMsg(initCmd())
	require.Equal(t, path, fp.fp.HighlightedPath())

	// Nothing is loaded before the first draw sizes the preview.
	require.Nil(t, fp.updatePreview())
	drawFits(t, fp, 100, 40)
	require.Positive(t, fp.imgPrevHeight)

	require.NotNil(t, fp.updatePreview())
	require.False(t, fp.previewingImage)
	// Further messages while the load is in flight schedule nothing more.
	require.Nil(t, fp.updatePreview())
	require.Nil(t, fp.updatePreview())

	// A load for a preview the user has moved past does nothing.
	stale := filePickerPreviewKey{path: path, width: 3, height: 3}
	require.Nil(t, fp.previewLoader(stale, fp.previewGen.Load()-1)())
	require.False(t, fimage.HasTransmitted(path, 3, 3))

	msg := fp.previewLoader(fp.previewKey, fp.previewGen.Load())()
	require.IsType(t, tea.RawMsg{}, msg)
	fp.HandleMsg(filePickerPreviewLoadedMsg{})
	require.True(t, fp.previewingImage)
	require.Nil(t, fp.updatePreview())
}

// writeTestPNG writes a small PNG into a new temporary directory and
// returns the directory and the image path.
func writeTestPNG(t *testing.T) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	path = filepath.Join(dir, "a.png")
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
	return dir, path
}

// newPreviewTestPicker returns a picker listing dir that previews with the
// Kitty encoding; with no cell size that skips the block rasterizer,
// keeping the tests cheap.
func newPreviewTestPicker(dir string) (*FilePicker, tea.Cmd) {
	// The constructor's command reads the original directory; return one
	// reading the test directory instead.
	fp, _ := NewFilePicker(newPickerTestCommon())
	fp.imgEnc = fimage.EncodingKitty
	fp.fp.CurrentDirectory = dir
	return fp, fp.fp.Init()
}

// runCmds runs cmd the way Bubble Tea would, expanding batches and
// sequences, and returns every message it produced in order.
func runCmds(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var msgs []tea.Msg
		for _, c := range batch {
			msgs = append(msgs, runCmds(c)...)
		}
		return msgs
	}
	// tea.Sequence produces an unexported slice of commands.
	if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice &&
		v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
		var msgs []tea.Msg
		for i := range v.Len() {
			c, _ := v.Index(i).Interface().(tea.Cmd)
			msgs = append(msgs, runCmds(c)...)
		}
		return msgs
	}
	return []tea.Msg{msg}
}

// deliver hands msg to the picker and runs the command it returns, feeding
// back any preview-loaded message. It reports whether a preview load
// finished.
func deliver(t *testing.T, fp *FilePicker, msg tea.Msg) bool {
	t.Helper()
	action := fp.HandleMsg(msg)
	ac, ok := action.(ActionCmd)
	if !ok {
		return false
	}
	loaded := false
	for _, m := range runCmds(ac.Cmd) {
		if _, ok := m.(filePickerPreviewLoadedMsg); ok {
			loaded = true
			fp.HandleMsg(m)
		}
	}
	return loaded
}

// TestFilePickerPreviewLoadsOnFirstOpen drives the real open sequence (the
// first draw before the directory has loaded, then the directory listing)
// and verifies the highlighted image loads without any further message.
func TestFilePickerPreviewLoadsOnFirstOpen(t *testing.T) {
	t.Parallel()

	dir, path := writeTestPNG(t)
	fp, initCmd := newPreviewTestPicker(dir)

	// Bubble Tea draws right after the dialog opens, before the
	// directory listing arrives.
	drawFits(t, fp, 100, 40)
	require.Empty(t, fp.fp.HighlightedPath())

	require.True(t, deliver(t, fp, initCmd()))
	require.Equal(t, path, fp.fp.HighlightedPath())
	drawFits(t, fp, 100, 40)
	require.True(t, fp.previewingImage)
}

// TestFilePickerPreviewSurvivesPointer verifies pointer motion and release,
// which return no action, do not swallow the preview load: a later message
// still schedules it.
func TestFilePickerPreviewSurvivesPointer(t *testing.T) {
	t.Parallel()

	dir, path := writeTestPNG(t)
	fp, initCmd := newPreviewTestPicker(dir)

	// The listing arrives before any draw has sized the preview.
	require.False(t, deliver(t, fp, initCmd()))
	require.Equal(t, path, fp.fp.HighlightedPath())
	drawFits(t, fp, 100, 40)

	fp.HandleMsg(tea.MouseMotionMsg{})
	fp.HandleMsg(tea.MouseReleaseMsg{})
	require.False(t, fp.previewingImage)

	require.True(t, deliver(t, fp, struct{}{}))
	drawFits(t, fp, 100, 40)
	require.True(t, fp.previewingImage)
}

// filePickerAt returns where lines show name.
func filePickerAt(t *testing.T, lines []string, name string) (int, int) {
	t.Helper()
	for y, l := range lines {
		if i := strings.Index(l, name); i >= 0 {
			return ansi.StringWidth(l[:i]), y
		}
	}
	t.Fatalf("%s is not drawn", name)
	return 0, 0
}

// TestFilePickerWheelMovesHighlight verifies the wheel over the picker
// moves the highlight as the arrow keys do, and loads the preview of the
// file it moved to.
func TestFilePickerWheelMovesHighlight(t *testing.T) {
	t.Parallel()

	dir := writeTestPNGs(t, 3)
	fp, initCmd := newPreviewTestPicker(dir)
	fp.HandleMsg(initCmd())
	lines := drawFits(t, fp, 100, 40)
	x, y := filePickerAt(t, lines, "a.png")

	require.True(t, deliver(t, fp, common.CoalescedWheelMsg{Mouse: tea.Mouse{X: x, Y: y}, DeltaY: 2}))
	require.Equal(t, filepath.Join(dir, "img02.png"), fp.fp.HighlightedPath())
	fp.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: x, Y: y}, DeltaY: -1})
	require.Equal(t, filepath.Join(dir, "img01.png"), fp.fp.HighlightedPath())

	fp.HandleMsg(common.CoalescedWheelMsg{DeltaY: 1})
	require.Equal(t, filepath.Join(dir, "img01.png"), fp.fp.HighlightedPath(), "a wheel outside the picker does nothing")
}

// TestFilePickerPointer verifies the pointer lights the file under it, a
// click opens it like enter, which picks an image or enters a directory,
// a click on a file it cannot pick only highlights it, and one outside the
// picker closes it.
func TestFilePickerPointer(t *testing.T) {
	t.Parallel()

	dir := writeTestPNGs(t, 3)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "photos"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644))
	fp, initCmd := newPreviewTestPicker(dir)
	fp.HandleMsg(initCmd())
	lines := drawFits(t, fp, 100, 40)
	click := func(name string) Action {
		x, y := filePickerAt(t, lines, name)
		return clickRelease(fp, x, y)
	}

	// The directory comes first and is highlighted.
	x, y := filePickerAt(t, lines, "img01.png")
	require.True(t, fp.Hover(x, y))
	drawFits(t, fp, 100, 40)
	require.Equal(t, y-fp.pointer.rows.Min.Y+1, fp.pointer.lit)
	require.False(t, fp.Hover(x+1, y), "moving along the row changes nothing")
	px, py := filePickerAt(t, lines, "photos")
	fp.Hover(px, py)
	drawFits(t, fp, 100, 40)
	require.Equal(t, py-fp.pointer.rows.Min.Y+1, fp.pointer.lit, "the highlighted row lights too")

	require.False(t, Activates(click("notes.txt")), "a click on a file it cannot pick acts on nothing")
	require.Equal(t, filepath.Join(dir, "notes.txt"), fp.fp.HighlightedPath(), "but highlights it")
	require.Equal(t, ActionFilePickerSelected{Path: filepath.Join(dir, "img01.png")}, click("img01.png"))

	require.True(t, Activates(click("photos")), "a click enters a directory")
	require.Equal(t, filepath.Join(dir, "photos"), fp.fp.CurrentDirectory)

	require.Equal(t, ActionClose{}, fp.HandleMsg(tea.MouseClickMsg{Button: tea.MouseLeft}))
}

// TestFilePickerLongNamesKeepOneRow verifies a name too long for the list,
// highlighted or not, is cut to one row rather than wrapped, so that the
// pointer still finds every file.
func TestFilePickerLongNamesKeepOneRow(t *testing.T) {
	t.Parallel()

	dir := writeTestPNGs(t, 2)
	long := strings.Repeat("long screenshot name ", 5) + "end.png"
	require.NoError(t, os.WriteFile(filepath.Join(dir, long), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, strings.Repeat("notes ", 20)+".txt"), nil, 0o644))
	fp, initCmd := newPreviewTestPicker(dir)
	fp.HandleMsg(initCmd())

	rowsWith := func(lines []string, s string) (n int) {
		for _, l := range lines {
			if strings.Contains(l, s) {
				n++
			}
		}
		return n
	}
	for range 2 {
		lines := drawFits(t, fp, 100, 40)
		text := strings.Join(lines, "\n")
		require.Equal(t, 1, rowsWith(lines, "screenshot"), text)
		require.Equal(t, 1, rowsWith(lines, "notes"), text)
		require.Equal(t, 2, rowsWith(lines, "…"), text)
		require.NotContains(t, text, "end.png")

		_, longY := filePickerAt(t, lines, "long screenshot name")
		_, notesY := filePickerAt(t, lines, "notes notes")
		_, imgY := filePickerAt(t, lines, "img01.png")
		require.Equal(t, []int{imgY + 1, imgY + 2}, []int{longY, notesY}, "one row per file")

		// Highlight the long one, then click the one above it.
		fp.move(2)
		require.Equal(t, filepath.Join(dir, long), fp.fp.HighlightedPath())
		lines = drawFits(t, fp, 100, 40)
		x, y := filePickerAt(t, lines, "img01.png")
		clickRelease(fp, x, y)
		require.Equal(t, filepath.Join(dir, "img01.png"), fp.fp.HighlightedPath())
		fp.move(-1)
	}
}

// TestFilePickerEmptyDirectoryPadded verifies the empty directory notice is
// indented from the border instead of touching it.
func TestFilePickerEmptyDirectoryPadded(t *testing.T) {
	t.Parallel()
	fp, _ := NewFilePicker(newPickerTestCommon())
	lines := drawFits(t, fp, 100, 30)
	require.Contains(t, strings.Join(lines, "\n"), "│  Empty directory")
}

// writeTestPNGs writes n small PNGs into a new temporary directory.
func writeTestPNGs(t *testing.T, n int) string {
	t.Helper()
	dir, path := writeTestPNG(t)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for i := 1; i < n; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("img%02d.png", i)), data, 0o644))
	}
	return dir
}

// countFileRows returns how many listed files the screen lines show.
func countFileRows(lines []string) int {
	n := 0
	for _, l := range lines {
		if strings.Contains(l, ".png") {
			n++
		}
	}
	return n
}

// TestFilePickerListRegrowsAfterShrink verifies the file list takes its
// rows back once the terminal grows again. Previously the list only ever lost rows:
// after shrinking and growing, 15 images showed in 6 rows instead of 10.
func TestFilePickerListRegrowsAfterShrink(t *testing.T) {
	t.Parallel()

	fp, initCmd := newPreviewTestPicker(writeTestPNGs(t, 15))
	drawFits(t, fp, 100, 40)
	fp.HandleMsg(initCmd())

	lines := drawFits(t, fp, 100, 40)
	require.Equal(t, filePickerMinHeight, countFileRows(lines))

	drawFits(t, fp, 100, 12)
	lines = drawFits(t, fp, 100, 40)
	require.Equal(t, filePickerMinHeight, countFileRows(lines), "the list regrows:\n%s", strings.Join(lines, "\n"))
}

// TestFilePickerPreviewShrinksGradually verifies that one row less does
// not drop the whole preview: the file list gives up rows to keep the
// preview at its minimum size first.
func TestFilePickerPreviewShrinksGradually(t *testing.T) {
	t.Parallel()

	fp, initCmd := newPreviewTestPicker(writeTestPNGs(t, 15))
	fp.HandleMsg(initCmd())
	prev := filePickerMinHeight
	for h := 22; h >= 17; h-- {
		lines := drawFits(t, fp, 100, h)
		text := strings.Join(lines, "\n")
		require.Containsf(t, text, "No preview", "preview dropped at height %d:\n%s", h, text)
		rows := countFileRows(lines)
		require.GreaterOrEqualf(t, rows, prev-1, "list lost more than a row at height %d", h)
		prev = rows
	}
}
