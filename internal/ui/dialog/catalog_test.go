package dialog

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

// catalogFixture is the params shape shared by the catalog tests: a session,
// a queue, and a config exposing one MCP server and one skills path.
func catalogFixture() SystemCommandParams {
	return SystemCommandParams{
		SessionID:   "sess-1",
		HasSession:  true,
		HasQueue:    true,
		Transparent: false,
		PermMode:    permission.PermissionModeNormal,
		WindowWidth: 140,
		Config: &config.Config{
			MCP: config.MCPs{"github": config.MCPConfig{}},
			Options: &config.Options{
				SkillsPaths: []string{"/skills"},
				TUI:         &config.TUIOptions{},
			},
		},
		DockerMCPAvailable: nil,
	}
}

// slashNameByID indexes the catalog by command ID and returns its slash name.
func slashNameByID(cmdList []Command) map[string]string {
	out := make(map[string]string, len(cmdList))
	for _, cmd := range cmdList {
		if cmd.Slash == nil {
			out[cmd.ID] = ""
			continue
		}
		out[cmd.ID] = cmd.Slash.Name
	}
	return out
}

// TestCatalogSystemSlashNames pins the Phase 1 slash table.
func TestCatalogSystemSlashNames(t *testing.T) {

	t.Setenv("EDITOR", "vi")
	names := slashNameByID(BuildCatalog(catalogFixture(), nil, nil))

	want := map[string]string{
		"new_session":             "new",
		"switch_session":          "sessions",
		"summarize":               "compact",
		"quit":                    "exit",
		"toggle_help":             "help",
		"toggle_sidebar":          "sidebar",
		"switch_theme":            "themes",
		"select_notifications":    "notifications",
		"toggle_transparent":      "background",
		"toggle_mouse":            "mouse",
		"switch_model":            "models",
		"open_external_editor":    "editor",
		"toggle_yolo":             "yolo",
		"toggle_sysadmin":         "sysadmin",
		"toggle_pills":            "queue",
		"init":                    "init",
		"worktrees":               "worktrees",
		"toggle_mcps":             "mcps",
		"toggle_skills":           "skills",
		"channels":                "channels",
		"select_reasoning_effort": "",
		"toggle_thinking":         "",
	}

	for id, name := range want {
		require.Equal(t, name, names[id], "command %s slash name", id)
	}
}

// TestCatalogAliasesResolve verifies every declared alias resolves, lookups
// are case-insensitive, and palette aliases stay their own field.
func TestCatalogAliasesResolve(t *testing.T) {
	t.Parallel()

	cmdList := BuildCatalog(catalogFixture(), nil, nil)
	for _, alias := range []string{"clear", "resume", "continue", "summarize", "quit", "q", "worktree"} {
		cmd, ok := LookupSlash(cmdList, alias)
		require.True(t, ok, "alias %s must resolve", alias)
		require.NotEmpty(t, cmd.Slash.Name)
	}
	cmd, ok := LookupSlash(cmdList, "COMPACT")
	require.True(t, ok)
	require.Equal(t, "summarize", cmd.ID, "lookups are case-insensitive")

	_, ok = LookupSlash(cmdList, "")
	require.False(t, ok, "an empty name never resolves")

	// Palette aliases are independent of the slash aliases: summarize keeps
	// its palette alias set.
	for _, cmd := range cmdList {
		if cmd.ID == "summarize" {
			require.Equal(t, []string{"compact", "summarize"}, cmd.Aliases)
			require.Equal(t, []string{"summarize"}, cmd.Slash.Aliases)
		}
		if cmd.ID == "quit" {
			require.Equal(t, []string{"exit"}, cmd.Aliases)
			require.Equal(t, []string{"quit", "q"}, cmd.Slash.Aliases)
		}
	}
}

// TestCatalogEnablement verifies the conditions that add or remove commands,
// which must hold identically in the palette and slash completion.
func TestCatalogEnablement(t *testing.T) {

	base := func() SystemCommandParams { return catalogFixture() }

	// No session: session-scoped commands vanish.
	params := base()
	params.HasSession = false
	params.SessionID = ""
	names := slashNameByID(BuildCatalog(params, nil, nil))
	require.Empty(t, names["summarize"], "compact needs a session")
	require.Empty(t, names["file_picker"], "the file picker needs a session")

	// Narrow terminal: the sidebar toggle is gone.
	params = base()
	params.WindowWidth = 119
	_, ok := LookupSlash(BuildCatalog(params, nil, nil), "sidebar")
	require.False(t, ok)

	params = base()
	params.WindowWidth = 120
	_, ok = LookupSlash(BuildCatalog(params, nil, nil), "sidebar")
	require.True(t, ok)

	// No queue: the queue toggle is gone.
	params = base()
	params.HasQueue = false
	names = slashNameByID(BuildCatalog(params, nil, nil))
	require.Empty(t, names["toggle_pills"])

	// No MCP and no skills path: those project rows are gone.
	params = base()
	params.Config = &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
	names = slashNameByID(BuildCatalog(params, nil, nil))
	require.Empty(t, names["toggle_mcps"])
	require.Empty(t, names["toggle_skills"])

	// No $EDITOR: the editor row is gone.
	t.Setenv("EDITOR", "")
	names = slashNameByID(BuildCatalog(base(), nil, nil))
	require.Empty(t, names["open_external_editor"])
}

