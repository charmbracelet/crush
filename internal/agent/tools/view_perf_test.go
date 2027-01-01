package tools

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

// addLineNumbersBefore is addLineNumbers as it was before it wrote into a
// builder, kept to prove the faster one returns the same bytes.
func addLineNumbersBefore(content string, startLine int) string {
	if content == "" {
		return ""
	}

	lines := strings.Split(content, "\n")

	var result []string
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")

		lineNum := i + startLine
		numStr := fmt.Sprintf("%d", lineNum)

		if len(numStr) >= 6 {
			result = append(result, fmt.Sprintf("%s|%s", numStr, line))
		} else {
			paddedNum := fmt.Sprintf("%6s", numStr)
			result = append(result, fmt.Sprintf("%s|%s", paddedNum, line))
		}
	}

	return strings.Join(result, "\n")
}

func TestAddLineNumbersMatchesBefore(t *testing.T) {
	t.Parallel()
	contents := []string{
		"", "x", "\n", "\n\n", "a\nb", "a\nb\n", "a\r\nb\r\n", "\r", "\r\r\n", "a\rb\n",
		"tab\there\n  indented\n", "你好\n世界", "👨‍👩‍👧\n", strings.Repeat("y", 5000),
	}
	r := rand.New(rand.NewPCG(7, 8))
	pieces := []string{"a", "bc", " ", "\t", "\n", "\r\n", "\r", "é", "中", "|", "%d", "%s"}
	for range 200 {
		var b strings.Builder
		for range r.IntN(300) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		contents = append(contents, b.String())
	}
	// Starts cover padding, the switch to wider numbers mid-content, and
	// offsets the model may send that are zero or negative.
	starts := []int{1, 2, 9, 10, 99_990, 999_995, 1_000_000, 123_456_789, 0, -1, -100_000}
	for _, c := range contents {
		for _, start := range starts {
			require.Equal(t, addLineNumbersBefore(c, start), addLineNumbers(c, start), "%q from %d", c, start)
		}
	}
}

func BenchmarkAddLineNumbers2000(b *testing.B) {
	var sb strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&sb, "line %d: lorem ipsum dolor sit amet, func err return nil\n", i)
	}
	content := strings.TrimSuffix(sb.String(), "\n")
	b.ReportAllocs()
	for b.Loop() {
		addLineNumbers(content, 1)
	}
}

// readTextFileBefore is readTextFile as it was before it skipped and cut
// lines without reading them whole, kept to prove the new one returns the
// same bytes.
func readTextFileBefore(ctx context.Context, filePath string, offset, limit, maxContentSize int) (string, bool, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", false, err
	}
	defer file.Close()

	reader := bufio.NewReader(file)
	skipped := 0
	for skipped < offset {
		_, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return "", false, nil
			}
			return "", false, err
		}
		skipped++
	}

	lines := make([]string, 0, min(limit, DefaultReadLimit))
	contentSize := 0

	for len(lines) < limit {
		lineText, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return "", false, err
		}
		lineText = strings.TrimSuffix(lineText, "\n")
		lineText = strings.TrimSuffix(lineText, "\r")
		if len(lineText) > MaxLineLength {
			lineText = redact.Window(ctx, lineText, MaxLineLength)
		}
		if len(lineText) > MaxLineLength {
			lineText = strings.ToValidUTF8(lineText[:MaxLineLength], "") + "..."
		}
		projectedSize := contentSize + len(lineText)
		if len(lines) > 0 {
			projectedSize++
		}
		if maxContentSize > 0 && projectedSize > maxContentSize {
			return "", false, contentTooLargeError{Size: projectedSize, Max: maxContentSize}
		}
		contentSize = projectedSize
		lines = append(lines, lineText)
		if err == io.EOF {
			break
		}
	}

	hasMore := false
	if len(lines) == limit {
		lineText, peekErr := reader.ReadString('\n')
		hasMore = len(lineText) > 0 || peekErr == nil
	}

	return strings.Join(lines, "\n"), hasMore, nil
}

