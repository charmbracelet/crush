package chat

import (
	"flag"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/golden"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// updateChatGoldens rewrites the chat primitive captures under
// docs/tui-comparison/goldens when set.
var updateChatGoldens = flag.Bool("update-chat-goldens", false, "rewrite chat golden captures")

// TestPanelGoldenCaptures pins the raised panel primitive at wide and narrow
// widths: title header with spinner/error, and a path header that truncates.
func TestPanelGoldenCaptures(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	dir := filepath.Join("..", "..", "..", "docs", "tui-comparison", "goldens")

	cases := []struct {
		name  string
		width int
		panel panel
	}{
		{
			name:  "panel-title-80",
			width: 80,
			panel: panel{
				header:    panelHeader{kind: panelHeaderTitle, title: "# Wrote internal/ui/chat/panel.go"},
				spinner:   "◐",
				body:      "package chat\n\n// panel is a raised block.",
				errorText: "permission denied",
			},
		},
		{
			name:  "panel-path-48",
			width: 48,
			panel: panel{
				header: panelHeader{
					kind:  panelHeaderPath,
					label: "Edit",
					path:  "internal/ui/chat/a/very/long/path/to/file.go",
				},
				body:      "diff --git a/file.go b/file.go",
				clickable: true,
				hovered:   true,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := golden.Strip(tc.panel.Render(&sty, tc.width))
			golden.Assert(t, dir, tc.name+".txt", got, *updateChatGoldens)
		})
	}
}
