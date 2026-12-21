package config

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// redactTestSecrets are the values redactTestConfig plants; none may survive Redacted.
var redactTestSecrets = []string{
	"sk-provider-key",
	"provider-access",
	"provider-refresh",
	"provider-id-token",
	"provider-client-secret",
	"Bearer header-secret",
	"hyper-key",
	"mcp-env-secret",
	"mcp-header-secret",
	"mcp-client-secret",
	"mcp-access",
	"mcp-refresh",
	"lsp-env-secret",
	"startup-env-secret",
	"$ANTHROPIC_API_KEY",
	"${HEADER_KEY}",
	"$MCP_TOKEN",
	"${STARTUP_REF}",
}

// redactTestConfig returns a Config that holds a secret, or a variable reference, in every field Redacted covers.
func redactTestConfig(expiresAt int64) *Config {
	return &Config{
		Providers: csync.NewMapFrom(map[string]ProviderConfig{
			"openai": {
				ID:     "openai",
				APIKey: "sk-provider-key",
				OAuthToken: &oauth.Token{
					AccessToken:  "provider-access",
					RefreshToken: "provider-refresh",
					IDToken:      "provider-id-token",
					AccountID:    "account-1",
					ExpiresIn:    3600,
					ExpiresAt:    expiresAt,
					Client:       &oauth.OAuthClient{ClientID: "client-1", ClientSecret: "provider-client-secret"},
				},
				ExtraHeaders: map[string]string{
					"Authorization": "Bearer header-secret",
					"X-Key":         "${HEADER_KEY}",
				},
			},
			"anthropic": {ID: "anthropic", APIKey: "$ANTHROPIC_API_KEY"},
			"hyper": {
				ID:     "hyper",
				APIKey: "hyper-key",
				Auth:   &oauth.AuthSpec{Issuer: "https://auth.example.com", ClientID: "c"},
			},
		}),
		MCP: MCPs{
			"remote": {
				Type:              MCPHttp,
				URL:               "https://mcp.example.com",
				Env:               map[string]string{"TOKEN": "mcp-env-secret", "REF": "$MCP_TOKEN"},
				Headers:           map[string]string{"Authorization": "mcp-header-secret"},
				OAuthClientID:     "mcp-client",
				OAuthClientSecret: "mcp-client-secret",
				OAuthToken: &oauth.Token{
					AccessToken:  "mcp-access",
					RefreshToken: "mcp-refresh",
					ExpiresAt:    expiresAt,
				},
			},
		},
		LSP: LSPs{
			"gopls": {Command: "gopls", Env: map[string]string{"SECRET": "lsp-env-secret"}},
		},
		Env:     map[string]string{"STARTUP": "startup-env-secret", "PASS": "${STARTUP_REF}"},
		Options: &Options{DataDirectory: ".crush"},
	}
}

func TestConfigRedacted(t *testing.T) {
	t.Parallel()

	expiresAt := time.Now().Add(time.Hour).Unix()
	live := redactTestConfig(expiresAt)
	before, err := json.Marshal(live)
	require.NoError(t, err)

	redacted := live.Redacted()

	t.Run("no secret is serialized", func(t *testing.T) {
		t.Parallel()
		data, err := json.Marshal(redacted)
		require.NoError(t, err)
		for _, secret := range redactTestSecrets {
			require.NotContains(t, string(data), secret)
		}
	})

	t.Run("sign-in and expiry signals survive", func(t *testing.T) {
		t.Parallel()
		openai, ok := redacted.Providers.Get("openai")
		require.True(t, ok)
		require.NotNil(t, openai.OAuthToken)
		require.Equal(t, oauth.RedactedValue, openai.APIKey)
		require.Equal(t, oauth.RedactedValue, openai.OAuthToken.AccessToken)
		require.Equal(t, expiresAt, openai.OAuthToken.ExpiresAt)
		require.Equal(t, 3600, openai.OAuthToken.ExpiresIn)
		require.Equal(t, "account-1", openai.OAuthToken.AccountID)
		require.Equal(t, "client-1", openai.OAuthToken.Client.ClientID)
		require.False(t, openai.OAuthToken.IsExpired())
		require.True(t, openai.HasAPIKey(IdentityResolver()))

		hyper, ok := redacted.Providers.Get("hyper")
		require.True(t, ok)
		require.False(t, hyper.NeedsSignIn())

		mcp := redacted.MCP["remote"]
		require.NotNil(t, mcp.OAuthToken)
		require.Equal(t, expiresAt, mcp.OAuthToken.ExpiresAt)
		require.Equal(t, "mcp-client", mcp.OAuthClientID)
		require.Equal(t, "https://mcp.example.com", mcp.URL)
	})

	t.Run("live config is untouched", func(t *testing.T) {
		t.Parallel()
		after, err := json.Marshal(live)
		require.NoError(t, err)
		require.JSONEq(t, string(before), string(after))
	})
}