// viewFiles are files whose lines sit on either side of every length
// readTextFile treats differently, many with secrets across the cut.
func viewFiles() map[string]string {
	token := "ghp_" + strings.Repeat("a1B2", 9)
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlLXZhbHVl"
	whole := 2 * redact.WindowEndSize(MaxLineLength)
	// line pads to n bytes around a quoted secret that starts before the
	// cut at MaxLineLength and runs on for 70 KB, past the first window
	// redact.Window looks at in a line longer than it hides whole.
	line := func(n int) string {
		head := strings.Repeat("x", MaxLineLength-30) + `"password":"` + strings.Repeat("Pw9!", 17_500) + `",`
		if n <= len(head) {
			return strings.Repeat("y", n)
		}
		return head + strings.Repeat("z", n-len(head))
	}
	files := map[string]string{
		"empty":       "",
		"one":         "a",
		"one_nl":      "a\n",
		"blank_lines": "\n\n\n",
		"crlf":        "a\r\nb\r\n\r\nc\r",
		"lone_cr":     "a\rb\r\r\n",
		"cut_rune":    strings.Repeat("x", MaxLineLength-1) + "é" + strings.Repeat("中", 10) + "\n",
		"secret_cut":  strings.Repeat("x", MaxLineLength-10) + `"` + token + `"` + "\n" + "tail\n",
		"jwt_cut":     strings.Repeat("x", MaxLineLength-30) + jwt + strings.Repeat("q", 300_000) + "\n",
		"huge_head":   token + " " + strings.Repeat("A", 3<<20),
		// Window falls back to hiding the whole line when the last window
		// is mostly one secret.
		"secret_tail": token + strings.Repeat("w", 200_000) + `"api_key":"` + strings.Repeat("Zq8wXk2p", 10_000) + `"`,
	}
	var sb strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&sb, "line %d: %s\n", i, strings.Repeat("ab ", i%40))
	}
	files["short_lines"] = sb.String()
	files["short_lines_no_nl"] = strings.TrimSuffix(sb.String(), "\n")
	sizes := []int{MaxLineLength + 1, whole + 1}
	if !testing.Short() && !raceEnabled {
		sizes = append(sizes, MaxLineLength-1, MaxLineLength, 70_000, whole-1, whole, whole+2, whole+3, 400_000)
	}
	for _, n := range sizes {
		files[fmt.Sprintf("len_%d", n)] = line(n) + "\nnext\n"
		files[fmt.Sprintf("len_%d_crlf", n)] = line(n) + "\r\nnext\r\n"
		files[fmt.Sprintf("len_%d_eof", n)] = line(n)
		files[fmt.Sprintf("len_%d_cr_eof", n)] = line(n) + "\r"
	}
	return files
}

func TestReadTextFileMatchesBefore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	type window struct{ offset, limit, max int }
	windows := []window{
		{0, 1, 0},
		{0, 2, 0},
		{0, DefaultReadLimit, MaxViewSize},
		{0, DefaultReadLimit, 0},
		{1, 1, 0},
		{1, 5, MaxViewSize},
		{2, 3, 0},
		{3, 10, 0},
		{2999, 5, 0},
		{3000, 5, 0},
		{2995, 5, 0},
		{100, 2000, MaxViewSize},
		{0, 3, 4000},
		{5000, 10, 0},
	}
	// Offsets and limits matter only to files of many lines.
	longLineWindows := []window{{0, 1, 0}, {0, DefaultReadLimit, MaxViewSize}, {1, 5, 0}}
	for name, content := range viewFiles() {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		ws := windows
		if !strings.HasPrefix(name, "short_lines") {
			ws = longLineWindows
		}
		for _, ctx := range []context.Context{t.Context(), redact.WithEnabled(t.Context(), false)} {
			for _, w := range ws {
				want, wantMore, wantErr := readTextFileBefore(ctx, path, w.offset, w.limit, w.max)
				got, gotMore, gotErr := readTextFile(ctx, path, path, w.offset, w.limit, w.max)
				require.Equal(t, wantErr, gotErr, "%s %+v", name, w)
				require.Equal(t, wantMore, gotMore, "%s %+v", name, w)
				require.Equal(t, want, got, "%s %+v", name, w)
			}
		}
	}
}

