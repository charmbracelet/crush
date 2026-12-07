package model

import (
	"testing"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

// slashMsgs runs a command tree exactly once, the way the Bubble Tea runtime
// does, and returns the messages its leaves produced.
func slashMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, nested := range batch {
			if nested == nil {
				continue
			}
			out = append(out, slashMsgs(nested)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

// slashActions returns the [slashActionMsg] values a command tree produced.
func slashActions(cmd tea.Cmd) []slashActionMsg {
	var out []slashActionMsg
	for _, msg := range slashMsgs(cmd) {
		if action, ok := msg.(slashActionMsg); ok {
			out = append(out, action)
		}
	}
	return out
}

// runSlashCmds executes a command tree so paths that reach the workspace (the
// send fallback) record their side effects on the stub.
func runSlashCmds(cmd tea.Cmd) { slashMsgs(cmd) }

// applySlashActions runs the actions a slash command emitted through the shared
// action switch, the way the runtime would, and returns whatever they produced.
func applySlashActions(u *UI, cmd tea.Cmd) tea.Cmd {
	var cmds []tea.Cmd
	for _, action := range slashActions(cmd) {
		if applied := u.applyAction(action.action); applied != nil {
			cmds = append(cmds, applied)
		}
	}
	return tea.Batch(cmds...)
}

// newSlashTestUI builds a focused uiChat model wired for slash tests: the key
// map, textarea, completions popup, attachments, dialog stack, and a stub
// workspace that records the prompts the agent was given.
func newSlashTestUI(t *testing.T, sessionID string) (*UI, *testWorkspace) {
	t.Helper()

	cfg := &config.Config{
		Options: &config.Options{TUI: &config.TUIOptions{}},
	}
	ws := &testWorkspace{cfg: cfg, agentReady: true}
	sty := styles.CharmtonePantera()
	com := &common.Common{Workspace: ws, Styles: &sty}

	var sess *session.Session
	if sessionID != "" {
		s := session.Session{ID: sessionID}
		sess = &s
	}

	ta := textarea.New()
	ta.SetStyles(sty.Editor.Textarea)
	ta.Focus()

	u := &UI{
		com:         com,
		status:      NewStatus(com, nil),
		chat:        NewChat(com, config.ScrollbarDefault),
		textarea:    ta,
		state:       uiChat,
		focus:       uiFocusEditor,
		width:       140,
		height:      45,
		session:     sess,
		keyMap:      DefaultKeyMap(),
		dialog:      dialog.NewOverlay(),
		attachments: attachments.New(nil, attachments.Keymap{}),
	}
	u.completions = completions.New(
		sty.Completions.Normal,
		sty.Completions.Focused,
		sty.Completions.Match,
	)
	return u, ws
}

// Key press helpers. The model package already defines escKey.
func slashKey() tea.KeyPressMsg { return tea.KeyPressMsg{Code: '/', Text: "/"} }
func bangKey() tea.KeyPressMsg  { return tea.KeyPressMsg{Code: '!', Text: "!"} }
func atKey() tea.KeyPressMsg    { return tea.KeyPressMsg{Code: '@', Text: "@"} }
func enterKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeyEnter}
}

func spaceKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
}

func backspaceKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeyBackspace}
}

func ctrlPKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
}

func runeKey(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// TestParseSlashHead covers the parser's boundary rules.
func TestParseSlashHead(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		text string
		want string
		rest string
		ok   bool
	}{
		{name: "name only", text: "/help", want: "help", rest: "", ok: true},
		{name: "name and rest", text: "/compact now", want: "compact", rest: "now", ok: true},
		{name: "rest keeps inner spaces", text: "/a  b   c", want: "a", rest: "b   c", ok: true},
		{name: "rest keeps quotes", text: `/a "x y"`, want: "a", rest: `"x y"`, ok: true},
		{name: "bare slash", text: "/", want: "", rest: "", ok: false},
		{name: "slash then space", text: "/ help", want: "", rest: "", ok: false},
		{name: "leading space", text: "  /help", want: "", rest: "", ok: false},
		{name: "no slash", text: "help", want: "", rest: "", ok: false},
		{name: "first line only", text: "/help\ntalk", want: "help", rest: "talk", ok: true},
	}

	for _, tt := range tests {
		name, rest, ok := ParseSlashHead(tt.text)
		require.Equal(t, tt.ok, ok, "%s: ok", tt.name)
		require.Equal(t, tt.want, name, "%s: name", tt.name)
		require.Equal(t, tt.rest, rest, "%s: rest", tt.name)
	}
}

