package model

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/dustin/go-humanize"
)

// firstScreenProbe is the small, read-only snapshot shown on the quiet first
// screen. It is gathered once, off the Update goroutine, and is never
// refreshed: the first screen is a landing, not a dashboard.
type firstScreenProbe struct {
	GitStatus        string   // "clean", "2 modified", empty when unknown.
	Scratchpad       bool     // cwd is not inside a Git work tree.
	Language         string   // language inferred from a manifest file.
	ContextFiles     []string // instruction files found in cwd.
	Provider         string   // credential source detected in the environment.
	LastSessionTitle string   // most recently updated session, when one exists.
	LastSessionAge   string   // humanised age of that session.
}

// firstScreenProbeMsg carries the completed snapshot into Update.
type firstScreenProbeMsg struct{ probe firstScreenProbe }

// Single-key quick starts are only live while the composer is empty; as soon
// as the user types, the same keys belong to the prompt again.
var (
	firstScreenQuickDiffKey = key.NewBinding(key.WithKeys("d"))
	firstScreenQuickDiagKey = key.NewBinding(key.WithKeys("e"))
)

// firstScreenProbeCmd reads the few facts the first screen displays. Every
// read happens in the command so Update never blocks on Git or the disk.
func (m *UI) firstScreenProbeCmd() tea.Cmd {
	if m.com == nil || m.com.Workspace == nil {
		return nil
	}
	dir := m.com.Workspace.WorkingDir()
	return func() tea.Msg {
		probe := firstScreenProbe{}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain").Output()
		if err != nil {
			probe.Scratchpad = true
		} else {
			modified := 0
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					modified++
				}
			}
			if modified == 0 {
				probe.GitStatus = "clean"
			} else {
				probe.GitStatus = fmt.Sprintf("%d modified", modified)
			}
		}

		for _, manifest := range []struct{ file, language string }{
			{"go.mod", "go"},
			{"package.json", "node"},
			{"Cargo.toml", "rust"},
			{"pyproject.toml", "python"},
		} {
			if _, err := os.Stat(filepath.Join(dir, manifest.file)); err == nil {
				probe.Language = manifest.language
				break
			}
		}
		for _, name := range []string{"AGENTS.md", "CRUSH.md", "CLAUDE.md", "GEMINI.md"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				probe.ContextFiles = append(probe.ContextFiles, name)
			}
		}
		for _, name := range []string{
			"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "DEEPSEEK_API_KEY",
			"GROQ_API_KEY", "OPENROUTER_API_KEY", "OPENAI_BASE_URL", "OLLAMA_HOST",
		} {
			if os.Getenv(name) != "" {
				probe.Provider = name + " detected"
				break
			}
		}

		// Sessions are scoped to this workspace by the service, and the
		// list is ordered by updated_at, so the first entry is the resume
		// candidate. Keep this off the render path.
		if sessions, err := m.com.Workspace.ListSessions(ctx); err == nil && len(sessions) > 0 {
			probe.LastSessionTitle = sessions[0].Title
			if sessions[0].UpdatedAt > 0 {
				probe.LastSessionAge = humanize.Time(time.Unix(sessions[0].UpdatedAt, 0))
			}
		}
		return firstScreenProbeMsg{probe: probe}
	}
}

// firstScreenQuickStarts returns the single-key actions that are currently
// available. They are derived from cached state only, never probed per frame.
func (m *UI) firstScreenQuickStarts() []string {
	var actions []string
	if status := m.firstScreenProbe.GitStatus; status != "" && status != "clean" {
		actions = append(actions, "d review diff")
	}
	if m.lspErrorCount() > 0 {
		actions = append(actions, "e fix diagnostics")
	}
	return actions
}