// TestCatalogLookupOrder proves the first match in catalog order wins when two
// entries share a slash name.
func TestCatalogLookupOrder(t *testing.T) {
	t.Parallel()

	cmdList := []Command{
		{ID: "first", Title: "First", Slash: &Slash{Name: "dup"}},
		{ID: "second", Title: "Second", Slash: &Slash{Name: "dup"}},
		{ID: "hidden", Title: "Palette only"},
	}
	cmd, ok := LookupSlash(cmdList, "dup")
	require.True(t, ok)
	require.Equal(t, "first", cmd.ID, "earlier catalog entries win collisions")

	_, ok = LookupSlash(cmdList, "anything")
	require.False(t, ok)
	_, ok = LookupSlash(cmdList, "hidden")
	require.False(t, ok, "a command without a slash identity is not reachable by slash")
}

// TestCatalogItemFieldsPreserved verifies the catalog still carries every
// field the palette row needs, so the palette refactor cannot drift.
func TestCatalogItemFieldsPreserved(t *testing.T) {
	t.Parallel()

	cmdList := BuildCatalog(catalogFixture(), nil, nil)
	byID := make(map[string]Command, len(cmdList))
	for _, cmd := range cmdList {
		byID[cmd.ID] = cmd
	}

	info := map[string]struct {
		group    string
		shortcut string
		value    string
		warn     bool
		drill    bool
		aliases  []string
	}{
		"new_session":          {group: commandGroupSession, shortcut: "ctrl+n", aliases: []string{"clear"}},
		"toggle_sidebar":       {group: commandGroupView, shortcut: "ctrl+b"},
		"switch_model":         {group: commandGroupAgent, shortcut: "ctrl+l"},
		"switch_theme":         {group: commandGroupView, drill: true},
		"worktrees":            {group: commandGroupProject, drill: true, aliases: []string{"worktree"}},
		"toggle_transparent":   {group: commandGroupView, value: "on"},
		"toggle_mouse":         {group: commandGroupView, value: "on"},
		"toggle_yolo":          {group: commandGroupAgent, value: "off"},
		"init":                 {group: commandGroupProject},
		"select_notifications": {group: commandGroupView, drill: true},
	}

	for id, want := range info {
		cmd, ok := byID[id]
		require.True(t, ok, "%s must be in the catalog", id)
		require.Equal(t, want.group, cmd.Group, "%s group", id)
		require.Equal(t, want.shortcut, cmd.Shortcut, "%s shortcut", id)
		require.Equal(t, want.value, cmd.Value, "%s value", id)
		require.Equal(t, want.warn, cmd.ValueWarn, "%s warn", id)
		require.Equal(t, want.drill, cmd.Drill, "%s drill", id)
		require.Equal(t, want.aliases, cmd.Aliases, "%s aliases", id)
	}

	// Permissive modes flip the warning flag when they are on.
	params := catalogFixture()
	params.PermMode = permission.PermissionModeYolo
	for _, cmd := range BuildCatalog(params, nil, nil) {
		if cmd.ID == "toggle_yolo" {
			require.Equal(t, "on", cmd.Value)
			require.True(t, cmd.ValueWarn, "yolo on must render in the warning color")
		}
		if cmd.ID == "toggle_sysadmin" {
			require.Equal(t, "off", cmd.Value)
			require.False(t, cmd.ValueWarn)
		}
	}
}