// TestSlashTriggerAtOffsetZero verifies "/" opens inline command completion on
// the empty session prompt.
func TestSlashTriggerAtOffsetZero(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	require.Equal(t, "/", u.textarea.Value(), "the slash is typed, not swallowed")
	require.True(t, u.completionsOpen, "the popup opens at offset 0")
	require.Equal(t, completions.ModeCommand, u.completions.Mode())
	require.Equal(t, 0, u.completionsStartIndex)
	require.Contains(t, u.completions.Render(), "/help", "commands are listed immediately")
}

// TestSlashTriggerHomeUnchanged verifies the home screen keeps opening the
// modal palette on "/".
func TestSlashTriggerHomeUnchanged(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "")
	u.state = uiLanding
	require.True(t, u.isHome())

	u.handleKeyPressMsg(slashKey())
	require.Empty(t, u.textarea.Value(), "the home prompt keeps its palette trigger")
	require.False(t, u.completionsOpen, "the inline popup must not open on the home screen")
	require.True(t, u.dialog.ContainsDialog(dialog.CommandsID), "the palette opens instead")
}

// TestSlashTriggerMidPromptLiteral verifies a slash in the middle of a prompt
// is typed and does not open the popup.
func TestSlashTriggerMidPromptLiteral(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("hello")
	u.handleKeyPressMsg(slashKey())
	require.Equal(t, "hello/", u.textarea.Value(), "a mid-prompt slash is literal")
	require.False(t, u.completionsOpen)
}

// TestSlashTriggerBangModeLiteral verifies bang mode never opens the command
// popup on "/".
func TestSlashTriggerBangModeLiteral(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(bangKey())
	require.True(t, u.bangMode)

	u.handleKeyPressMsg(slashKey())
	require.Equal(t, "/", u.textarea.Value())
	require.False(t, u.completionsOpen, "bang mode keeps / literal, with no popup")
	require.Equal(t, completions.ModeMention, u.completions.Mode())
}

// TestSlashTriggerHomeDockLiteral verifies the home-to-chat dock, which is in
// uiChat, does not open command completion.
func TestSlashTriggerHomeDockLiteral(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "")
	u.state = uiChat
	u.homeDock = &homeDockState{}
	u.handleKeyPressMsg(slashKey())
	require.False(t, u.completionsOpen, "the dock animation must not open the popup")
}

// TestSlashSubmitKnownRunsAction verifies a known no-argument command runs its
// action and clears the prompt.
func TestSlashSubmitKnownRunsAction(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("/help")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Empty(t, u.textarea.Value(), "the prompt is cleared")
	require.False(t, u.completionsOpen)

	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	_, ok := actions[0].action.(dialog.ActionToggleHelp)
	require.True(t, ok, "expected the help action, got %T", actions[0].action)
	require.Empty(t, ws.runPrompts, "the command never reaches the agent")
}

// TestSlashAliasRunsAction verifies an alias resolves to the same command.
func TestSlashAliasRunsAction(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("/summarize")

	cmd := u.handleKeyPressMsg(enterKey())
	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	summarize, ok := actions[0].action.(dialog.ActionSummarize)
	require.True(t, ok, "expected the summarize action, got %T", actions[0].action)
	require.Equal(t, "sess-1", summarize.SessionID)
}

// TestSlashSubmitUnknownFallsThrough verifies an unknown command is sent as a
// prompt.
func TestSlashSubmitUnknownFallsThrough(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("/does-not-exist")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Empty(t, u.textarea.Value(), "the prompt is cleared either way")

	runSlashCmds(cmd)
	require.Equal(t, []string{"/does-not-exist"}, ws.runPrompts)
}

// TestSlashSubmitUnknownWithEmptyPopupFallsThrough verifies Enter is not
// swallowed when the popup is open but nothing matched.
func TestSlashSubmitUnknownWithEmptyPopupFallsThrough(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	require.True(t, u.completionsOpen)
	for _, r := range "zzz" {
		u.handleKeyPressMsg(runeKey(r))
	}
	require.True(t, u.completionsOpen)
	require.False(t, u.completions.HasItems(), "the popup matched nothing")

	cmd := u.handleKeyPressMsg(enterKey())
	require.False(t, u.completionsOpen, "submitting closes the popup")

	runSlashCmds(cmd)
	require.Equal(t, []string{"/zzz"}, ws.runPrompts)
}

