package image

import (
	"bytes"
	"image"
	"image/gif"
	_ "image/jpeg" // register JPEG format
	_ "image/png"  // register PNG format
	"io"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/disintegration/imaging"
	"golang.org/x/image/draw"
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
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Empty() {
		return nil
	}
	if format == "gif" {
		if cfg, err := gif.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			return gifPreview(img, cfg)
		}
	}
	size := previewSize(img.Bounds().Dx(), img.Bounds().Dy())
	if img.Bounds().Size() != size {
		return imaging.Resize(img, size.X, size.Y, imaging.Box)
	}
	return img
}

// gifPreview places frame, the first of a GIF, on the GIF's canvas, which it
// may only cover in part. The canvas is made at preview size, as a small file
// can claim a huge one.
func gifPreview(frame image.Image, cfg image.Config) image.Image {
	size := previewSize(cfg.Width, cfg.Height)
	canvas := image.NewNRGBA(image.Rectangle{Max: size})
	b := frame.Bounds()
	at := image.Rect(
		b.Min.X*size.X/cfg.Width, b.Min.Y*size.Y/cfg.Height,
		b.Max.X*size.X/cfg.Width, b.Max.Y*size.Y/cfg.Height,
	)
	at.Max.X = max(at.Max.X, at.Min.X+1)
	at.Max.Y = max(at.Max.Y, at.Min.Y+1)
	draw.ApproxBiLinear.Scale(canvas, at, frame, b, draw.Src, nil)
	return canvas
}

// previewSize returns the size of the preview of a w by h picture.
func previewSize(w, h int) image.Point {
	if longest := max(w, h); longest > maxPreviewSide {
		w, h = max(1, w*maxPreviewSide/longest), max(1, h*maxPreviewSide/longest)
	}
	return image.Pt(w, h)
}

// PreviewBounds returns the bounds [Preview] gives the encoded picture in r,
// reading only its header. They are empty when r is not a picture it can
// read.
func PreviewBounds(r io.Reader) image.Rectangle {
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return image.Rectangle{}
	}
	return image.Rectangle{Max: previewSize(cfg.Width, cfg.Height)}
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
