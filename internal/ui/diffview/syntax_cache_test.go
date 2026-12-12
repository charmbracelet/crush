package diffview

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func TestCreateSyntaxCacheKey_DistinguishesNoColorFromBlack(t *testing.T) {
	t.Parallel()

	dv := New()
	blackKey := dv.createSyntaxCacheKey("return nil", lipgloss.Color("#000000"))
	noColorKey := dv.createSyntaxCacheKey("return nil", lipgloss.NoColor{})
	nilKey := dv.createSyntaxCacheKey("return nil", nil)

	require.NotEqual(t, blackKey, noColorKey, "NoColor must not collide with #000000 in the syntax cache")
	require.Equal(t, noColorKey, nilKey, "nil and NoColor both represent an unset background")
}

func TestDiffView_TransparentEqualLineDoesNotCollideWithBlackInsert(t *testing.T) {
	t.Parallel()

	st := DefaultDarkStyle()
	st.EqualLine.LineNumber = st.EqualLine.LineNumber.UnsetBackground()
	st.EqualLine.Code = st.EqualLine.Code.UnsetBackground()
	st.InsertLine.LineNumber = st.InsertLine.LineNumber.Background(lipgloss.Color("#000000"))
	st.InsertLine.Symbol = st.InsertLine.Symbol.Background(lipgloss.Color("#000000"))
	st.InsertLine.Code = st.InsertLine.Code.Background(lipgloss.Color("#000000"))

	before := "package main\n\nfunc f() int {\n\treturn 1\n}\n"
	after := "package main\n\nfunc f() int {\n\treturn 1\n\treturn 1\n}\n"

	out := New().
		ChromaStyle(styles.Get("monokai")).
		Style(st).
		Before("main.go", before).
		After("main.go", after).
		Width(60).
		String()

	lines := uv.NewScreenBuffer(60, lipgloss.Height(out))
	uv.NewStyledString(out).Draw(lines, lines.Bounds())

	// Find the equal "return 1" line (no '+') and the inserted line.
	var foundEqual, foundInsert bool
	for _, row := range lines.Lines {
		// Locate the 'r' of "return".
		rIdx := -1
		isInsert := false
		for i, c := range row {
			if c.Content == "+" {
				isInsert = true
			}
			if c.Content == "r" && i+5 < len(row) && row[i+1].Content == "e" && row[i+2].Content == "t" {
				rIdx = i
				break
			}
		}
		if rIdx < 0 {
			continue
		}
		if isInsert {
			foundInsert = true
			require.NotNil(t, row[rIdx].Style.Bg, "inserted line must keep its #000000 background")
		} else {
			foundEqual = true
			require.Nil(t, row[rIdx].Style.Bg, "transparent equal line must not inherit #000000 from syntax cache")
		}
	}
	require.True(t, foundEqual, "expected an equal return line in diff output")
	require.True(t, foundInsert, "expected an inserted return line in diff output")
}
