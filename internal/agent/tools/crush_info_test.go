package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

func TestCrushInfo_MinimalConfig(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.NotContains(t, output, "[providers]")
	require.NotContains(t, output, "[lsp]")
	require.NotContains(t, output, "[mcp]")
	require.NotContains(t, output, "[permissions]")
	require.NotContains(t, output, "[tools]")
}

func TestCrushInfo_ConfigFiles(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(
		&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()},
		"/home/user/.config/crush/crush.json",
		"/project/.crush/crush.json",
	)
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[config_files]")
	require.Contains(t, output, "/home/user/.config/crush/crush.json")
	require.Contains(t, output, "/project/.crush/crush.json")
}

func TestCrushInfo_Models(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Model: "claude-sonnet-4-20250514", Provider: "anthropic"},
			config.SelectedModelTypeSmall: {Model: "claude-haiku-3-20250307", Provider: "anthropic"},
		},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[model]")
	require.Contains(t, output, "large = claude-sonnet-4-20250514 (anthropic)")
	require.Contains(t, output, "small = claude-haiku-3-20250307 (anthropic)")
}

func TestCrushInfo_ModelsRunOverride(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Model: "claude-sonnet-4-20250514", Provider: "anthropic"},
			config.SelectedModelTypeSmall: {Model: "claude-haiku-3-20250307", Provider: "anthropic"},
		},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	ctx := context.WithValue(t.Context(), RunModelContextKey, config.SelectedModel{Model: "gpt-6.2-sol", Provider: "openai"})
	output := buildCrushInfo(ctx, cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "large = gpt-6.2-sol (openai)")
	require.NotContains(t, output, "large = claude-sonnet-4-20250514")
	require.Contains(t, output, "small = claude-haiku-3-20250307 (anthropic)")
}

func TestCrushInfo_RunModelWithoutConfig(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()})
	ctx := context.WithValue(t.Context(), RunModelContextKey, config.SelectedModel{Model: "gpt-6.2-sol", Provider: "openai"})
	output := buildCrushInfo(ctx, cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[model]")
	require.Contains(t, output, "large = gpt-6.2-sol (openai)")
}

func TestCrushInfo_ModelsShapes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		models   map[config.SelectedModelType]config.SelectedModel
		run      config.SelectedModel
		contains []string
		absent   []string
	}{
		{
			name: "configured empty large slot still prints",
			models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {Provider: "p"},
			},
			contains: []string{"large =  (p)"},
		},
		{
			name: "run model overrides the configured large",
			models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeLarge: {Model: "cfg-model", Provider: "p"},
				config.SelectedModelTypeSmall: {Model: "cfg-small", Provider: "p"},
			},
			run:      config.SelectedModel{Model: "run-model", Provider: "r"},
			contains: []string{"large = run-model (r)", "small = cfg-small (p)"},
			absent:   []string{"large = cfg-model"},
		},
		{
			name: "small alone prints no large line",
			models: map[config.SelectedModelType]config.SelectedModel{
				config.SelectedModelTypeSmall: {Model: "s", Provider: "p"},
			},
			contains: []string{"small = s (p)"},
			absent:   []string{"large"},
		},
		{
			name:     "nothing configured and no run model prints no section",
			models:   map[config.SelectedModelType]config.SelectedModel{},
			contains: nil,
			absent:   []string{"[model]"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.NewTestStore(&config.Config{
				Models:    tt.models,
				Providers: csync.NewMap[string, config.ProviderConfig](),
			})
			ctx := context.WithValue(t.Context(), RunModelContextKey, tt.run)
			output := buildCrushInfo(ctx, cfg, nil, nil, nil, nil, nil)
			for _, want := range tt.contains {
				require.Contains(t, output, want)
			}
			for _, notWant := range tt.absent {
				require.NotContains(t, output, notWant)
			}
		})
	}
}

func TestCrushInfo_Providers(t *testing.T) {
	t.Parallel()

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("openai", config.ProviderConfig{Models: make([]catwalk.Model, 8)})
	providers.Set("anthropic", config.ProviderConfig{Models: make([]catwalk.Model, 12)})

	cfg := config.NewTestStore(&config.Config{Providers: providers})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[providers]")
	anthropicIdx := strings.Index(output, "anthropic = enabled")
	openaiIdx := strings.Index(output, "openai = enabled")
	require.Greater(t, anthropicIdx, -1)
	require.Greater(t, openaiIdx, -1)
	require.Less(t, anthropicIdx, openaiIdx, "anthropic should appear before openai")
	require.Contains(t, output, "anthropic = enabled (12 models)")
	require.Contains(t, output, "openai = enabled (8 models)")
}

