package image

import (
	"bytes"
	"image"
	"image/png"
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
