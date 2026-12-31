package stringext

import (
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrintableStyled(t *testing.T) {
	t.Parallel()

	link := "\x1b]8;id=1;https://example.com/é\x07link\x1b]8;;\x1b\\"
	for name, tt := range map[string]struct{ in, want string }{
		"styles":               {"\x1b[1;38;2;1;2;3mred\x1b[m\n\tb", "\x1b[1;38;2;1;2;3mred\x1b[m\n\tb"},
		"link":                 {link, link},
		"link with an emoji":   {"\x1b]8;;http://e/👩\u200d💻\x07a\x1b]8;;\x07", "\x1b]8;;http://e/👩\u200d💻\x07a\x1b]8;;\x07"},
		"link left open":       {"\x1b]8;id=1;http://a\x1b\\b", "\x1b]8;id=1;http://a\x1b\\b\x1b]8;;\x07"},
		"link to a backslash":  {"\x1b]8;;\\\x07b", "\x1b]8;;\\\x07b\x1b]8;;\x07"},
		"clipboard":            {"a\x1b]52;c;Zm9v\x07b", "a]52;c;Zm9vb"},
		"clear":                {"\x1b[2Jb\r\x1b[31mc", "[2Jb\x1b[31mc"},
		"C1":                   {"a\u009b2J\u009d52;c;Zm9v\u009cb", "a2J52;c;Zm9vb"},
		"not UTF-8":            {"a\x9b2J", "a\uFFFD2J"},
		"command in a link":    {"\x1b]8;;http://a\x1b[2J\x07b", "]8;;http://a[2Jb"},
		"raw end in a link":    {"\x1b]8;;http://a\x9c\x9b2J\x07b", "\x1b]8;;http://a\uFFFD2J\x07b\x1b]8;;\x07"},
		"link that never ends": {"\x1b]8;;http://a and more", "]8;;http://a and more"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, PrintableStyled(tt.in))
		})
	}
}

func TestPrintableError(t *testing.T) {
	t.Parallel()

	err := PrintableError(errors.Join(errors.New("no \x1b[2Jaccess"), io.EOF))
	require.Equal(t, "no [2Jaccess\nEOF", err.Error())
	require.ErrorIs(t, err, io.EOF)
}