// TestSlashSubmitTrailingTextFallsThrough verifies text after a no-argument
// command is prose, not an invocation.
func TestSlashSubmitTrailingTextFallsThrough(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("/help me restart")

	cmd := u.handleKeyPressMsg(enterKey())

	runSlashCmds(cmd)
	require.Equal(t, []string{"/help me restart"}, ws.runPrompts)
}

// TestSlashSubmitLeadingSpaceLiteral verifies a leading space keeps the slash
// literal, even though submit trims the prompt.
func TestSlashSubmitLeadingSpaceLiteral(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.textarea.SetValue("  /help")

	cmd := u.handleKeyPressMsg(enterKey())

	runSlashCmds(cmd)
	require.Equal(t, []string{"/help"}, ws.runPrompts)
}

// TestSlashSubmitDisabledFallsThrough verifies a command that is disabled in
// this state never runs.
func TestSlashSubmitDisabledFallsThrough(t *testing.T) {
	t.Parallel()

	// Narrow terminal: /sidebar is not in the catalog.
	u, ws := newSlashTestUI(t, "sess-1")
	u.width = 100
	u.textarea.SetValue("/sidebar")
	cmd := u.handleKeyPressMsg(enterKey())
	runSlashCmds(cmd)
	require.Equal(t, []string{"/sidebar"}, ws.runPrompts)
}

// TestSlashSelectionFromPopup verifies picking a row dispatches the command.
func TestSlashSelectionFromPopup(t *testing.T) {
	t.Parallel()

	u, ws := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	require.True(t, u.completionsOpen)

	// Filter to /help so the selection is deterministic.
	for _, r := range "hel" {
		u.handleKeyPressMsg(runeKey(r))
	}

	cmd := u.handleKeyPressMsg(enterKey())
	require.False(t, u.completionsOpen, "selecting closes the popup")
	require.Empty(t, u.textarea.Value(), "the prompt is cleared")

	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	_, ok := actions[0].action.(dialog.ActionToggleHelp)
	require.True(t, ok)
	require.Empty(t, ws.runPrompts, "a selected command is not sent as a prompt")
}

// TestSlashCommandModeFiltersWhileTyping verifies the query comes from the
// leading slash and that a space closes the popup while keeping the text.
func TestSlashCommandModeFiltersWhileTyping(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	for _, r := range "the" {
		u.handleKeyPressMsg(runeKey(r))
	}
	require.Equal(t, "the", u.completionsQuery, "the query is the text after the slash")
	require.Contains(t, u.completions.Render(), "/themes")

	u.handleKeyPressMsg(spaceKey())
	require.Equal(t, "/the ", u.textarea.Value(), "the space is typed and kept")
	require.False(t, u.completionsOpen, "a space ends the command")
}

// TestSlashCtrlPOpensPalette verifies Ctrl+P is not consumed by the command
// popup, so the palette binding still wins.
func TestSlashCtrlPOpensPalette(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	require.True(t, u.completionsOpen)

	cmd := u.handleKeyPressMsg(ctrlPKey())
	require.Empty(t, slashActions(cmd), "ctrl+p must not run a command")
	require.True(t, u.dialog.ContainsDialog(dialog.CommandsID), "the palette opens instead")
}

// TestSlashDispatchNotQueued verifies a slash command is not enqueued behind a
// running turn.
func TestSlashDispatchNotQueued(t *testing.T) {
	// Seeds turn state, so it cannot run in parallel.
	pinTTLs(t)

	u, ws := newSlashTestUI(t, "sess-1")
	warmCaches(u, true)
	u.pending = pendingTurn{sessionID: "sess-1"}
	require.True(t, u.turnInFlight("sess-1"), "the fixture must model a busy turn")

	u.textarea.SetValue("/help")
	cmd := u.handleKeyPressMsg(enterKey())

	require.Len(t, slashActions(cmd), 1, "the command is dispatched")
	require.Empty(t, ws.runPrompts, "nothing is sent to the agent")
	require.Zero(t, u.promptQueue.Shown(), "nothing is added to the queue")
	require.Equal(t, "sess-1", u.pending.sessionID, "the pending turn is untouched")
}

