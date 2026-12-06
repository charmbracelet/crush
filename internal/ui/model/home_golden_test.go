package model

import (
	"flag"
	"path/filepath"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/golden"
	"github.com/charmbracelet/crush/internal/workspace"
)

// updateUIGoldens rewrites the home and session baseline captures under
// docs/tui-comparison/goldens when set.
var updateUIGoldens = flag.Bool("update-ui-goldens", false, "rewrite UI golden captures")

func goldenAgentModel() workspace.AgentModel {
	return workspace.AgentModel{
		Agent: config.AgentCoder,
		CatwalkCfg: catwalk.Model{
			Name:          "Claude Sonnet 4",
			ContextWindow: 200_000,
		},
		ModelCfg: config.SelectedModel{
			Provider: "anthropic",
			Model:    "claude-sonnet-4-5",
		},
	}
}

func goldenConfig() *config.Config {
	return &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{},
	}
}

func homeGoldenUI(width, height int) *UI {
	u := newHomeEditorUI()
	u.width = width
	u.height = height
	u.com.Workspace = &testWorkspace{cfg: goldenConfig()}
	u.agentReady = true
	u.agentModel = goldenAgentModel()
	u.gitBranch = "main"
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.updateLayoutAndSize()
	return u
}

func sessionGoldenUI(width, height int) *UI {
	u := newTestUI()
	u.width = width
	u.height = height
	u.com.Workspace = &testWorkspace{cfg: goldenConfig()}
	u.dialog = dialog.NewOverlay()
	u.keyMap = DefaultKeyMap()
	u.status = NewStatus(u.com, u)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.session = &session.Session{ID: "golden"}
	u.agentReady = true
	u.agentModel = goldenAgentModel()
	u.gitBranch = "main"
	u.updateLayoutAndSize()
	return u
}

func TestUIGoldenCaptures(t *testing.T) {
	t.Parallel()

	dir := filepath.Join("..", "..", "..", "docs", "tui-comparison", "goldens")
	now := time.Date(2026, 12, 5, 15, 4, 5, 0, time.UTC)

	cases := []struct {
		name   string
		width  int
		height int
		home   bool
	}{
		{name: "home-80", width: 80, height: 24, home: true},
		{name: "home-140", width: 140, height: 40, home: true},
		{name: "session-idle-80", width: 80, height: 24},
		{name: "session-idle-140", width: 140, height: 40},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var u *UI
			if tc.home {
				u = homeGoldenUI(tc.width, tc.height)
			} else {
				u = sessionGoldenUI(tc.width, tc.height)
			}

			got := golden.Normalize(golden.Strip(u.View().Content), now)
			golden.Assert(t, dir, tc.name+".txt", got, *updateUIGoldens)
		})
	}
}