func TestCrushInfo_DisabledProvidersOmitted(t *testing.T) {
	t.Parallel()

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("openai", config.ProviderConfig{Disable: true, Models: make([]catwalk.Model, 8)})
	providers.Set("anthropic", config.ProviderConfig{Models: make([]catwalk.Model, 12)})

	cfg := config.NewTestStore(&config.Config{Providers: providers})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "anthropic = enabled")
	require.NotContains(t, output, "openai")
}

func TestCrushInfo_LSPStates(t *testing.T) {
	t.Parallel()

	mgr := lsp.NewManager(config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}))
	readyClient := &lsp.Client{}
	readyClient.SetServerState(lsp.StateReady)
	mgr.Clients().Set("gopls", readyClient)

	errorClient := &lsp.Client{}
	errorClient.SetServerState(lsp.StateError)
	mgr.Clients().Set("pyright", errorClient)

	cfg := config.NewTestStore(&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()})
	output := buildCrushInfo(t.Context(), cfg, nil, mgr, nil, nil, nil)
	require.Contains(t, output, "[lsp]")
	require.Contains(t, output, "gopls = ready")
	require.Contains(t, output, "pyright = error")
	goplsIdx := strings.Index(output, "gopls = ready")
	pyrightIdx := strings.Index(output, "pyright = error")
	require.Less(t, goplsIdx, pyrightIdx, "gopls should appear before pyright")
}

func TestCrushInfo_MCPStates(t *testing.T) {
	t.Parallel()

	connectedAt := time.Date(2025, 1, 15, 15, 4, 5, 0, time.UTC)
	states := map[string]mcp.ClientInfo{
		"github": {
			Name:        "github",
			State:       mcp.StateConnected,
			Counts:      mcp.Counts{Tools: 42, Resources: 7},
			ConnectedAt: connectedAt,
		},
		"filesystem": {
			Name:  "filesystem",
			State: mcp.StateError,
			Error: errors.New("connection refused"),
		},
	}

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})

	var b strings.Builder
	writeMCP(&b, states, cfg)
	output := b.String()
	require.Contains(t, output, "[mcp]")
	require.Contains(t, output, "filesystem = error: connection refused")
	require.Contains(t, output, "github = connected (42 tools, 7 resources) since 15:04:05")
	filesystemIdx := strings.Index(output, "filesystem")
	githubIdx := strings.Index(output, "github")
	require.Less(t, filesystemIdx, githubIdx, "filesystem should appear before github")
}

func TestCrushInfo_YoloMode(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers:   csync.NewMap[string, config.ProviderConfig](),
		Permissions: &config.Permissions{},
	})
	cfg.UpdateOverrides(func(o *config.RuntimeOverrides) { o.PermissionMode = permission.PermissionModeYolo })

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[permissions]")
	require.Contains(t, output, "mode = yolo")
}

func TestCrushInfo_SysadminMode(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers:   csync.NewMap[string, config.ProviderConfig](),
		Permissions: &config.Permissions{},
	})
	cfg.UpdateOverrides(func(o *config.RuntimeOverrides) { o.PermissionMode = permission.PermissionModeSysadmin })

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[permissions]")
	require.Contains(t, output, "mode = sysadmin")
}

func TestCrushInfo_AllowedTools(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers:   csync.NewMap[string, config.ProviderConfig](),
		Permissions: &config.Permissions{AllowedTools: []string{"edit:write", "bash"}},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[permissions]")
	require.Contains(t, output, "allowed_tools = bash, edit:write")
}

func TestCrushInfo_DisabledTools(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DisabledTools: []string{"sourcegraph", "agentic_fetch"}},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[tools]")
	require.Contains(t, output, "disabled = agentic_fetch, sourcegraph")
}

