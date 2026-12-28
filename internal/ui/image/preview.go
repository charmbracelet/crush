package image

import (
	"bytes"
	"image"
	_ "image/gif"  // register GIF format
	_ "image/jpeg" // register JPEG format
	_ "image/png"  // register PNG format
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp" // register WebP format
)

// maxPreviewSide is the longest side, in pixels, a decoded preview keeps.
// Previews are shown a few dozen cells wide at most, so more pixels only
// cost memory and upload time.
const maxPreviewSide = 1024

// Preview decodes an encoded picture for display, shrinking it to at most
// maxPreviewSide pixels on its longest side. It returns nil when the data is
// not a picture it can read.
func Preview(data []byte) image.Image {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if b := img.Bounds(); b.Dx() > maxPreviewSide || b.Dy() > maxPreviewSide {
		img = imaging.Fit(img, maxPreviewSide, maxPreviewSide, imaging.Box)
	}
	return img
}

// imageSupport is how the terminal draws pictures, as Bubble Tea last
// reported it. Until it does, the zero value measures with Bubble Tea's
// default cell size, which has the 1:2 shape of most terminal fonts.
var imageSupport atomic.Pointer[tea.ImageSupportMsg]

// SetImageSupport records the cell size Bubble Tea draws pictures with, so
// boxes are measured the same way. It reports whether the size changed.
func SetImageSupport(msg tea.ImageSupportMsg) bool {
	old := imageSupport.Swap(&msg)
	return old == nil || old.CellWidth != msg.CellWidth || old.CellHeight != msg.CellHeight
}

// PreviewSize returns the size in cells of a box showing img at most
// maxCols wide and maxRows tall, keeping its aspect ratio and never larger
// than its natural size. It returns zeros when no box fits.
func PreviewSize(img image.Image, maxCols, maxRows int) (cols, rows int) {
	if img == nil || maxCols <= 0 || maxRows <= 0 {
		return 0, 0
	}
	var sup tea.ImageSupportMsg
	if p := imageSupport.Load(); p != nil {
		sup = *p
	}
	cols, rows = sup.ImageSize(img, 0, 0)
	if rows > maxRows {
		cols, rows = sup.ImageSize(img, 0, maxRows)
	}
	if cols > maxCols {
		cols, rows = sup.ImageSize(img, maxCols, 0)
	}
	return max(cols, 1), max(rows, 1)
}
