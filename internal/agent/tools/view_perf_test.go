package tools

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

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
