package shellconfig

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOption_Bool(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug true
option progress false`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["progress"])
}

func TestOption_BoolCaseInsensitive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug TRUE
option progress False
option metrics YES`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["progress"])
	require.Equal(t, false, opts["disable_metrics"])
}

func TestOption_String(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option data-directory .crush
option notifications osc`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, ".crush", opts["data_directory"])
	require.Equal(t, "osc", opts["notifications"])
}

func TestOption_List(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option context-path .cursorrules
option context-path CRUSH.md`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	paths := opts["context_paths"].([]any)
	require.Len(t, paths, 2)
	require.Equal(t, ".cursorrules", paths[0])
	require.Equal(t, "CRUSH.md", paths[1])
}

// TestOption_EnableTool verifies that enable-tool appends to enabled_tools.
func TestOption_EnableTool(t *testing.T) {
	t.Parallel()

	script := `option enable-tool lsp_rename
option enable-tool lsp_symbols`
	jsonBytes, err := LoadShellConfig(t.Context(), filepath.Join(t.TempDir(), "crushrc"), []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	tools := result["options"].(map[string]any)["enabled_tools"].([]any)
	require.Equal(t, []any{"lsp_rename", "lsp_symbols"}, tools)
}

func TestOption_Reset(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option skill-path ./a
option skill-path ./b
option reset skill-path`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Empty(t, opts["skills_paths"].([]any))
}

func TestOption_ResetThenReadd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option skill-path ./inherited-a
option skill-path ./inherited-b
option reset skill-path
option skill-path ./mine`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	paths := opts["skills_paths"].([]any)
	require.Len(t, paths, 1)
	require.Equal(t, "./mine", paths[0])
}

func TestOption_ResetUnknownKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option reset bogus-key`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_ResetNonListKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option reset debug`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not one")
}

func TestOption_UIUnknownKey(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`option ui bogus true`), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_UIExitBanner(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui exit-banner compact`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, "compact", ui["exit_banner"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option ui exit-banner bogus`), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects default, compact, or none")
}

func TestOption_UINerdFonts(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui nerd-fonts true`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, true, ui["nerd_fonts"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option ui nerd-fonts auto`), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "nerd-fonts expects true/false")
}

func TestOption_UIImages(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui images false`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, false, ui["images"])
}

func TestOption_UIKeyGlyphs(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`option ui key-glyphs false`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	ui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, false, ui["key_glyphs"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option ui key-glyphs auto`), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "key-glyphs expects true/false")
}

func TestOption_Experimental(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option experimental client-server true
option experimental server-ready-timeout 30
option experimental server-idle-timeout 0
option experimental server-detach-grace 5
`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	exp := result["options"].(map[string]any)["experimental"].(map[string]any)
	require.Equal(t, true, exp["client_server"])
	require.EqualValues(t, 30, exp["server_ready_timeout"])
	require.EqualValues(t, 0, exp["server_idle_timeout"])
	require.EqualValues(t, 5, exp["server_detach_grace"])

	_, err = LoadShellConfig(t.Context(), path, []byte(`option experimental server-idle-timeout -1`), nil)
	require.Error(t, err)
	_, err = LoadShellConfig(t.Context(), path, []byte(`option experimental bogus 1`), nil)
	require.Error(t, err)
}

func TestOption_Compaction(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option compaction tail-tokens 40000
option compaction prune-tool-results false
option compaction observe-memory true
`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	compaction := result["options"].(map[string]any)["compaction"].(map[string]any)
	require.EqualValues(t, 40000, compaction["tail_tokens"])
	require.Equal(t, false, compaction["prune_tool_results"])
	require.Equal(t, true, compaction["observe_memory"])

	for script, want := range map[string]string{
		"option compaction tail-tokens -1":           "expects a non-negative number of tokens",
		"option compaction tail-tokens lots":         "expects a non-negative number of tokens",
		"option compaction prune-tool-results maybe": "prune-tool-results expects true/false",
		"option compaction observe-memory":           "usage: option compaction",
		"option compaction bogus 1":                  `unknown key "bogus"`,
	} {
		_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
		require.ErrorContains(t, err, want, script)
	}
}