func BenchmarkReadTextFile(b *testing.B) {
	dir := b.TempDir()
	var sb strings.Builder
	for i := range 300_000 {
		fmt.Fprintf(&sb, "line %d: lorem ipsum dolor sit amet\n", i)
	}
	short := filepath.Join(dir, "short")
	require.NoError(b, os.WriteFile(short, []byte(sb.String()), 0o600))
	long := filepath.Join(dir, "long")
	require.NoError(b, os.WriteFile(long, []byte(strings.Repeat(strings.Repeat("abcdefghij", 12_000)+"\n", 100)), 0o600))
	huge := filepath.Join(dir, "huge")
	require.NoError(b, os.WriteFile(huge, []byte(strings.Repeat(strings.Repeat("abcdefghij", 200_000)+"\n", 10)), 0o600))
	for _, c := range []struct {
		name          string
		path          string
		offset, limit int
	}{
		{"short_offset_end", short, 299_800, DefaultReadLimit},
		{"long_lines_120KB", long, 0, DefaultReadLimit},
		{"huge_lines_2MB", huge, 0, DefaultReadLimit},
		{"huge_lines_2MB_offset", huge, 9, DefaultReadLimit},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := readTextFile(b.Context(), c.path, c.path, c.offset, c.limit, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// longLine builds a line of n bytes with secrets placed around the edges
// of what redact.Window and readLineEnds look at, from fuzzable choices.
func longLine(n, at, length int, kind byte, tailSecret bool) string {
	tail := redact.WindowEndSize(MaxLineLength)
	var secret string
	switch kind % 4 {
	case 0:
		// Its parentheses keep the unquoted form from matching a piece.
		secret = `"password":"` + strings.Repeat("Ab1(cD2)eF", length/10+1) + `"`
	case 1:
		secret = "api_key=" + strings.Repeat("Zq8wXk2p", length/8+1)
	case 2:
		secret = "ghp_" + strings.Repeat("a1B2", 9+length%40)
	default:
		secret = "sk-ant-" + strings.Repeat("x9_Y", length/4+5)
	}
	var b strings.Builder
	b.WriteString(strings.Repeat("x", min(at, n)))
	b.WriteString(secret)
	if tailSecret {
		// A tail that is mostly one secret makes Window hide the line
		// whole.
		pad := n - b.Len() - tail
		if pad > 0 {
			b.WriteString(strings.Repeat("w", pad))
		}
		b.WriteString(`"api_key":"` + strings.Repeat("Zq8wXk2p", (tail-1200)/8) + `"`)
	}
	if b.Len() < n {
		b.WriteString(strings.Repeat("y", n-b.Len()))
	}
	return b.String()
}

// requireViewsLineAsBefore writes line to a file and requires
// readTextFile to show it as readTextFileBefore, which reads it whole.
func requireViewsLineAsBefore(t *testing.T, line string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "line")
	require.NoError(t, os.WriteFile(path, []byte(line+"\nnext\n"), 0o600))
	want, _, err := readTextFileBefore(t.Context(), path, 0, 2, 0)
	require.NoError(t, err)
	got, _, err := readTextFile(t.Context(), path, path, 0, 2, 0)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestReadTextFileLongLinesMatchBefore(t *testing.T) {
	t.Parallel()
	if testing.Short() || raceEnabled {
		t.Skip("too slow for -short or the race detector")
	}
	tail := redact.WindowEndSize(MaxLineLength)
	n := 2*redact.WindowEndSize(MaxLineLength) + tail
	for _, at := range []int{MaxLineLength - 20, n - tail - 30} {
		for kind := range byte(2) {
			for _, tailSecret := range []bool{false, true} {
				requireViewsLineAsBefore(t, longLine(n, at, 70_000, kind, tailSecret))
			}
		}
	}
}
