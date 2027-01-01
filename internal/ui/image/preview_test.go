package image

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))))
	return buf.Bytes()
}

func TestPreview(t *testing.T) {
	t.Parallel()

	t.Run("keeps small pictures", func(t *testing.T) {
		t.Parallel()
		img := Preview(encodePNG(t, 40, 20))
		require.NotNil(t, img)
		require.Equal(t, image.Rect(0, 0, 40, 20), img.Bounds())
	})

	t.Run("shrinks large pictures", func(t *testing.T) {
		t.Parallel()
		img := Preview(encodePNG(t, 4096, 1024))
		require.NotNil(t, img)
		require.Equal(t, maxPreviewSide, img.Bounds().Dx())
		require.Equal(t, maxPreviewSide/4, img.Bounds().Dy())
	})

	t.Run("rejects data that is not a picture", func(t *testing.T) {
		t.Parallel()
		require.Nil(t, Preview([]byte("not a picture")))
	})
}

func TestPreviewSize(t *testing.T) {
	t.Parallel()

	// With the default 10×20 pixel cell, a 400×400 picture is 40×20 cells.
	img := image.NewNRGBA(image.Rect(0, 0, 400, 400))

	tests := []struct {
		name             string
		img              image.Image
		maxCols, maxRows int
		cols, rows       int
	}{
		{"natural size when it fits", img, 100, 30, 40, 20},
		{"limited by rows", img, 100, 10, 20, 10},
		{"limited by columns", img, 10, 30, 10, 5},
		{"tiny pictures take a cell", image.NewNRGBA(image.Rect(0, 0, 1, 1)), 10, 10, 1, 1},
		{"no room", img, 0, 10, 0, 0},
		{"no picture", nil, 10, 10, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cols, rows := PreviewSize(tt.img, tt.maxCols, tt.maxRows)
			require.Equal(t, tt.cols, cols)
			require.Equal(t, tt.rows, rows)
		})
	}
}

// Not parallel: it changes the cell size every other test measures with.
func TestPreviewSizeUsesTerminalCellSize(t *testing.T) {
	t.Cleanup(func() { imageSupport.Store(nil) })

	img := image.NewNRGBA(image.Rect(0, 0, 400, 400))
	require.True(t, SetImageSupport(tea.ImageSupportMsg{CellWidth: 10, CellHeight: 10}))
	require.False(t, SetImageSupport(tea.ImageSupportMsg{CellWidth: 10, CellHeight: 10}), "same size")

	// Square cells make a square picture as many columns as rows.
	cols, rows := PreviewSize(img, 100, 20)
	require.Equal(t, 20, cols)
	require.Equal(t, 20, rows)
}

func TestPreviewBoundsMatchPreview(t *testing.T) {
	t.Parallel()

	for _, size := range []image.Point{{200, 200}, {1024, 10}, {3000, 1000}, {1170, 2532}, {5000, 1}} {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewGray(image.Rectangle{Max: size})))
		want := Preview(buf.Bytes()).Bounds().Size()
		got := PreviewBounds(bytes.NewReader(buf.Bytes())).Size()
		require.Equal(t, want, got, "size of %v", size)
	}
	require.True(t, PreviewBounds(strings.NewReader("nope")).Empty())
}

func TestPreviewShowsPartialGIFFrameOnItsCanvas(t *testing.T) {
	t.Parallel()

	pal := color.Palette{color.Transparent, color.White}
	for _, side := range []int{400, 4000} {
		frame := image.NewPaletted(image.Rect(side/2, side/2, side, side), pal)
		for i := range frame.Pix {
			frame.Pix[i] = 1
		}
		var buf bytes.Buffer
		require.NoError(t, gif.EncodeAll(&buf, &gif.GIF{
			Image: []*image.Paletted{frame}, Delay: []int{0},
			Config: image.Config{ColorModel: pal, Width: side, Height: side},
		}))
		img := Preview(buf.Bytes())
		size := img.Bounds().Size()
		require.Equal(t, size, PreviewBounds(bytes.NewReader(buf.Bytes())).Size())
		require.Equal(t, min(side, maxPreviewSide), size.X)
		_, _, _, corner := img.At(size.X/4, size.Y/4).RGBA()
		require.Zero(t, corner, "the part the frame leaves out is clear")
		r, _, _, alpha := img.At(size.X*3/4, size.Y*3/4).RGBA()
		require.Equal(t, [2]uint32{0xffff, 0xffff}, [2]uint32{r, alpha})
	}
}

func TestPreviewOddGIFCanvases(t *testing.T) {
	t.Parallel()

	encode := func(frame image.Rectangle, w, h int) []byte {
		pal := color.Palette{color.White, color.Black}
		var buf bytes.Buffer
		require.NoError(t, gif.EncodeAll(&buf, &gif.GIF{
			Image: []*image.Paletted{image.NewPaletted(frame, pal)}, Delay: []int{0},
			Config: image.Config{ColorModel: pal, Width: 9, Height: 9},
		}))
		// The canvas size follows the six byte signature.
		data := buf.Bytes()
		binary.LittleEndian.PutUint16(data[6:], uint16(w))
		binary.LittleEndian.PutUint16(data[8:], uint16(h))
		return data
	}
	for _, size := range []image.Point{{0, 0}, {0, 5}, {5, 0}} {
		data := encode(image.Rectangle{}, size.X, size.Y)
		require.Nil(t, Preview(data), "canvas of %v", size)
		require.True(t, PreviewBounds(bytes.NewReader(data)).Empty())
	}

	// A frame too small to see at preview size still shows.
	img := Preview(encode(image.Rect(0, 0, 1, 1), 65535, 65535))
	require.Equal(t, maxPreviewSide, img.Bounds().Dx())
	_, _, _, alpha := img.At(0, 0).RGBA()
	require.NotZero(t, alpha)
}
