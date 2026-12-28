package chat

import (
	"os"
	"testing"
	"time"

	"charm.land/glamour/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/dlclark/regexp2/v2"
)

// TestMain stops chroma's 250ms per-match regexp timeout from firing on a
// stalled CI runner. Chroma treats a timed-out match as no match, so the
// same code gets other token types and colors and two renders of the same diff differ.
// regexp2 adds its check period to every deadline, so a day-long period
// means the deadline is never reached.
func TestMain(m *testing.M) {
	regexp2.SetTimeoutCheckPeriod(24 * time.Hour)
	// The first renderer with colors of its own that meets code registers them
	// for all, which races with the renderers of other tests. Crush has none,
	// but the tests do, so get it over with.
	if r, err := glamour.NewTermRenderer(glamour.WithStyles(styles.CharmtonePantera().Markdown)); err == nil {
		_, _ = r.Render("```\ncode\n```")
	}
	os.Exit(m.Run())
}