func TestCrushInfo_Options(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options: &config.Options{
			DataDirectory:        "/Users/user/project/.crush",
			Debug:                true,
			DisableAutoSummarize: true,
		},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[options]")
	require.Contains(t, output, "auto_lsp = true")
	require.Contains(t, output, "auto_summarize = false")
	require.Contains(t, output, "compaction_prune_tool_results = true")
	require.Contains(t, output, "observe_memory = false")
	require.Contains(t, output, "compaction_tail = 15% of the context window")
	require.Contains(t, output, "data_directory = /Users/user/project/.crush")
	require.Contains(t, output, "debug = true")
}

func TestCrushInfo_TUIOptions(t *testing.T) {
	t.Parallel()

	transparent := true
	depth, items := 3, 42
	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options: &config.Options{
			TUI: &config.TUIOptions{
				CompactMode: true,
				DiffMode:    config.DiffModeSplit,
				Scrollbar:   config.ScrollbarNever,
				ExitBanner:  config.ExitBannerCompact,
				Transparent: &transparent,
				Completions: config.Completions{MaxDepth: &depth, MaxItems: &items},
			},
		},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "compact_mode = true")
	require.Contains(t, output, "diff_mode = split")
	require.Contains(t, output, "scrollbar = never")
	require.Contains(t, output, "exit_banner = compact")
	require.Contains(t, output, "transparent = true")
	require.Contains(t, output, "completions_max_depth = 3")
	require.Contains(t, output, "completions_max_items = 42")
}

func TestCrushInfo_TUIOptionsUnpinnedCompletionsOmitted(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{TUI: &config.TUIOptions{}},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "transparent = false")
	require.NotContains(t, output, "completions_max_depth")
	require.NotContains(t, output, "completions_max_items")
}

func TestCrushInfo_AutoSummarizeInversion(t *testing.T) {
	t.Parallel()

	cfgFalse := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DisableAutoSummarize: true},
	})
	outputFalse := buildCrushInfo(t.Context(), cfgFalse, nil, nil, nil, nil, nil)
	require.Contains(t, outputFalse, "auto_summarize = false")

	cfgTrue := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DisableAutoSummarize: false},
	})
	outputTrue := buildCrushInfo(t.Context(), cfgTrue, nil, nil, nil, nil, nil)
	require.Contains(t, outputTrue, "auto_summarize = true")
	require.NotContains(t, outputTrue, "auto_summarize_threshold")

	threshold := 90
	cfgThreshold := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{AutoSummarizeThreshold: &threshold},
	})
	require.Contains(t, buildCrushInfo(t.Context(), cfgThreshold, nil, nil, nil, nil, nil), "auto_summarize_threshold = 90%")
}

func TestCrushInfo_NoSecrets(t *testing.T) {
	t.Parallel()

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("openai", config.ProviderConfig{
		APIKey: "sk-super-secret-key-12345",
		Models: make([]catwalk.Model, 8),
	})

	cfg := config.NewTestStore(&config.Config{Providers: providers})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.NotContains(t, output, "sk-super-secret-key-12345")
	require.NotContains(t, output, "secret")
	require.Contains(t, output, "openai = enabled (8 models)")
}

func TestCrushInfo_DeterministicOrdering(t *testing.T) {
	t.Parallel()

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("zebra", config.ProviderConfig{Models: make([]catwalk.Model, 1)})
	providers.Set("alpha", config.ProviderConfig{Models: make([]catwalk.Model, 2)})
	providers.Set("middle", config.ProviderConfig{Models: make([]catwalk.Model, 3)})

	states := map[string]mcp.ClientInfo{
		"z-mcp": {Name: "z-mcp", State: mcp.StateConnected, Counts: mcp.Counts{Tools: 1}},
		"a-mcp": {Name: "a-mcp", State: mcp.StateConnected, Counts: mcp.Counts{Tools: 2}},
	}

	cfg := config.NewTestStore(&config.Config{
		Providers: providers,
		Options:   &config.Options{DisabledTools: []string{"z-tool", "a-tool"}},
		Permissions: &config.Permissions{
			AllowedTools: []string{"z-perm", "a-perm"},
		},
	})

	// Test MCP ordering via writeMCP directly.
	var mcpBuf strings.Builder
	writeMCP(&mcpBuf, states, cfg)
	mcpOutput := mcpBuf.String()
	aMcpIdx := strings.Index(mcpOutput, "a-mcp = connected")
	zMcpIdx := strings.Index(mcpOutput, "z-mcp = connected")
	require.Less(t, aMcpIdx, zMcpIdx)

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)

	alphaIdx := strings.Index(output, "alpha = enabled")
	middleIdx := strings.Index(output, "middle = enabled")
	zebraIdx := strings.Index(output, "zebra = enabled")
	require.Less(t, alphaIdx, middleIdx)
	require.Less(t, middleIdx, zebraIdx)

	require.Contains(t, output, "disabled = a-tool, z-tool")
	require.Contains(t, output, "allowed_tools = a-perm, z-perm")
}

