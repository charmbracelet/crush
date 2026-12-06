package model

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/workspace"
)

// updateComposerGoldens rewrites the golden captures under
// docs/tui-comparison/goldens when set.
var updateComposerGoldens = flag.Bool("update-composer-goldens", false, "rewrite composer golden captures")

func composerGoldenUI(width, height int) *UI {
	u := newTestUI()
	u.width = width
	u.height = height
	u.com.Workspace = &testWorkspace{}
	u.agentReady = true
	u.agentModel = workspace.AgentModel{
		Agent: config.AgentCoder,
		CatwalkCfg: catwalk.Model{
			Name:          "Claude Sonnet 4",
			ContextWindow: 200_000,
		},
		ModelCfg: config.SelectedModel{Provider: "anthropic"},
	}
	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
	u.gitBranch = "main"
	u.textarea.SetValue("Explain this codebase")
	u.updateLayoutAndSize()
	return u
}

func TestComposerGoldenCaptures(t *testing.T) {
	t.Parallel()

	type capture struct {
		name    string
		width   int
		height  int
		bang    bool
		focused bool
	}
	cases := []capture{
		{name: "focused", width: 80, height: 24, focused: true},
		{name: "blurred", width: 80, height: 24, focused: false},
		{name: "shell", width: 80, height: 24, bang: true, focused: true},
		{name: "narrow", width: 40, height: 20, focused: true},
	}

	dir := filepath.Join("..", "..", "..", "docs", "tui-comparison", "goldens")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			u := composerGoldenUI(tc.width, tc.height)
			u.bangMode = tc.bang
			if tc.focused {
				u.focus = uiFocusEditor
				u.textarea.Focus()
			} else {
				u.focus = uiFocusMain
				u.textarea.Blur()
			}
			u.setEditorPrompt(permission.PermissionModeNormal)

			got := ansi.Strip(u.renderEditorView(u.layout.editor.Dx()))
			path := filepath.Join(dir, "composer-"+tc.name+".txt")
			if *updateComposerGoldens {
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
				return
			}

			want, err := os.ReadFile(path)
			require.NoError(t, err, "missing golden; run with -update-composer-goldens")
			require.Equal(t, string(want), got)
		})
	}
}