func TestOption_UITimestamps(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"12h", "24h", "off"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "crushrc")
			data, err := LoadShellConfig(t.Context(), path, []byte("option ui timestamps "+value), nil)
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, json.Unmarshal(data, &result))
			ui := result["options"].(map[string]any)["tui"].(map[string]any)
			require.Equal(t, value, ui["timestamps"])
		})
	}
	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte("option ui timestamps auto"), nil)
	require.ErrorContains(t, err, "expects 12h, 24h, or off")
}

func TestOption_BoolShorthand(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option debug
option metrics`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["debug"])
	require.Equal(t, false, opts["disable_metrics"])
}

func TestOption_InvertedBool(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option metrics false`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, true, opts["disable_metrics"])
}

func TestOption_UnknownKey(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option bogus-key value`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestOption_RequestTimeout(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option request-timeout 300
option request-timeout 0`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(0), opts["request_timeout"])
}

func TestOption_MaxBackgroundJobs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option max-background-jobs 200`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(200), opts["max_background_jobs"])
}

func TestOption_MaxSubagentSteps(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option max-subagent-steps 300`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	opts := result["options"].(map[string]any)
	require.Equal(t, float64(300), opts["max_subagent_steps"])
}

func TestOption_RequestTimeoutInvalid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option request-timeout soon`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects a number")
}

func TestOption_Prompt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option prompt coder /etc/crush/coder.md.tpl
option prompt summary /etc/crush/summary.md`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	prompts := result["options"].(map[string]any)["prompts"].(map[string]any)
	require.Equal(t, "/etc/crush/coder.md.tpl", prompts["coder"])
	require.Equal(t, "/etc/crush/summary.md", prompts["summary"])
}

// The config is a shell script, so bash expands ~ before the builtin runs.
func TestOption_PromptExpandsTilde(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `HOME=/home/someone
option prompt coder ~/coder.md.tpl`
	path := filepath.Join(dir, "crushrc")

	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	prompts := result["options"].(map[string]any)["prompts"].(map[string]any)
	require.Equal(t, "/home/someone/coder.md.tpl", prompts["coder"])
}

func TestOption_PromptMissingPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	script := `option prompt coder`
	path := filepath.Join(dir, "crushrc")

	_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "usage: option prompt")
}

func TestOption_Tracing(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`
option tracing endpoint https://collector.example/v1/traces
option tracing protocol json
option tracing service-name my-agent
option tracing header 'Authorization=Bearer a token'
option tracing header X-Scope=crush
option tracing capture-content false
`), nil)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))

	tracing := result["options"].(map[string]any)["tracing"].(map[string]any)
	require.Equal(t, "https://collector.example/v1/traces", tracing["endpoint"])
	require.Equal(t, "json", tracing["protocol"])
	require.Equal(t, "my-agent", tracing["service_name"])
	require.Equal(t, false, tracing["capture_content"])
	require.Equal(t, map[string]any{
		"Authorization": "Bearer a token",
		"X-Scope":       "crush",
	}, tracing["headers"])

	// http/json is the protocol's name in the environment, and is taken too.
	httpJSON, err := LoadShellConfig(t.Context(), path, []byte("option tracing protocol http/json"), nil)
	require.NoError(t, err)
	var opts struct {
		Options struct {
			Tracing map[string]any `json:"tracing"`
		} `json:"options"`
	}
	require.NoError(t, json.Unmarshal(httpJSON, &opts))
	require.Equal(t, "http/json", opts.Options.Tracing["protocol"])

	for script, want := range map[string]string{
		"option tracing endpoint collector.example": "expects an http or https URL",
		"option tracing endpoint ://bad":            "not a URL",
		"option tracing endpoint https://":          "no host",
		"option tracing protocol grpc":              "expects http/protobuf or json",
		"option tracing header token":               "expects Name=value",
		"option tracing capture-content maybe":      "expects true/false",
		"option tracing service-name":               "usage: option tracing",
		"option tracing bogus 1":                    `unknown key "bogus"`,
	} {
		_, err := LoadShellConfig(t.Context(), path, []byte(script), nil)
		require.ErrorContains(t, err, want, script)
	}
}
