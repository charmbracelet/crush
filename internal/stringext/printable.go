package stringext

import (
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/term"
)

// Printable drops control characters except newline and tab, so untrusted
// text cannot drive the terminal. It works per character, so an escape
// sequence split across two calls is defused too.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

// PrintableWriter returns w with text written to it made [Printable] when it
// is a terminal. A file or pipe gets every byte as it is.
func PrintableWriter(w io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok && term.IsTerminal(f.Fd()) {
		return printableWriter{w}
	}
	return w
}

type printableWriter struct{ w io.Writer }

func (p printableWriter) Write(b []byte) (int, error) {
	if _, err := io.WriteString(p.w, Printable(string(b))); err != nil {
		return 0, err
	}
	return len(b), nil
}