func TestConfigRedactedNil(t *testing.T) {
	t.Parallel()

	var c *Config
	require.Nil(t, c.Redacted())
	require.NotPanics(t, func() { (&Config{}).Redacted() })
}

// redactPlanted is the value TestConfigRedactedCoversEveryField plants in every field.
const redactPlanted = "planted-value"

// safeFields are the string and map[string]string fields reachable from Config that hold no secret, as "type.Field".
var safeFields = map[string]bool{
	"config.AutoModeClassifier.Model":             true,
	"config.AutoModeClassifier.Provider":          true,
	"config.AutoModeConfig.PromptStage1File":      true,
	"config.AutoModeConfig.PromptStage2File":      true,
	"config.Config.ActiveRouter":                  true,
	"config.PaletteCommandConfig.Command":         true,
	"config.PaletteCommandConfig.Description":     true,
	"config.PaletteCommandConfig.Params":          true,
	"config.PaletteCommandConfig.Prompt":          true,
	"config.PaletteCommandConfig.PromptSource":    true,
	"config.PaletteCommandConfig.Source":          true,
	"config.PaletteCommandConfig.Title":           true,
	"config.RouterConfig.Default":                 true,
	"config.RouterConfig.Instructions":            true,
	"config.RouterRoute.Description":              true,
	"config.RouterRoute.Name":                     true,
	"config.ScheduleConfig.Command":               true,
	"config.ScheduleConfig.Cron":                  true,
	"config.ScheduleConfig.Every":                 true,
	"config.ScheduleConfig.Prompt":                true,
	"config.ScheduleConfig.PromptSource":          true,
	"config.ScheduleConfig.Source":                true,
	"config.TUIOptions.EditorMode":                true,
	"config.TUIOptions.Verbosity":                 true,
	"config.WidgetConfig.Align":                   true,
	"config.WidgetConfig.Color":                   true,
	"config.WidgetConfig.Command":                 true,
	"config.WidgetConfig.Every":                   true,
	"config.WidgetConfig.Slot":                    true,
	"config.WidgetConfig.Source":                  true,
	"config.WidgetFrame.Color":                    true,
	"config.WidgetFrame.Duration":                 true,
	"config.WidgetFrame.Text":                     true,
	"catwalk.EffortLevel.Display":                 true,
	"catwalk.EffortLevel.Value":                   true,
	"catwalk.Model.ID":                            true,
	"catwalk.Model.Name":                          true,
	"catwalk.Model.Type":                          true,
	"catwalk.Reasoning.DefaultEffortLevel":        true,
	"catwalk.Reasoning.Thinking":                  true,
	"config.Attribution.TrailerStyle":             true,
	"config.Config.Schema":                        true,
	"config.CustomToolAction.Command":             true,
	"config.CustomToolAction.Description":         true,
	"config.CustomToolAction.Params":              true,
	"config.CustomToolAction.Summary":             true,
	"config.CustomToolAction.Title":               true,
	"config.CustomToolConfig.Command":             true,
	"config.CustomToolConfig.Description":         true,
	"config.CustomToolConfig.Params":              true,
	"config.CustomToolConfig.Source":              true,
	"config.CustomToolConfig.Summary":             true,
	"config.CustomToolConfig.Title":               true,
	"config.LSPConfig.Command":                    true,
	"config.MCPChannelReply.MessageParam":         true,
	"config.MCPChannelReplyRoute.TargetMeta":      true,
	"config.MCPChannelReplyRoute.TargetParam":     true,
	"config.MCPChannelReplyRoute.Tool":            true,
	"config.MCPConfig.Command":                    true,
	"config.MCPConfig.OAuthClientID":              true,
	"config.MCPConfig.Type":                       true,
	"config.MCPConfig.URL":                        true,
	"config.Options.Coreutils":                    true,
	"config.Options.DataDirectory":                true,
	"config.Options.DefaultMode":                  true,
	"config.Options.InitializeAs":                 true,
	"config.Options.Notifications":                true,
	"config.Options.Prompts":                      true,
	"config.ProviderConfig.AWSAuthRefresh":        true,
	"config.ProviderConfig.BaseURL":               true,
	"config.ProviderConfig.ID":                    true,
	"config.ProviderConfig.Name":                  true,
	"config.ProviderConfig.SessionAffinityHeader": true,
	"config.ProviderConfig.SystemPromptPrefix":    true,
	"config.ProviderConfig.Type":                  true,
	"config.SelectedModel.Model":                  true,
	"config.SelectedModel.Provider":               true,
	"config.SelectedModel.ReasoningEffort":        true,
	"config.TUIOptions.ActiveTheme":               true,
	"config.TUIOptions.DiffMode":                  true,
	"config.TUIOptions.ExitBanner":                true,
	"config.TUIOptions.Scrollbar":                 true,
	"config.TUIOptions.Timestamps":                true,
	"hooks.HookConfig.Command":                    true,
	"hooks.HookConfig.Matcher":                    true,
	"hooks.HookConfig.Name":                       true,
	"hooks.HookConfig.OnError":                    true,
	// Auth is served whole: clients run the sign-in flow it describes themselves.
	"oauth.AuthSpec.AuthorizeURL":  true,
	"oauth.AuthSpec.ClientID":      true,
	"oauth.AuthSpec.ClientSecret":  true,
	"oauth.AuthSpec.DeviceAuthURL": true,
	"oauth.AuthSpec.ExtraParams":   true,
	"oauth.AuthSpec.Flow":          true,
	"oauth.AuthSpec.Issuer":        true,
	"oauth.AuthSpec.Kind":          true,
	"oauth.AuthSpec.RedirectURI":   true,
	"oauth.AuthSpec.TokenEncoding": true,
	"oauth.AuthSpec.TokenHeaders":  true,
	"oauth.AuthSpec.TokenURL":      true,
	"oauth.CatalogSpec.Body":       true,
	"oauth.CatalogSpec.Method":     true,
	"oauth.CatalogSpec.Program":    true,
	"oauth.CatalogSpec.URL":        true,
	"oauth.GatewaySpec.Request":    true,
	"oauth.GatewaySpec.Response":   true,
	"oauth.OAuthClient.AuthURL":    true,
	"oauth.OAuthClient.ClientID":   true,
	"oauth.OAuthClient.TokenURL":   true,
	"oauth.Token.AccountID":        true,
	"oauth.UsageSpec.Body":         true,
	"oauth.UsageSpec.GroupLabel":   true,
	"oauth.UsageSpec.Groups":       true,
	"oauth.UsageSpec.Label":        true,
	"oauth.UsageSpec.Meters":       true,
	"oauth.UsageSpec.Method":       true,
	"oauth.UsageSpec.ModelGroups":  true,
	"oauth.UsageSpec.Remaining":    true,
	"oauth.UsageSpec.Reset":        true,
	"oauth.UsageSpec.SpentPercent": true,
	"oauth.UsageSpec.Title":        true,
	"oauth.UsageSpec.URL":          true,
	"oauth.UsageSpec.Window":       true,
}