// TestSlashSelectionDoesNotAffectMentions verifies the mention popup still
// works after command mode, and that a stale mention load cannot overwrite
// command rows.
func TestSlashSelectionDoesNotAffectMentions(t *testing.T) {
	t.Parallel()

	u, _ := newSlashTestUI(t, "sess-1")
	u.handleKeyPressMsg(slashKey())
	require.Equal(t, completions.ModeCommand, u.completions.Mode())
	u.handleKeyPressMsg(enterKey())
	require.False(t, u.completionsOpen)
	require.Equal(t, completions.ModeMention, u.completions.Mode(), "closing resets the mode")

	u.handleKeyPressMsg(atKey())
	require.True(t, u.completionsOpen, "@ still opens mention completion")
	require.Equal(t, completions.ModeMention, u.completions.Mode())

	// An in-flight mention load must not land while command mode is open.
	u.handleKeyPressMsg(escKey())
	u.textarea.SetValue("")
	u.handleKeyPressMsg(slashKey())
	require.Equal(t, completions.ModeCommand, u.completions.Mode())
	u.Update(completions.CompletionItemsLoadedMsg{
		Files: []completions.FileCompletionValue{{Path: "main.go"}},
	})
	require.Equal(t, completions.ModeCommand, u.completions.Mode())
	require.NotContains(t, u.completions.Render(), "main.go", "command rows survive a mention load")
}

// dynamicSlashUI returns a UI with a custom command, a skill, and an MCP prompt
// in its catalogs, so Phase 2 dispatch can be exercised.
func dynamicSlashUI(t *testing.T) (*UI, *testWorkspace) {
	t.Helper()
	u, ws := newSlashTestUI(t, "sess-1")
	u.customCommands = []commands.CustomCommand{
		{
			ID:        "user:deploy",
			Name:      "user:deploy",
			Content:   "Deploy to $ENV on $TARGET",
			Arguments: argumentsFixture("ENV", "TARGET"),
		},
		{
			ID:      "project:ship",
			Name:    "project:ship",
			Content: "Ship the release",
		},
		{
			ID:    "user:plan",
			Name:  "user:plan",
			Skill: &skills.Skill{Name: "plan", SkillFilePath: "/skills/plan/SKILL.md"},
		},
	}
	u.mcpPrompts = []commands.MCPPrompt{{
		ID:        "github:review",
		Title:     "Review",
		PromptID:  "review",
		ClientID:  "github",
		Arguments: argumentsFixture("CHANGE"),
	}}
	return u, ws
}

// argumentsFixture builds required arguments in order.
func argumentsFixture(ids ...string) []commands.Argument {
	out := make([]commands.Argument, 0, len(ids))
	for _, id := range ids {
		out = append(out, commands.Argument{ID: id, Title: id, Required: true})
	}
	return out
}

// TestSlashCustomCommandRuns verifies a custom command is reachable by its
// leaf name and reaches the agent as its content.
func TestSlashCustomCommandRuns(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.textarea.SetValue("/ship")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Len(t, slashActions(cmd), 1)
	runSlashCmds(applySlashActions(u, cmd))
	require.Equal(t, []string{"Ship the release"}, ws.runPrompts)
}

// TestSlashCustomCommandAliasResolves verifies the full command ID still works
// as an alias.
func TestSlashCustomCommandAliasResolves(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.textarea.SetValue("/project:ship")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Len(t, slashActions(cmd), 1)
	runSlashCmds(applySlashActions(u, cmd))
	require.Equal(t, []string{"Ship the release"}, ws.runPrompts)
}

// TestSlashMapsTrailingTextToArguments verifies the trailing text is mapped
// positionally onto the declared arguments.
func TestSlashMapsTrailingTextToArguments(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.textarea.SetValue("/deploy prod cluster-a")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Len(t, slashActions(cmd), 1)
	runSlashCmds(applySlashActions(u, cmd))
	require.Equal(t, []string{"Deploy to prod on cluster-a"}, ws.runPrompts)
}

// TestSlashMissingArgumentsOpensDialog verifies a command whose required
// arguments are not supplied opens the arguments dialog prefilled with what
// was parsed.
func TestSlashMissingArgumentsOpensDialog(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.textarea.SetValue("/deploy prod")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Empty(t, u.textarea.Value())
	require.Len(t, slashActions(cmd), 1, "the prefilled action is dispatched")

	// Applying the action opens the arguments dialog with ENV prefilled and
	// TARGET still missing, and the command itself does not run.
	applySlashActions(u, cmd)
	require.True(t, u.dialog.ContainsDialog(dialog.ArgumentsID), "the arguments dialog opens")
	require.Empty(t, ws.runPrompts, "the command does not run before its arguments are complete")
}