// TestCatalogCustomAndMCPEntries pins the dynamic mappings to what the
// palette builds today, and confirms they stay palette-only in this phase.
func TestCatalogCustomAndMCPEntries(t *testing.T) {
	t.Parallel()

	custom := []commands.CustomCommand{
		{ID: "user:deploy", Name: "user:deploy", Content: "deploy"},
		{
			ID:   "user:plan",
			Name: "user:plan",
			Skill: &skills.Skill{
				Name:          "plan",
				Description:   "Plan the work",
				SkillFilePath: "/skills/plan/SKILL.md",
			},
		},
	}
	mcp := []commands.MCPPrompt{{
		ID:          "github:review",
		Title:       "Review",
		Description: "Review a change",
		PromptID:    "review",
		ClientID:    "github",
	}}

	cmdList := BuildCatalog(catalogFixture(), custom, mcp)
	byID := make(map[string]Command, len(cmdList))
	for _, cmd := range cmdList {
		byID[cmd.ID] = cmd
	}

	customCmd, ok := byID["custom_user:deploy"]
	require.True(t, ok)
	require.Equal(t, "user:deploy", customCmd.Title)
	require.Equal(t, UserCommands, customCmd.Source)
	require.Empty(t, customCmd.Description)
	require.Nil(t, customCmd.Slash, "custom commands are palette-only in Phase 1")
	require.Equal(t, ActionRunCustomCommand{Content: "deploy"}, customCmd.Action)

	skillCmd, ok := byID["custom_user:plan"]
	require.True(t, ok)
	require.Equal(t, "Plan the work", skillCmd.Description)
	require.Equal(t, ActionAttachSkill{ID: "/skills/plan/SKILL.md", Name: "plan"}, skillCmd.Action)

	mcpCmd, ok := byID["mcp_github:review"]
	require.True(t, ok)
	require.Equal(t, "review", mcpCmd.Title)
	require.Empty(t, mcpCmd.Description)
	require.Equal(t, MCPPrompts, mcpCmd.Source)
	require.Nil(t, mcpCmd.Slash)
	wantMCP := ActionRunMCPPrompt{
		Title:       "Review",
		Description: "Review a change",
		PromptID:    "review",
		ClientID:    "github",
	}
	require.Equal(t, wantMCP, mcpCmd.Action)

	// Ordering: system commands first, then custom, then MCP.
	systemIdx, customIdx, mcpIdx := -1, -1, -1
	for i, cmd := range cmdList {
		switch cmd.ID {
		case "toggle_help":
			systemIdx = i
		case "custom_user:deploy":
			customIdx = i
		case "mcp_github:review":
			mcpIdx = i
		}
	}
	require.Less(t, systemIdx, customIdx)
	require.Less(t, customIdx, mcpIdx)
}

// TestCatalogDockerMCPIsUnambiguous verifies exactly one docker-MCP command is
// present in a given state, so its slash name cannot resolve two ways.
func TestCatalogDockerMCPIsUnambiguous(t *testing.T) {
	t.Parallel()

	params := catalogFixture()
	available := true
	params.DockerMCPAvailable = &available

	// Enabled: only the disabling half is present.
	params.Config.MCP = config.MCPs{"docker": config.MCPConfig{}}
	disableCmd, ok := CommandByID(BuildCatalog(params, nil, nil), "disable_docker_mcp")
	require.True(t, ok)
	require.Equal(t, "docker-mcp", disableCmd.Slash.Name, "the whole row answers /docker-mcp")
	_, ok = LookupSlash(BuildCatalog(params, nil, nil), "docker-mcp")
	require.True(t, ok)

	found := 0
	for _, cmd := range BuildCatalog(params, nil, nil) {
		if cmd.Slash != nil && cmd.Slash.Name == "docker-mcp" {
			found++
		}
	}
	require.Equal(t, 1, found, "only one docker-MCP row may claim the slash name")

	// Disabled but available: only the enabling half is present.
	params.Config = &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}
	params.Config.MCP = config.MCPs{"github": config.MCPConfig{}}
	found = 0
	for _, cmd := range BuildCatalog(params, nil, nil) {
		if cmd.Slash != nil && cmd.Slash.Name == "docker-mcp" {
			found++
		}
	}
	require.Equal(t, 1, found)

	// Neither enabled nor known available: no row at all.
	params.DockerMCPAvailable = nil
	_, ok = CommandByID(BuildCatalog(params, nil, nil), "enable_docker_mcp")
	require.False(t, ok)
	_, ok = CommandByID(BuildCatalog(params, nil, nil), "disable_docker_mcp")
	require.False(t, ok)
}

// visionFixture builds params whose coder model can see images, so the file
// picker exists and claims its slash name.
func visionFixture() SystemCommandParams {
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("anthropic", config.ProviderConfig{
		ID: "anthropic",
		Models: []catwalk.Model{{
			ID:           "claude-vision",
			Capabilities: catwalk.Capabilities{Vision: true},
		}},
	})
	params := catalogFixture()
	params.Config = &config.Config{
		Providers: providers,
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: "anthropic", Model: "claude-vision"},
		},
		Agents: map[string]config.Agent{
			config.AgentCoder: {ID: config.AgentCoder, Model: config.SelectedModelTypeLarge},
		},
		Options: &config.Options{TUI: &config.TUIOptions{}},
	}
	return params
}

// TestCatalogVisionModelEnablesFilePicker verifies the file picker only exists
// for vision models and still maps to /files.
func TestCatalogVisionModelEnablesFilePicker(t *testing.T) {
	t.Parallel()

	_, ok := LookupSlash(BuildCatalog(catalogFixture(), nil, nil), "files")
	require.False(t, ok, "no vision model means no file picker")

	cmd, ok := LookupSlash(BuildCatalog(visionFixture(), nil, nil), "files")
	require.True(t, ok)
	require.Equal(t, "file_picker", cmd.ID)
	require.Equal(t, "ctrl+f", cmd.Shortcut)
}