func TestCrushInfo_EmptySectionsOmitted(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers:   csync.NewMap[string, config.ProviderConfig](),
		Permissions: &config.Permissions{},
		Options:     &config.Options{},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.NotContains(t, output, "[permissions]")
	require.NotContains(t, output, "[tools]")
	require.NotContains(t, output, "[lsp]")
	require.NotContains(t, output, "[mcp]")
	require.NotContains(t, output, "[skills]")
}

func TestCrushInfo_ConfigStaleness_Clean(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{}`), 0o600))

	store := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}, configPath)

	// Capture snapshot (normally done in Load)
	store.CaptureStalenessSnapshot([]string{configPath})

	output := buildCrushInfo(t.Context(), store, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[config]")
	require.Contains(t, output, "dirty = false")
	require.NotContains(t, output, "changed_paths")
	require.NotContains(t, output, "missing_paths")
}

func TestCrushInfo_ConfigStaleness_Dirty(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"debug": false}`), 0o600))

	store := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}, configPath)

	// Capture initial snapshot
	store.CaptureStalenessSnapshot([]string{configPath})

	// Modify file to trigger dirty state
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, os.WriteFile(configPath, []byte(`{"debug": true}`), 0o600))

	output := buildCrushInfo(t.Context(), store, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[config]")
	require.Contains(t, output, "dirty = true")
	require.Contains(t, output, "changed_paths")
	require.Contains(t, output, configPath)
}

func TestCrushInfo_ConfigStaleness_MissingPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "crush.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{}`), 0o600))

	store := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}, configPath)

	// Capture initial snapshot
	store.CaptureStalenessSnapshot([]string{configPath})

	// Delete file to trigger missing state
	require.NoError(t, os.Remove(configPath))

	output := buildCrushInfo(t.Context(), store, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[config]")
	require.Contains(t, output, "dirty = true")
	require.Contains(t, output, "missing_paths")
	require.Contains(t, output, configPath)
}

func TestCrushInfo_Skills_NoSkills(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.NotContains(t, output, "[skills]")
}

func TestCrushInfo_Skills_MixedLoadedUnloaded(t *testing.T) {
	t.Parallel()

	allSkills := []*skills.Skill{
		{Name: "go-doc", Builtin: false},
		{Name: "bash", Builtin: false},
		{Name: "crush-config", Builtin: true},
	}
	activeSkills := allSkills

	tracker := skills.NewTracker(activeSkills)
	tracker.MarkLoaded("bash")
	tracker.MarkLoaded("crush-config")

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, allSkills, activeSkills, tracker)
	require.Contains(t, output, "[skills]")
	require.Contains(t, output, "bash = user, loaded")
	require.Contains(t, output, "crush-config = builtin, loaded")
	require.Contains(t, output, "go-doc = user, unloaded")
}

func TestCrushInfo_Skills_DisabledSkills(t *testing.T) {
	t.Parallel()

	allSkills := []*skills.Skill{
		{Name: "bash", Builtin: false},
		{Name: "crush-config", Builtin: true},
		{Name: "image-convert", Builtin: false},
	}
	activeSkills := []*skills.Skill{
		{Name: "bash", Builtin: false},
		{Name: "crush-config", Builtin: true},
	}

	tracker := skills.NewTracker(activeSkills)

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DisabledSkills: []string{"image-convert"}},
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, allSkills, activeSkills, tracker)
	require.Contains(t, output, "[skills]")
	require.Contains(t, output, "bash = user, unloaded")
	require.Contains(t, output, "crush-config = builtin, unloaded")
	require.Contains(t, output, "image-convert = user, disabled")
}