// TestConfigRedactedCoversEveryField fails when a field reachable from Config survives Redacted without being in safeFields.
func TestConfigRedactedCoversEveryField(t *testing.T) {
	t.Parallel()

	c := &Config{}
	plantFields(reflect.ValueOf(c).Elem(), map[reflect.Type]bool{})

	survivors := map[string]bool{}
	collectPlanted(reflect.ValueOf(c.Redacted()).Elem(), map[reflect.Type]bool{}, survivors)

	var leaked, stale []string
	for f := range survivors {
		if !safeFields[f] {
			leaked = append(leaked, f)
		}
	}
	for f := range safeFields {
		if !survivors[f] {
			stale = append(stale, f)
		}
	}
	slices.Sort(leaked)
	slices.Sort(stale)
	require.Empty(t, leaked, "redact these fields in Config.Redacted or add them to safeFields")
	require.Empty(t, stale, "safeFields lists fields that no longer exist or are now redacted")
}

// exportedFields calls fn with every exported, JSON-encoded field of the struct v.
func exportedFields(v reflect.Value, fn func(name string, f reflect.Value)) {
	for i := range v.NumField() {
		sf := v.Type().Field(i)
		if !sf.IsExported() || sf.Tag.Get("json") == "-" {
			continue
		}
		fn(sf.Name, v.Field(i))
	}
}

