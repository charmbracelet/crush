package golden

import (
	"testing"
	"time"
)

func TestGoldenAssertWritesAndCompares(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const name = "screen.txt"
	const capture = "hello\nworld\n"

	Assert(t, dir, name, capture, true)
	Assert(t, dir, name, capture, false)
}

func TestGoldenNormalizeReplacesAnimation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 5, 15, 4, 5, 0, time.UTC)
	in := "◜ working 12s\n1m 05s · 3h 2m · 4.2s\n⠋\n15:04\n15:04:05"
	want := "<spinner> working <elapsed>\n<elapsed> · <elapsed> · <elapsed>\n<spinner>\n<time>\n<time>"

	if got := Normalize(in, now); got != want {
		t.Fatalf("Normalize mismatch\nwant:\n%s\ngot:\n%s", want, got)
	}
}

func TestGoldenStripRemovesANSI(t *testing.T) {
	t.Parallel()

	if got := Strip("\x1b[31mred\x1b[0m"); got != "red" {
		t.Fatalf("Strip = %q, want %q", got, "red")
	}
}
