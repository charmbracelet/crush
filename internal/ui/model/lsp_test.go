package model

import (
	"testing"

	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestHeaderShowsDiagnosticSeverity covers the compact header's diagnostics:
// it renders each severity with its own glyph, the same way the sidebar
// renders each server, so a warning count never reads as an error count.
func TestHeaderShowsDiagnosticSeverity(t *testing.T) {
	// Not parallel: t.Setenv is process-wide, as is the nerdfont probe memo.
	t.Setenv(nerdfont.EnvVar, "false")
	nerdfont.Reset()
	t.Cleanup(nerdfont.Reset)
	u := newPrismTestUI()

	render := func(counts lsp.DiagnosticCounts) string {
		details, _ := renderHeaderDetails(u.com, u.session, counts, false, "ctrl+d", 120, nil, nil, "", 0, 0, 0)
		return ansi.Strip(details)
	}

	warnings := render(lsp.DiagnosticCounts{Warning: 40})
	require.Contains(t, warnings, "W40")
	require.NotContains(t, warnings, "E40", "a warning count must not wear the error glyph")

	require.Contains(t, render(lsp.DiagnosticCounts{Error: 40}), "E40")
	require.NotContains(t, render(lsp.DiagnosticCounts{}), "E", "no diagnostics leaves no count in the header")
}

// TestLSPDiagnosticsIcons covers the LSP diagnostic counts shown in the
// sidebar: the Nerd Font severity glyphs render only when the terminal is
// expected to render them, and the E, W, I, and H letters remain the
// fallback otherwise.
func TestLSPDiagnosticsIcons(t *testing.T) {
	// Not parallel: t.Setenv is process-wide, as is the nerdfont probe memo.
	st := styles.CharmtonePantera()
	diagnostics := lsp.DiagnosticCounts{Error: 1, Warning: 2, Information: 3, Hint: 4}

	tests := []struct {
		name      string
		nerdFonts string
		want      string
	}{
		{
			name:      "glyphs with nerd font support",
			nerdFonts: "true",
			want: styles.LSPErrorIcon + "1 " +
				styles.LSPWarningIcon + "2 " +
				styles.LSPHintIcon + "4 " +
				styles.LSPInfoIcon + "3",
		},
		{
			name:      "letters without nerd font support",
			nerdFonts: "false",
			want:      "E1 W2 H4 I3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(nerdfont.EnvVar, tt.nerdFonts)
			nerdfont.Reset()
			t.Cleanup(nerdfont.Reset)

			require.Equal(t, tt.want, ansi.Strip(lspDiagnostics(&st, diagnostics)))
		})
	}
}