func TestCrushInfo_Skills_RepoEnabledNotListedDisabled(t *testing.T) {
	t.Parallel()

	// A config-disabled skill the repository enabled back: the manager
	// returns it as active, so crush_info must not also list it as
	// disabled.
	allSkills := []*skills.Skill{
		{Name: "bash", Builtin: false},
		{Name: "toggle-me", Builtin: false},
	}
	activeSkills := []*skills.Skill{
		{Name: "bash", Builtin: false},
		{Name: "toggle-me", Builtin: false},
	}

	tracker := skills.NewTracker(activeSkills)

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DisabledSkills: []string{"toggle-me"}},
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, allSkills, activeSkills, tracker)
	require.Contains(t, output, "toggle-me = user, unloaded")
	require.NotContains(t, output, "disabled")
}

func TestCrushInfo_Skills_Ordering(t *testing.T) {
	t.Parallel()

	allSkills := []*skills.Skill{
		{Name: "z-skill", Builtin: false},
		{Name: "a-skill", Builtin: true},
		{Name: "m-skill", Builtin: false},
	}
	activeSkills := allSkills
	tracker := skills.NewTracker(activeSkills)

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, allSkills, activeSkills, tracker)

	aIdx := strings.Index(output, "a-skill")
	mIdx := strings.Index(output, "m-skill")
	zIdx := strings.Index(output, "z-skill")
	require.Less(t, aIdx, mIdx)
	require.Less(t, mIdx, zIdx)
}

func TestCrushInfo_Skills_BuiltinOrigin(t *testing.T) {
	t.Parallel()

	allSkills := []*skills.Skill{
		{Name: "crush-config", Builtin: true},
		{Name: "my-skill", Builtin: false},
	}
	activeSkills := allSkills
	tracker := skills.NewTracker(activeSkills)

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})
	output := buildCrushInfo(t.Context(), cfg, nil, nil, allSkills, activeSkills, tracker)
	require.Contains(t, output, "crush-config = builtin, unloaded")
	require.Contains(t, output, "my-skill = user, unloaded")
}

func TestCrushInfo_Hooks(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Hooks: map[string][]config.HookConfig{
			"PreToolUse": {
				{Command: "check-privates.sh", Matcher: "edit|write"},
				{Command: "audit.sh"},
			},
		},
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.Contains(t, output, "[hooks]")
	require.Contains(t, output, "PreToolUse (matcher: edit|write) = check-privates.sh")
	require.Contains(t, output, "PreToolUse = audit.sh")
}

func TestCrushInfo_Hooks_NoHooks(t *testing.T) {
	t.Parallel()

	cfg := config.NewTestStore(&config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
	})

	output := buildCrushInfo(t.Context(), cfg, nil, nil, nil, nil, nil)
	require.NotContains(t, output, "[hooks]")
}

// TestCrushInfoReturnsLogsOnRequest verifies crush_info appends recent log
// entries only when asked, now that it replaces the crush_logs tool.
func TestCrushInfoReturnsLogsOnRequest(t *testing.T) {
	t.Parallel()
	logFile := createTestLogFile(t, []map[string]any{
		makeLogEntry("ERROR", "Provider request failed", "agent.go", 7, nil),
	})
	cfg := config.NewTestStore(&config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()})
	tool := NewCrushInfoTool(cfg, CrushInfoSources{LogFile: logFile, ModelCatalog: func() string { return "- `hyper`: glm-5.3" }})

	resp := runToolForTest(t, tool, CrushInfoToolName, CrushInfoParams{})
	require.NotContains(t, resp.Content, "[logs]")
	require.NotContains(t, resp.Content, "[available models]")

	resp = runToolForTest(t, tool, CrushInfoToolName, CrushInfoParams{Models: true})
	require.Contains(t, resp.Content, "[available models]\n- `hyper`: glm-5.3")

	noSubagents := NewCrushInfoTool(cfg, CrushInfoSources{})
	resp = runToolForTest(t, noSubagents, CrushInfoToolName, CrushInfoParams{Models: true})
	require.Contains(t, resp.Content, "subagents are not available")

	resp = runToolForTest(t, tool, CrushInfoToolName, CrushInfoParams{Logs: 5})
	require.Contains(t, resp.Content, "[logs]")
	require.Contains(t, resp.Content, "Provider request failed")
}
