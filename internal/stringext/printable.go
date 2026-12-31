package stringext

import (
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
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

// styleOrLink matches a color or text style, or the start or end of a link.
var styleOrLink = regexp.MustCompile(`\x1b\[[0-9;:]*m|\x1b\]8;[^\p{Cc}]*(?:\x07|\x1b\\)`)

// PrintableStyled is [Printable] for text that is already styled. It keeps
// styles and links, which cannot do more than change how the text looks, and
// ends a link that is still open.
func PrintableStyled(s string) string {
	// Some terminals take bytes that are not UTF-8 for control characters.
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	end, linked := 0, false
	for _, match := range styleOrLink.FindAllStringIndex(s, -1) {
		b.WriteString(Printable(s[end:match[0]]))
		sequence := s[match[0]:match[1]]
		b.WriteString(sequence)
		if link, ok := strings.CutPrefix(sequence, "\x1b]8;"); ok {
			_, uri, _ := strings.Cut(strings.TrimSuffix(strings.TrimSuffix(link, "\a"), "\x1b\\"), ";")
			linked = uri != ""
		}
		end = match[1]
	}
	b.WriteString(Printable(s[end:]))
	if linked {
		b.WriteString(ansi.ResetHyperlink())
	}
	return b.String()
}

// PrintableError returns err with a message that is [Printable].
func PrintableError(err error) error {
	return printableError{err}
}

type printableError struct{ error }

func (e printableError) Error() string { return Printable(e.error.Error()) }

func (e printableError) Unwrap() error { return e.error }

// PrintableWriter returns w with text written to it made [Printable] when it
// is a terminal. A file or pipe gets every byte as it is.
func PrintableWriter(w io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok && term.IsTerminal(f.Fd()) {
		return printableWriter{w}
	}
	return w
}

// PrintableStyledWriter returns w with each write made [PrintableStyled].
func PrintableStyledWriter(w io.Writer) io.Writer {
	return printableStyledWriter{w}
}

type printableStyledWriter struct{ w io.Writer }

func (p printableStyledWriter) Write(b []byte) (int, error) {
	if _, err := io.WriteString(p.w, PrintableStyled(string(b))); err != nil {
		return 0, err
	}
	return len(b), nil
}

type printableWriter struct{ w io.Writer }

func (p printableWriter) Write(b []byte) (int, error) {
	if _, err := io.WriteString(p.w, Printable(string(b))); err != nil {
		return 0, err
	}
	return len(b), nil
}
