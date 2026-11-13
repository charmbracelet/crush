package common

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestFormatTokensAndCostPrefixesEstimatedUsage(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()

	rendered := formatTokensAndCost(&sty, 120, 1000, 0, true)
	actual := ansi.Strip(rendered)

	require.Contains(t, actual, "~12%")
	require.Contains(t, actual, "(120)")
	require.Contains(t, actual, "$0.00")
	require.True(t, strings.Contains(rendered, sty.ModelInfo.TokenPercentage.Render("~12%")))
}

func TestFormatTokensAndCostOmitsEstimatedPrefix(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()

	actual := ansi.Strip(formatTokensAndCost(&sty, 120, 1000, 0, false))

	require.Contains(t, actual, "12%")
	require.NotContains(t, actual, "~12%")
}

func TestStatusFitsNarrowWidth(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()

	for _, tc := range []struct {
		name string
		opts StatusOpts
		want string
	}{
		{"long title", StatusOpts{Icon: "●", Title: "thermo-nuclear-code-review"}, "● thermo-nucl…"},
		{"title squeezes description", StatusOpts{Icon: "●", Title: "cloudflare-mcp", Description: "error"}, "● cloudflare-…"},
		{"fits", StatusOpts{Icon: "●", Title: "jj", Description: "2 tools"}, "● jj 2 tools"},
		{"extra content keeps its room", StatusOpts{Icon: "●", Title: "typescript-lsp", ExtraContent: "E3"}, "● typescri… E3"},
		{"extra content dropped when it crowds the title", StatusOpts{Icon: "●", Title: "typescript-lsp", ExtraContent: "E3 W12 I4 H9"}, "● typescript-…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Status(&sty, tc.opts, 14)
			require.Equal(t, tc.want, ansi.Strip(got))
			require.LessOrEqual(t, ansi.StringWidth(got), 14)
		})
	}
}

func TestFormatAge(t *testing.T) {
	t.Parallel()

	for age, want := range map[time.Duration]string{
		59 * time.Second:     "now",
		time.Minute:          "1m",
		59 * time.Minute:     "59m",
		time.Hour:            "1h",
		23 * time.Hour:       "23h",
		24 * time.Hour:       "1d",
		6 * 24 * time.Hour:   "6d",
		7 * 24 * time.Hour:   "1w",
		364 * 24 * time.Hour: "52w",
		365 * 24 * time.Hour: "1y",
	} {
		require.Equal(t, want, FormatAge(age), "age %s", age)
	}
}

func TestTruncateMiddle(t *testing.T) {
	t.Parallel()

	// Matches "S" at 0, the last "s" of "sess" at 12 and the "w" of
	// "switching" at 18. The kept end starts at byte 17.
	short, matched := TruncateMiddle("Simplify session switching", 20, []int{0, 12, 18})
	require.Equal(t, "Simplify s…switching", short)
	require.Equal(t, []int{0, len("Simplify s…s")}, matched,
		"start matches keep their offsets, cut ones drop, end ones shift past the ellipsis")

	wide := "日本語タイトル長い"
	short, matched = TruncateMiddle(wide, 9, []int{len("日"), len("日本"), len("日本語タイトル")})
	require.Equal(t, "日本…長い", short, "cuts whole wide characters")
	require.Equal(t, []int{len("日"), len("日本…")}, matched)

	// Cutting at an even width must never split a wide character into width+1 cells.
	short, matched = TruncateMiddle(wide, 8, []int{len("日"), len("日本語タイトル"), len("日本語タイトル長")})
	require.LessOrEqual(t, ansi.StringWidth(short), 8)
	require.Equal(t, "日本…い", short)
	require.Equal(t, []int{len("日"), len("日本…")}, matched)

	for _, sample := range []string{wide, "a日本語タイトル長いb"} {
		for width := 1; width <= ansi.StringWidth(sample); width++ {
			got, _ := TruncateMiddle(sample, width, nil)
			require.LessOrEqual(t, ansi.StringWidth(got), width, "sample %q width %d -> %q", sample, width, got)
		}
	}

	short, matched = TruncateMiddle("fits", 4, []int{1})
	require.Equal(t, "fits", short)
	require.Equal(t, []int{1}, matched)
}
