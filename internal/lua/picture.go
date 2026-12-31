package lua

import (
	"errors"
	"fmt"
	"image"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp" // registers the format
)

const (
	// An image larger than these is not worth the time and memory to read
	// for a few cells. The second is for files that unpack to far more than
	// their size.
	maxPictureBytes  = 32 << 20
	maxPicturePixels = 50_000_000

	// pictureSide is the longest side, in pixels, that is kept of an
	// image. A cell shows two pixels, so no terminal has room for more.
	pictureSide = 512

	// maxPictures is how many images are kept.
	maxPictures = 16
)

// picture is an image file as it was when it was read.
type picture struct {
	path     string
	modified time.Time
	size     int64
	image    image.Image
}

// pictures are the images read last, newest at the end. Views draw over and
// over, and an image that is still the same pointer needs no new frame.
var pictures struct {
	sync.Mutex
	kept []picture
}

// loadPicture returns the image in a file, scaled down to what a terminal
// can show. The error is a message for the place where the image would be.
func loadPicture(path string) (image.Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, pictureError(path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxPictureBytes {
		return nil, pictureError(path, errors.New("not a file, or a very large one"))
	}
	pictures.Lock()
	defer pictures.Unlock()
	for i, p := range pictures.kept {
		if p.path != path {
			continue
		}
		if p.modified.Equal(info.ModTime()) && p.size == info.Size() {
			return p.image, nil
		}
		pictures.kept = slices.Delete(pictures.kept, i, i+1)
		break
	}
	img, err := readPicture(path)
	if err != nil {
		return nil, pictureError(path, err)
	}
	if len(pictures.kept) == maxPictures {
		pictures.kept = pictures.kept[1:]
	}
	pictures.kept = append(pictures.kept, picture{path, info.ModTime(), info.Size(), img})
	return img, nil
}

func readPicture(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return nil, errors.New("not an image that Crush can read")
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxPicturePixels/config.Height {
		return nil, fmt.Errorf("%d by %d pixels are too many", config.Width, config.Height)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, err
	}
	img, err := imaging.Decode(file, imaging.AutoOrientation(true))
	if err != nil {
		return nil, errors.New("not an image that Crush can read")
	}
	return imaging.Fit(img, pictureSide, pictureSide, imaging.Box), nil
}

func pictureError(path string, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("%s: %w", filepath.Base(path), err)
}