// plantFields sets every string and map[string]string value reachable from v to redactPlanted.
func plantFields(v reflect.Value, seen map[reflect.Type]bool) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(redactPlanted)
	case reflect.Pointer:
		if seen[v.Type()] {
			return
		}
		seen[v.Type()] = true
		defer delete(seen, v.Type())
		if v.Type() == reflect.TypeFor[*csync.Map[string, ProviderConfig]]() {
			var p ProviderConfig
			plantFields(reflect.ValueOf(&p).Elem(), seen)
			v.Set(reflect.ValueOf(csync.NewMapFrom(map[string]ProviderConfig{"p": p})))
			return
		}
		v.Set(reflect.New(v.Type().Elem()))
		plantFields(v.Elem(), seen)
	case reflect.Struct:
		exportedFields(v, func(_ string, f reflect.Value) { plantFields(f, seen) })
	case reflect.Slice:
		elem := reflect.New(v.Type().Elem()).Elem()
		plantFields(elem, seen)
		v.Set(reflect.Append(reflect.MakeSlice(v.Type(), 0, 1), elem))
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return
		}
		key := reflect.New(v.Type().Key()).Elem()
		key.SetString("k")
		elem := reflect.New(v.Type().Elem()).Elem()
		plantFields(elem, seen)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, elem)
	}
}

// collectPlanted records, as "type.Field", every string or map[string]string field under v that still holds redactPlanted.
func collectPlanted(v reflect.Value, seen map[reflect.Type]bool, out map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || seen[v.Type()] {
			return
		}
		seen[v.Type()] = true
		defer delete(seen, v.Type())
		if m, ok := v.Interface().(*csync.Map[string, ProviderConfig]); ok {
			for _, p := range m.Seq2() {
				collectPlanted(reflect.ValueOf(p), seen, out)
			}
			return
		}
		collectPlanted(v.Elem(), seen, out)
	case reflect.Struct:
		exportedFields(v, func(name string, f reflect.Value) {
			field := v.Type().String() + "." + name
			switch {
			case f.Kind() == reflect.String && f.String() == redactPlanted:
				out[field] = true
			case f.Kind() == reflect.Map && f.Type().Elem().Kind() == reflect.String:
				for _, k := range f.MapKeys() {
					if f.MapIndex(k).String() == redactPlanted {
						out[field] = true
					}
				}
			default:
				collectPlanted(f, seen, out)
			}
		})
	case reflect.Slice:
		for i := range v.Len() {
			collectPlanted(v.Index(i), seen, out)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			collectPlanted(v.MapIndex(k), seen, out)
		}
	}
}
