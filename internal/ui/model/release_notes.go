package model

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/crush/internal/workspace"
)

// releaseNotesMsg carries the release notes fetched for a version.
type releaseNotesMsg struct {
	version string
	release *update.Release
	err     error
	// manual is true when the user asked for the notes, rather than Crush
	// offering them on the first start of a new version.
	manual bool
}

// releaseNotesDue reports whether the release notes of the current version
// should be offered, and the version without its leading "v". They are
// offered once per stable version, unless turned off.
func releaseNotesDue(tui *config.TUIOptions, current string) (string, bool) {
	current = strings.TrimPrefix(current, "v")
	if !update.IsStable(current) || !tui.ShowReleaseNotes() {
		return current, false
	}
	return current, tui == nil || tui.ReleaseNotesSeen != current
}

// checkReleaseNotes fetches the release notes of the running version when
// this is its first start. A brand-new user has nothing to catch up on, so
// onboarding only records the version as seen.
func (m *UI) checkReleaseNotes() tea.Cmd {
	v, due := releaseNotesDue(m.com.Config().Options.TUI, version.Version)
	if !due {
		return nil
	}
	if m.state == uiOnboarding {
		return markReleaseNotesSeen(m.com.Workspace, v)
	}
	return fetchReleaseNotes(v, false)
}

// fetchReleaseNotes fetches the GitHub release of version.
func fetchReleaseNotes(version string, manual bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		release, err := update.ForVersion(ctx, version)
		return releaseNotesMsg{version: version, release: release, err: err, manual: manual}
	}
}

// markReleaseNotesSeen remembers that the release notes of version were
// offered, so they are not offered again.
func markReleaseNotesSeen(ws workspace.Workspace, version string) tea.Cmd {
	return func() tea.Msg {
		if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.release_notes_seen", version); err != nil {
			slog.Warn("Failed to remember the release notes as seen", "error", err)
		}
		return nil
	}
}

// hideReleaseNotes turns the release notes popup off for good.
func hideReleaseNotes(ws workspace.Workspace) tea.Cmd {
	return func() tea.Msg {
		if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.release_notes", false); err != nil {
			slog.Warn("Failed to turn off release notes", "error", err)
		}
		return nil
	}
}

// handleReleaseNotes opens the release notes dialog with fetched notes. When
// Crush offered them on its own, a failed fetch stays quiet and is retried on
// the next start, and the version is only marked seen once it was offered.
func (m *UI) handleReleaseNotes(msg releaseNotesMsg) tea.Cmd {
	if msg.err != nil {
		slog.Warn("Failed to fetch release notes", "version", msg.version, "error", msg.err)
		if msg.manual {
			return util.ReportError(fmt.Errorf("could not fetch the release notes: %w", msg.err))
		}
		return nil
	}
	if !msg.manual && (m.state == uiOnboarding || m.dialog.HasDialogs()) {
		return nil
	}
	m.dialog.CloseDialog(dialog.ReleaseNotesID)
	d := dialog.NewReleaseNotes(m.com, msg.version, msg.release.Body, msg.release.HTMLURL, msg.manual)
	if msg.manual {
		m.dialog.OpenDialog(d)
		return nil
	}
	// The popup opens while the user may already be typing.
	m.dialog.OpenDialogWithGrace(d)
	return markReleaseNotesSeen(m.com.Workspace, msg.version)
}
