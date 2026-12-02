package model

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/exitbanner"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// visualAuditDir is where the audit stores captured renders, relative to this
// package directory.
const visualAuditDir = "../../../docs/audit/artifacts"

func writeVisualArtifact(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(visualAuditDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(visualAuditDir, name), []byte(content+"\n"), 0o644))
}

// visualAuditTimers and visualAuditGreeting normalize the only
// non-deterministic parts of a render: elapsed-time counters and the random
// exit greeting. This keeps captured artifacts stable across runs.
// visualAuditDuration matches the human-friendly durations rendered by
// common.FormatDuration (e.g. "5s", "1m 2s", "1h 3m"). A turn timer started
// by another test can leak into these renders, so strip any duration the
// live UI may append.
const visualAuditDuration = `(?:\d+h \d+m|\d+m \d+s|\d+s)`

var (
	visualAuditWaiting  = regexp.MustCompile(`Waiting for tool response(?: for ` + visualAuditDuration + `)?(?: \(` + visualAuditDuration + ` total\))?`)
	visualAuditPerm     = regexp.MustCompile(`Requesting permission\.\.\.(?: ` + visualAuditDuration + `)?`)
	visualAuditRunning  = regexp.MustCompile(visualAuditDuration + ` (Reading file…)`)
	visualAuditGreeting = regexp.MustCompile(`(Thanks for using Crush!).*`)
)

func normalizeVisualArtifact(s string) string {
	s = visualAuditWaiting.ReplaceAllString(s, "Waiting for tool response")
	s = visualAuditPerm.ReplaceAllString(s, "Requesting permission...")
	s = visualAuditRunning.ReplaceAllString(s, "$1")
	s = visualAuditGreeting.ReplaceAllString(s, "$1")
	return s
}

// assertNoStaleToolLabels rejects labels for tools that were removed or
// renamed. Only unambiguous names are checked so ordinary prose is safe.
func assertNoStaleToolLabels(t *testing.T, out string) {
	t.Helper()
	for _, stale := range []string{
		"multiedit", "agentic_fetch", "agent_dispatch", "agent_status",
		"sourcegraph", "View tool", "bash tool",
	} {
		require.NotContains(t, out, stale)
	}
}

// TestVisualAuditLanding captures the first screen at wide, medium, and
// narrow sizes and checks the prompt survives where it should.
func TestVisualAuditLanding(t *testing.T) {
	sizes := []struct {
		name          string
		width, height int
		wantPrompt    bool
	}{
		{"80x24", 80, 24, true},
		{"120x40", 120, 40, true},
		{"40x15", 40, 15, false},
	}
	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			ui := newHomeEditorUI()
			ui.width, ui.height = sz.width, sz.height
			ui.textarea.SetWidth(sz.width)

			scr := uv.NewScreenBuffer(sz.width, sz.height)
			ui.Draw(scr, scr.Bounds())
			out := ansi.Strip(scr.Render())

			require.NotEmpty(t, out)
			if sz.wantPrompt {
				require.Contains(t, out, "What shall we build?")
			}
			assertNoStaleToolLabels(t, out)
			writeVisualArtifact(t, "landing_"+sz.name+".txt", out)
		})
	}
}

// visualAuditChatItems builds a prompt exchange plus tool rows in the running,
// success, failure, and permission states.
func visualAuditChatItems(sty *styles.Styles) []chat.MessageItem {
	user := &message.Message{
		ID:        "u1",
		SessionID: "s1",
		Role:      message.User,
		Parts:     []message.ContentPart{message.TextContent{Text: "Explain how the agent loop runs a tool."}},
	}
	assistant := &message.Message{
		ID:        "a1",
		SessionID: "s1",
		Role:      message.Assistant,
		Model:     "mock",
		Provider:  "mock",
		Parts:     []message.ContentPart{message.TextContent{Text: "It calls the tool, waits for the result, then continues."}},
	}

	readCall := message.ToolCall{
		ID: "tc-read", Name: tools.ReadToolName,
		Input: `{"path":"internal/agent/agent.go"}`, Finished: true,
	}
	readItem := chat.NewToolMessageItem(sty, "a2", readCall, nil, false, "/")
	readItem.SetStatus(chat.ToolStatusRunning)

	shellCall := message.ToolCall{
		ID: "tc-shell", Name: tools.ShellToolName,
		Input: `{"command":"go test ./internal/agent/tools/","description":"run tools tests"}`, Finished: true,
	}
	shellResult := &message.ToolResult{
		ToolCallID: "tc-shell", Name: tools.ShellToolName,
		Content: "ok github.com/charmbracelet/crush/internal/agent/tools",
	}
	shellItem := chat.NewToolMessageItem(sty, "a3", shellCall, shellResult, false, "/")
	shellItem.SetStatus(chat.ToolStatusSuccess)

	editCall := message.ToolCall{
		ID: "tc-edit", Name: tools.EditToolName,
		Input: `{"path":"internal/agent/tools/edit.go","oldString":"old","newString":"new"}`, Finished: true,
	}
	editResult := &message.ToolResult{
		ToolCallID: "tc-edit", Name: tools.EditToolName,
		Content: "oldString not found in file", IsError: true,
	}
	editItem := chat.NewToolMessageItem(sty, "a4", editCall, editResult, false, "/")
	editItem.SetStatus(chat.ToolStatusError)

	grepCall := message.ToolCall{
		ID: "tc-grep", Name: tools.GrepToolName,
		Input: `{"pattern":"ToolStatus","path":"internal/ui/chat"}`, Finished: true,
	}
	grepItem := chat.NewToolMessageItem(sty, "a5", grepCall, nil, false, "/")
	grepItem.SetStatus(chat.ToolStatusAwaitingPermission)

	return []chat.MessageItem{
		chat.NewUserMessageItem(sty, user, nil),
		chat.NewAssistantMessageItem(sty, assistant),
		readItem, shellItem, editItem, grepItem,
	}
}

