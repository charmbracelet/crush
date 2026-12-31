package stringext

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrintableWriter(t *testing.T) {
	t.Parallel()

	var file, terminal bytes.Buffer
	_, err := PrintableWriter(&file).Write([]byte("a\r\n\x1b[31m"))
	require.NoError(t, err)
	require.Equal(t, "a\r\n\x1b[31m", file.String())
	n, err := printableWriter{&terminal}.Write([]byte("a\r\n\x1b[31m"))
	require.NoError(t, err)
	require.Equal(t, 8, n)
	require.Equal(t, "a\n[31m", terminal.String())
}

func TestPrintable(t *testing.T) {
	t.Parallel()

	require.Equal(t, "a\n\tb \u00e9 \U0001f469\u200d\U0001f4bb", Printable("a\n\tb \u00e9 \U0001f469\u200d\U0001f4bb"))
	require.Equal(t, "]52;c;eA==", Printable("\x1b]52;c;eA==\x07"))
	require.Equal(t, "[2J", Printable("\x1b")+Printable("[2J"))
	require.Equal(t, "2J", Printable("\u009b2J"))
}
