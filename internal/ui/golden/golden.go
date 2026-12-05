// Package golden provides helpers for writing and comparing plain-text
// golden captures of rendered UI.
package golden

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Assert writes got to dir/name when update is true, otherwise it compares
// got against the stored golden and fails the test on a mismatch.
func Assert(t *testing.T, dir, name, got string, update bool) {
	t.Helper()

	path := filepath.Join(dir, name)
	if update {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create golden directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update to create it)", path, err)
	}
	if string(want) != got {
		t.Fatalf("golden %s mismatch\nwant:\n%s\n\ngot:\n%s", path, want, got)
	}
}

// Strip removes ANSI escape sequences so captures compare as plain text.
func Strip(s string) string {
	return ansi.Strip(s)
}

var (
	spinnerFrames = regexp.MustCompile(`[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◜◝◞◟⣾⣽⣻⢿⡿⣟⣯⣷]+`)
	elapsedTime   = regexp.MustCompile(`\b(?:(?:\d+h\s*)?(?:\d+m\s*)?\d+(?:\.\d+)?s|(?:\d+h\s*)?\d+(?:\.\d+)?m|\d+(?:\.\d+)?h)\b`)
)

// Normalize replaces animation frames and elapsed timers with stable
// placeholders. now is used to replace clock times formatted from it.
func Normalize(s string, now time.Time) string {
	s = spinnerFrames.ReplaceAllString(s, "<spinner>")
	s = elapsedTime.ReplaceAllString(s, "<elapsed>")
	if !now.IsZero() {
		s = strings.ReplaceAll(s, now.Format("15:04:05"), "<time>")
		s = strings.ReplaceAll(s, now.Format("15:04"), "<time>")
	}
	return s
}