// TestVisualAuditPromptAndToolStates renders the conversation at three sizes
// and captures each. It also guards the user-visible labels for the renamed
// read and shell tools.
func TestVisualAuditPromptAndToolStates(t *testing.T) {
	sizes := []struct {
		name          string
		width, height int
	}{
		{"80x24", 80, 24},
		{"120x40", 120, 40},
		{"40x15", 40, 15},
	}
	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			ui := newTestUI()
			ui.chat.AppendMessages(visualAuditChatItems(ui.com.Styles)...)
			ui.chat.SetSize(sz.width, sz.height)
			ui.chat.ScrollToBottom()

			scr := uv.NewScreenBuffer(sz.width, sz.height)
			ui.chat.Draw(scr, scr.Bounds())
			out := ansi.Strip(scr.Render())

			require.NotEmpty(t, out)
			require.Contains(t, out, "Shell")
			if sz.height >= 24 {
				require.Contains(t, out, "Read")
			}
			assertNoStaleToolLabels(t, out)
			writeVisualArtifact(t, "chat_tools_"+sz.name+".txt", normalizeVisualArtifact(out))
		})
	}
}

// TestVisualAuditResize checks that resizing down and back up keeps the chat
// renderable with the same labels and no leftovers.
func TestVisualAuditResize(t *testing.T) {
	ui := newTestUI()
	ui.chat.AppendMessages(visualAuditChatItems(ui.com.Styles)...)

	for _, sz := range [][2]int{{120, 40}, {40, 15}, {80, 24}, {120, 40}} {
		width, height := sz[0], sz[1]
		ui.chat.SetSize(width, height)
		ui.chat.ScrollToBottom()

		scr := uv.NewScreenBuffer(width, height)
		ui.chat.Draw(scr, scr.Bounds())
		out := ansi.Strip(scr.Render())
		require.NotEmpty(t, out)
		require.Contains(t, out, "Shell")
		if height >= 24 {
			require.Contains(t, out, "Read")
		}
		assertNoStaleToolLabels(t, out)
	}
}

// TestVisualAuditPermissionDialog captures the permission prompt surface.
func TestVisualAuditPermissionDialog(t *testing.T) {
	ui := newTestUIForPermissions()
	perm := permission.PermissionRequest{
		ID:          "perm-visual",
		SessionID:   "s1",
		ToolCallID:  "tc-shell",
		ToolName:    tools.ShellToolName,
		Description: "run the tools test suite",
		Action:      "run",
	}
	ui.dialog.OpenDialog(dialog.NewPermissions(ui.com, perm))

	const width, height = 80, 24
	scr := uv.NewScreenBuffer(width, height)
	ui.dialog.Draw(scr, scr.Bounds(), ui.com.Styles.Background)
	out := ansi.Strip(scr.Render())

	require.Contains(t, out, "Allow")
	require.Contains(t, out, "Deny")
	writeVisualArtifact(t, "permission_80x24.txt", normalizeVisualArtifact(out))
}

// TestVisualAuditExitBanner captures the post-quit banner styles.
func TestVisualAuditExitBanner(t *testing.T) {
	sty := styles.CharmtonePantera()
	sess := &session.Session{ID: "sess_visualaudit", Title: "Audit the TUI"}

	full := normalizeVisualArtifact(ansi.Strip(exitbanner.Render(&sty, config.ExitBannerDefault, sess, 80)))
	require.Contains(t, full, "Thanks for using Crush!")
	require.Contains(t, full, "crush -s")
	writeVisualArtifact(t, "exit_banner_full.txt", full)

	compact := ansi.Strip(exitbanner.Render(&sty, config.ExitBannerCompact, sess, 80))
	require.Contains(t, compact, "crush -s")
	writeVisualArtifact(t, "exit_banner_compact.txt", compact)

	require.Empty(t, exitbanner.Render(&sty, config.ExitBannerNone, sess, 80))
}