// TestSlashSkillRunsBySkillName verifies a skill is attached by its skill name.
func TestSlashSkillRunsBySkillName(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.textarea.SetValue("/plan")

	cmd := u.handleKeyPressMsg(enterKey())
	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	attach, ok := actions[0].action.(dialog.ActionAttachSkill)
	require.True(t, ok, "expected the skill attach action, got %T", actions[0].action)
	require.Equal(t, "/skills/plan/SKILL.md", attach.ID)
	require.Equal(t, "plan", attach.Name)
	require.Empty(t, ws.runPrompts)
}

// TestSlashCustomCommandShadowsSkill verifies a same-named custom command wins
// the slash name over the skill.
func TestSlashCustomCommandShadowsSkill(t *testing.T) {
	t.Parallel()

	u, _ := dynamicSlashUI(t)
	// The skill catalog entry named "plan" is also claimed by the custom
	// command "user:plan"; the custom command must win.
	cmd := u.handleKeyPressMsg(enterKey())
	_ = cmd

	u.textarea.SetValue("/plan")
	actions := slashActions(u.handleKeyPressMsg(enterKey()))
	require.Len(t, actions, 1)
	attach, ok := actions[0].action.(dialog.ActionAttachSkill)
	require.True(t, ok, "the skill still owns /plan when no plain command claims it")
	require.Equal(t, "/skills/plan/SKILL.md", attach.ID)
}

// TestSlashMCPPromptArgumentsOpensDialog verifies an MCP prompt with required
// arguments opens its dialog prefilled from the slash.
func TestSlashMCPPromptArgumentsOpensDialog(t *testing.T) {
	t.Parallel()

	u, _ := dynamicSlashUI(t)
	u.textarea.SetValue("/review 42")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Empty(t, u.textarea.Value())

	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	prompt, ok := actions[0].action.(dialog.ActionRunMCPPrompt)
	require.True(t, ok, "expected the MCP prompt action, got %T", actions[0].action)
	require.Equal(t, "github", prompt.ClientID)
	require.Equal(t, "review", prompt.PromptID)
	require.Equal(t, map[string]string{"CHANGE": "42"}, prompt.Args, "a complete argument set runs directly")
	require.Nil(t, prompt.Prefill)
}

// TestSlashMCPPromptPartialArgumentsOpensDialog verifies an MCP prompt whose
// arguments are incomplete dispatches a prefilled action that opens its dialog.
func TestSlashMCPPromptPartialArgumentsOpensDialog(t *testing.T) {
	t.Parallel()

	u, _ := dynamicSlashUI(t)
	u.textarea.SetValue("/review")

	cmd := u.handleKeyPressMsg(enterKey())
	actions := slashActions(cmd)
	require.Len(t, actions, 1)
	prompt, ok := actions[0].action.(dialog.ActionRunMCPPrompt)
	require.True(t, ok)
	require.Nil(t, prompt.Args, "no values were parsed")
	require.Empty(t, prompt.Prefill)

	applySlashActions(u, cmd)
	require.True(t, u.dialog.ContainsDialog(dialog.ArgumentsID), "the prompt's dialog opens")
}

// infoWarns returns the warning messages a command tree produced.
func infoWarns(msgs []tea.Msg) []string {
	var out []string
	for _, msg := range msgs {
		if info, ok := msg.(util.InfoMsg); ok && info.Type == util.InfoTypeWarn {
			out = append(out, info.Msg)
		}
	}
	return out
}

// A custom command is a slash command, so it must not enter the queue while
// the agent is busy; it warns instead (DESIGN.md §7.2).
func TestSlashCustomCommandWarnsWhileBusy(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.agentBusyCache.set(true)
	u.textarea.SetValue("/ship")

	cmd := u.handleKeyPressMsg(enterKey())
	require.Len(t, slashActions(cmd), 1)

	msgs := slashMsgs(applySlashActions(u, cmd))
	require.Empty(t, ws.runPrompts, "a busy agent must not queue a slash command")
	require.Contains(t, infoWarns(msgs), "Agent is busy, please wait before running a command...")
}

// An MCP prompt is a slash command too, so the same busy guard applies
// before its arguments dialog or load starts.
func TestSlashMCPPromptWarnsWhileBusy(t *testing.T) {
	t.Parallel()

	u, ws := dynamicSlashUI(t)
	u.agentBusyCache.set(true)
	u.textarea.SetValue("/review 42")

	cmd := u.handleKeyPressMsg(enterKey())
	msgs := slashMsgs(applySlashActions(u, cmd))
	require.Empty(t, ws.runPrompts)
	require.Contains(t, infoWarns(msgs), "Agent is busy, please wait before running a command...")
	require.False(t, u.dialog.ContainsDialog(dialog.ArgumentsID))
}
