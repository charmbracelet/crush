package tools

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// truncateOutputBefore is TruncateOutput as it was before it learned to
// skip measuring, kept to prove the faster one returns the same bytes.
func truncateOutputBefore(ctx context.Context, content, spillDir string) string {
	if ansi.StringWidth(content) <= MaxOutputLength {
		return content
	}
	content = redact.Window(ctx, content, MaxOutputLength)

	halfLength := MaxOutputLength / 2
	start := ansi.Truncate(content, halfLength, "")
	end := ansi.TruncateLeft(content, ansi.StringWidth(content)-halfLength, "")

	truncatedLinesCount := max(strings.Count(content, "\n")-strings.Count(start, "\n")-strings.Count(end, "\n"), 0)
	marker := fmt.Sprintf("... [%d lines truncated] ...", truncatedLinesCount)
	if path, err := shell.SpillOutput(ansi.Strip(content), spillDir); err == nil {
		marker = fmt.Sprintf("... [%d lines truncated, full output: %s] ...", truncatedLinesCount, path)
	} else {
		slog.Debug("Could not spill tool output", "dir", spillDir, "error", err)
	}
	return fmt.Sprintf("%s\n\n%s\n\n%s", start, marker, end)
}

// randomOutput builds tool output of about n bytes from pieces that stress
// width measurement and cutting: escape sequences, complete and not, C1
// controls, stray and truncated UTF-8, wide and zero-width clusters.
func randomOutput(r *rand.Rand, n int, pieces []string) string {
	var b strings.Builder
	for b.Len() < n {
		b.WriteString(pieces[r.IntN(len(pieces))])
	}
	return b.String()
}

var (
	plainPieces = []string{
		"a", "z", "0", " ", "~", "\t", "\n", "\r\n", "\x7f", "\x00",
		"hello world ", "err != nil\n", "func main() {}\n",
	}
	ansiPieces = append(append([]string{}, plainPieces...),
		"é", "e\u0301", "你好", "世界\n", "👨\u200d👩\u200d👧", "🇫🇷", "#\ufe0f\u20e3",
		"1\ufe0f", "\u0600a", "\u0600", "\u200b", "\u00ad", "\u0085", "\u009b",
		"\x1b[31m", "\x1b[0m", "\x1b[1;32m", "\x1b]8;;https://x.y\x1b\\", "\x1b]0;t\x07",
		"\x1b", "\x1b[", "\x1bP1$r\x1b\\", "\x9b31m", "\x9d0;t\x9c", "\x90", "\x98",
		"\xff", "\xc3", "\xe4\xb8", "\xa0", "\xc0\xaf", "\x18", "\x1a",
		"ghp_"+strings.Repeat("a1B2", 9),
	)
	spillPath = regexp.MustCompile(`full output: (\S+)\] \.\.\.`)
)

// requireSameTruncation runs both versions and compares their output byte
// for byte, reading back the spilled middle in place of its random path.
func requireSameTruncation(t *testing.T, ctx context.Context, content string) {
	t.Helper()
	want := truncateOutputBefore(ctx, content, t.TempDir())
	got := TruncateOutput(ctx, content, t.TempDir())
	wantPath, gotPath := spillPath.FindStringSubmatch(want), spillPath.FindStringSubmatch(got)
	require.Equal(t, wantPath == nil, gotPath == nil)
	if wantPath != nil {
		wantSpill, err := os.ReadFile(wantPath[1])
		require.NoError(t, err)
		gotSpill, err := os.ReadFile(gotPath[1])
		require.NoError(t, err)
		require.Equal(t, string(wantSpill), string(gotSpill))
		want = strings.Replace(want, wantPath[1], "SPILL", 1)
		got = strings.Replace(got, gotPath[1], "SPILL", 1)
	}
	require.Equal(t, want, got)
}

func TestTruncateOutputMatchesBefore(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	// Sizes straddle MaxOutputLength in bytes and in cells, and reach past
	// the window redaction hides whole.
	sizes, runs := []int{MaxOutputLength / 2, MaxOutputLength + 10, 45_000}, 24
	if !testing.Short() && !raceEnabled {
		sizes, runs = append(sizes, MaxOutputLength-10, 70_000, 250_000), 120
	}
	for i := range runs {
		pieces := ansiPieces
		if i%3 == 0 {
			pieces = plainPieces
		}
		n := sizes[i%len(sizes)]
		content := randomOutput(r, n, pieces)
		ctx := t.Context()
		if i%4 == 1 {
			ctx = redact.WithEnabled(ctx, false)
		}
		requireSameTruncation(t, ctx, content)
	}
	for _, content := range []string{
		"",
		strings.Repeat("x", MaxOutputLength),
		strings.Repeat("x", MaxOutputLength+1),
		strings.Repeat("你", MaxOutputLength/2),
		strings.Repeat("你", MaxOutputLength/2+1),
		strings.Repeat("\x1b[31mred\x1b[0m\n", MaxOutputLength),
		strings.Repeat("👨\u200d👩\u200d👧\u200d👦", MaxOutputLength),
		strings.Repeat("ghp_"+strings.Repeat("a1B2", 9)+"\n", 3000),
	} {
		requireSameTruncation(t, t.Context(), content)
	}
}

func TestStringWidthMatchesANSI(t *testing.T) {
	t.Parallel()
	for c := range 256 {
		for _, s := range []string{string(rune(c)), string([]byte{byte(c)}), "a" + string([]byte{byte(c)}) + "b"} {
			require.Equal(t, ansi.StringWidth(s), stringWidth(s), "%q", s)
		}
	}
	r := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		s := randomOutput(r, r.IntN(400), ansiPieces)
		require.Equal(t, ansi.StringWidth(s), stringWidth(s), "%q", s)
		for _, length := range []int{0, 1, 7, 50} {
			if ansi.StringWidth(s) > length {
				require.Equal(t, ansi.Truncate(s, length, ""), truncateHead(s, length, false), "%q", s)
			}
		}
	}
}

func TestTruncateHeadPlainMatchesANSI(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(7, 8))
	plain := append(append([]string{}, plainPieces...), "é", "e\u0301", "你好", "👨\u200d👩\u200d👧", "🇫🇷", "\u0085", "\u009b", "\u200b")
	for range 500 {
		s := randomOutput(r, r.IntN(400), plain)
		require.NotContains(t, s, "\x1b")
		for _, length := range []int{0, 1, 7, 50, 200} {
			if ansi.StringWidth(s) > length {
				require.Equal(t, ansi.Truncate(s, length, ""), truncateHead(s, length, true), "%q %d", s, length)
			}
		}
	}
}

func BenchmarkTruncateOutput(b *testing.B) {
	r := rand.New(rand.NewPCG(5, 6))
	spill := b.TempDir()
	for _, c := range []struct {
		name    string
		content string
	}{
		{"fits_20KB", randomOutput(r, 20_000, plainPieces)},
		{"plain_1MB", randomOutput(r, 1<<20, plainPieces)},
		{"ansi_1MB", randomOutput(r, 1<<20, ansiPieces)},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				TruncateOutput(b.Context(), c.content, spill)
			}
		})
	}
}
