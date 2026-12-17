package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

func TestAuthKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		pc   config.ProviderConfig
		want string
	}{
		{"oauth", config.ProviderConfig{OAuthToken: &oauth.Token{}}, "oauth"},
		{"env var", config.ProviderConfig{APIKey: "$ANTHROPIC_API_KEY"}, "env var"},
		{"api key", config.ProviderConfig{APIKey: "sk-secret"}, "api key"},
		{"nothing", config.ProviderConfig{}, "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, authKind(tt.pc))
		})
	}
}

func TestOnProviderChosenRemembersThePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		choice   dialog.ProviderChoice
		provider string
		via      string
		method   string
	}{
		{dialog.ProviderChoice{ID: "hyper"}, "hyper", onboardingViaCard, "sign in"},
		{dialog.ProviderChoice{ID: "anthropic", NeedsKey: true}, "anthropic", onboardingViaCardKey, "api key"},
	}
	for _, tt := range tests {
		t.Run(tt.choice.ID, func(t *testing.T) {
			t.Parallel()
			m := &UI{}
			// A provider picked earlier is replaced by the new choice.
			m.firstRun.onboarding.Provider = "openai"
			m.onProviderChosen(tt.choice)
			require.Equal(t, tt.provider, m.firstRun.onboarding.Provider)
			require.Equal(t, tt.via, m.firstRun.onboarding.Via)
			require.Equal(t, tt.method, providerChoiceMethod(tt.choice))
		})
	}
}

func TestOnboardingEventKeepsOneIDPerAttempt(t *testing.T) {
	t.Parallel()

	m := &UI{}
	first := m.onboardingEvent()
	require.NotEmpty(t, first.ID, "an attempt is started when there is none")
	require.Equal(t, first.ID, m.onboardingEvent().ID)
}

func TestFirstTurnIsFollowedOnce(t *testing.T) {
	t.Parallel()

	m := &UI{}
	m.firstRun.firstTurn = &firstTurn{completedAt: time.Now(), held: true}

	m.trackFirstPromptSent("s1")
	require.Equal(t, "s1", m.firstRun.firstTurn.sessionID)

	// A later prompt does not replace the first one.
	m.trackFirstPromptSent("s2")
	require.Equal(t, "s1", m.firstRun.firstTurn.sessionID)

	// Runs in other sessions are ignored.
	m.trackFirstTurnFinished(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s2"}})
	require.NotNil(t, m.firstRun.firstTurn)

	m.trackFirstTurnFinished(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s1"}})
	require.Nil(t, m.firstRun.firstTurn, "only the first turn is reported")
}

func TestFirstTurnIsNotFollowedWithoutOnboarding(t *testing.T) {
	t.Parallel()

	m := &UI{}
	m.trackFirstPromptSent("s1")
	m.trackFirstTurnFinished(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{SessionID: "s1"}})
	require.Nil(t, m.firstRun.firstTurn)
}

func TestSetupSource(t *testing.T) {
	t.Parallel()

	require.Equal(t, "none", setupSource(nil))

	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	require.Equal(t, "none", setupSource(cfg))

	cfg.Providers.Set("openai", config.ProviderConfig{ID: "openai", APIKey: "$OPENAI_API_KEY"})
	require.Equal(t, "env var", setupSource(cfg), "falls back to the enabled provider")

	cfg.Providers.Set("hyper", config.ProviderConfig{ID: "hyper", OAuthToken: &oauth.Token{}})
	cfg.Models = map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: {Provider: "hyper", Model: "m"},
	}
	require.Equal(t, "oauth", setupSource(cfg), "follows the large model")
}

func TestErrorCategory(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"POST https://api.anthropic.com/v1/messages: 401 Unauthorized": "auth",
		"invalid x-api-key": "auth",
		"You exceeded your current quota (insufficient_quota) 429": "billing",
		"429 Too Many Requests: rate limit reached":                "rate limit",
		"model_not_found: The model `gpt-9` does not exist":        "model",
		"prompt is too long: 140301 tokens > 140000 maximum":       "context",
		"dial tcp: lookup api.openai.com: no such host":            "network",
		"context deadline exceeded":                                "network",
		"502 Bad Gateway":                                          "server",
		"something unexpected happened":                            "other",
		"request used 4013 tokens":                                 "other",
	}
	for msg, want := range tests {
		t.Run(msg, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, want, errorCategory(msg))
		})
	}
}

func TestOnboardingStep(t *testing.T) {
	t.Parallel()

	u := newFirstRunTestUI(t, emptyConfig())
	u.firstRun.noProvider = true
	u.showProviderCard([]dialog.ProviderChoice{
		{ID: "hyper", Name: "Hyper", Popular: true},
		{ID: "anthropic", Name: "Anthropic", NeedsKey: true, Popular: true},
		{ID: "groq", Name: "Groq", NeedsKey: true},
	})
	card := u.providerCard()
	key := func(code rune) { card.HandleKey(tea.KeyPressMsg{Code: code}) }

	require.Equal(t, "list", u.onboardingStep())
	key(tea.KeyDown)
	key(tea.KeyDown)
	key(tea.KeyDown)
	require.Equal(t, "all providers", u.onboardingStep())
	card.HandleKey(tea.KeyPressMsg{Code: 'g', Text: "g"})
	require.Equal(t, "search", u.onboardingStep())
	key(tea.KeyEnter)
	require.Equal(t, "key step", u.onboardingStep())

	u.activeInline = nil
	require.Equal(t, "skipped", u.onboardingStep(), "the card was closed")
}

func TestProviderPick(t *testing.T) {
	t.Parallel()

	u := newFirstRunTestUI(t, emptyConfig())
	u.firstRun.noProvider = true
	choices := []dialog.ProviderChoice{
		{ID: "anthropic", Name: "Anthropic", Ready: true, Popular: true},
		{ID: "hyper", Name: "Hyper", Popular: true},
		{ID: "groq", Name: "Groq", NeedsKey: true},
	}
	u.showProviderCard(choices)
	card := u.providerCard()

	pick := u.providerPick(choices[0])
	require.Equal(t, "ready", pick.Section)
	require.Equal(t, 1, pick.Position)
	require.False(t, pick.Searched)

	card.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, "popular", u.providerPick(choices[1]).Section)
	require.Equal(t, 2, u.providerPick(choices[1]).Position)

	for _, r := range "groq" {
		card.HandleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	pick = u.providerPick(choices[2])
	require.Equal(t, "all", pick.Section)
	require.Equal(t, 1, pick.Position)
	require.True(t, pick.Searched)
}

func TestOnboardingExitedOnlyWhileOnboarding(t *testing.T) {
	t.Parallel()

	u := newFirstRunTestUI(t, emptyConfig())
	u.trackOnboardingExited()
	require.Empty(t, u.firstRun.onboarding.ID, "nothing is reported once a provider is set up")

	u.firstRun.noProvider = true
	u.trackOnboardingExited()
	require.NotEmpty(t, u.firstRun.onboarding.ID)
}
