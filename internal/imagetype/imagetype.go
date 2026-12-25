// Package imagetype says which images model providers accept.
package imagetype

import (
	"net/http"
	"slices"
)

var accepted = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}

// Detect returns the MIME type to send data as, or "" if providers would
// reject it. The bytes outrank the declared type, since providers check that
// the two agree.
func Detect(data []byte, declared string) string {
	if sniffed := http.DetectContentType(data); slices.Contains(accepted, sniffed) {
		return sniffed
	}
	if slices.Contains(accepted, declared) {
		return declared
	}
	return ""
}
