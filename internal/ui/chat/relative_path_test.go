package chat

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// toolInput builds a tool call input from params, quoting paths so Windows
// separators survive the JSON round trip.
func toolInput(t *testing.T, params map[string]string) string {
	t.Helper()
	b, err := json.Marshal(params)
	require.NoError(t, err)
	return string(b)
}

// TestToolHeadersShowRelativePaths guards that a tool header shortens a path
// inside the session's working directory to a relative one, and falls back to
// the full path for paths outside it.
func TestToolHeadersShowRelativePaths(t *testing.T) {
	t.Parallel()

	// TempDir is absolute on every platform, including on Windows where a
	// leading separator alone does not make a path absolute.
	wd := filepath.Join(t.TempDir(), "project")
	inside := filepath.Join(wd, "internal", "ui", "common", "diff.go")
	// Short enough to stay in the header: temp dirs are too long to fit
	// beside a grep pattern.
	outside := filepath.Join(filepath.VolumeName(wd), string(filepath.Separator), "elsewhere", "file.go")

	sty := styles.CharmtonePantera()

	t.Run("view", func(t *testing.T) {
		t.Parallel()
		ctx := &ViewToolRenderContext{}
		out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
			ToolCall: message.ToolCall{
				ID:       "v1",
				Name:     "view",
				Input:    toolInput(t, map[string]string{"file_path": inside}),
				Finished: true,
			},
			Status:     ToolStatusSuccess,
			WorkingDir: wd,
		}))
		require.Contains(t, out, filepath.Join("internal", "ui", "common", "diff.go"))
		require.NotContains(t, out, wd)
	})

	t.Run("grep path option", func(t *testing.T) {
		t.Parallel()
		ctx := &GrepToolRenderContext{}
		out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
			ToolCall: message.ToolCall{
				ID:       "g1",
				Name:     "grep",
				Input:    toolInput(t, map[string]string{"pattern": "foo", "path": inside}),
				Finished: true,
			},
			Status:     ToolStatusSuccess,
			WorkingDir: wd,
		}))
		require.Contains(t, out, "path="+filepath.Join("internal", "ui", "common", "diff.go"))
	})

	t.Run("outside the working dir keeps the full path", func(t *testing.T) {
		t.Parallel()
		ctx := &GrepToolRenderContext{}
		out := ansi.Strip(ctx.RenderTool(&sty, 120, &ToolRenderOpts{
			ToolCall: message.ToolCall{
				ID:       "g2",
				Name:     "grep",
				Input:    toolInput(t, map[string]string{"pattern": "foo", "path": outside}),
				Finished: true,
			},
			Status:     ToolStatusSuccess,
			WorkingDir: wd,
		}))
		require.Contains(t, out, "path="+outside)
	})
}
