package dialog

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestAPIKeyInput() *APIKeyInput {
	s := styles.CharmtonePantera()
	m, _ := NewAPIKeyInput(&common.Common{Styles: &s}, false,
		catwalk.Provider{ID: catwalk.InferenceProviderOpenAI, Name: "OpenAI"},
		config.SelectedModel{}, config.SelectedModelTypeLarge)
	return m
}

func uvRect(w, h int) uv.Rectangle { return uv.Rect(0, 0, w, h) }

// TestAPIKeyInputLongValueStaysOnOneLine verifies a long key scrolls
// within a single input row in every state, including the error state
// whose prompt icon is wider than the default prompt.
func TestAPIKeyInputLongValueStaysOnOneLine(t *testing.T) {
	t.Parallel()

	for _, st := range []APIKeyInputState{APIKeyInputStateInitial, APIKeyInputStateError, APIKeyInputStateVerified} {
		for _, w := range []int{100, 40} {
			m := newTestAPIKeyInput()
			m.state = st
			m.input.SetValue(strings.Repeat("sk-abcdefgh", 12))
			lines := drawFits(t, m, w, 30)
			// Any fragment of the key counts, so a wrapped tail that starts
			// mid-word still shows up as a second row.
			rows := 0
			for _, l := range lines {
				require.NotContains(t, l, "sk-")
				require.NotContains(t, l, "abcd")
				require.NotContains(t, l, "efgh")
				if strings.Contains(l, "••") {
					rows++
				}
			}
			require.Equal(t, 1, rows, "key must sit on exactly one row (state %d, width %d)", st, w)
			cur := m.Draw(uv.NewScreenBuffer(w, 30), uvRect(w, 30))
			if cur != nil {
				require.Contains(t, lines[cur.Y], "••")
			}
		}
	}
}

// TestAPIKeyInputConfigPathWraps verifies the config path note wraps
// inside the content width with its padding on every line, both in the
// framed dialog and in onboarding (no frame).
func TestAPIKeyInputConfigPathWraps(t *testing.T) {
	t.Parallel()

	for _, onboarding := range []bool{false, true} {
		for _, w := range []int{100, 40} {
			m := newTestAPIKeyInput()
			m.isOnboarding = onboarding
			scr := uv.NewScreenBuffer(w, 30)
			m.Draw(scr, scr.Bounds())
			lines := strings.Split(scr.String(), "\n")
			start := -1
			for i, l := range lines {
				if strings.Contains(l, "global") {
					start = i
					break
				}
			}
			require.NotEqual(t, -1, start)
			for _, l := range lines[start:] {
				if strings.Contains(l, "enter submit") {
					break
				}
				text := strings.Trim(l, " │")
				if text == "" {
					continue
				}
				// Every line keeps its one-cell inset.
				inset := strings.Index(l, text)
				if !onboarding {
					inset -= strings.Index(l, "│") + len("│")
				}
				require.Equal(t, 1, inset, "line lost its padding (onboarding=%v, width %d): %q", onboarding, w, l)
				require.LessOrEqual(t, len([]rune(strings.TrimRight(l, " "))), w)
			}
		}
	}
}

// TestAPIKeyInputHelpMatchesState verifies the help bar only offers keys
// that do something in the current state.
func TestAPIKeyInputHelpMatchesState(t *testing.T) {
	t.Parallel()

	cases := map[APIKeyInputState]struct {
		want, notWant []string
		esc           string
	}{
		APIKeyInputStateInitial:   {want: []string{"enter submit"}, esc: CloseKey.Help().Desc},
		APIKeyInputStateError:     {want: []string{"enter submit"}, esc: CloseKey.Help().Desc},
		APIKeyInputStateVerifying: {notWant: []string{"enter submit"}, esc: cancelKey.Help().Desc},
		APIKeyInputStateSaving:    {notWant: []string{"enter submit"}},
		APIKeyInputStateVerified:  {want: []string{"enter save & continue"}},
	}
	for st, c := range cases {
		m := newTestAPIKeyInput()
		m.state = st
		require.Equal(t, c.esc, escLabel(m.ShortHelp()), "state %d", st)
		out := strings.Join(drawFits(t, m, 100, 30), "\n")
		for _, w := range c.want {
			require.Contains(t, out, w, "state %d", st)
		}
		for _, w := range c.notWant {
			require.NotContains(t, out, w, "state %d", st)
		}
	}
}

// TestAPIKeyInputPlaceholderNotRedundant verifies the placeholder does
// not repeat the title.
func TestAPIKeyInputPlaceholderNotRedundant(t *testing.T) {
	t.Parallel()

	out := strings.Join(drawFits(t, newTestAPIKeyInput(), 100, 30), "\n")
	require.Contains(t, out, "> Paste your key...")
	require.NotContains(t, out, "Enter your API key")
}

// TestAPIKeyInputShrinksToShortScreen verifies the key prompt keeps its
// border, input and help on short screens, cutting the note about where
// the key is saved instead. Previously 10 rows at 60 columns cut the
// bottom border and the help.
func TestAPIKeyInputShrinksToShortScreen(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 60, 40, 30} {
		for h := 16; h >= 7; h-- {
			m := newTestAPIKeyInput()
			lines := drawFits(t, m, w, h)
			require.Contains(t, strings.Join(lines, "\n"), "esc exit", "%dx%d", w, h)
			cur := m.Draw(uv.NewScreenBuffer(w, h), uvRect(w, h))
			require.NotNil(t, cur, "%dx%d", w, h)
			require.Contains(t, lines[cur.Y], "> Paste", "%dx%d", w, h)
		}
	}
}

type keyTestWorkspace struct {
	workspace.Workspace
	saved string
}

func (w *keyTestWorkspace) Resolver() config.VariableResolver { return config.IdentityResolver() }
func (w *keyTestWorkspace) SetProviderAPIKey(_ config.Scope, _ string, value any) error {
	w.saved = value.(string)
	return nil
}

func checkedKey(t *testing.T, cmd tea.Cmd) apiKeyResult {
	t.Helper()
	for _, result := range runCmds(cmd) {
		if r, ok := result.(apiKeyResult); ok {
			return r
		}
	}
	t.Fatal("missing API Key result")
	return apiKeyResult{}
}

func TestDetectedAPIKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status  int
		message string
	}{
		{http.StatusOK, ""},
		{http.StatusUnauthorized, "API Key rejected"},
		{http.StatusForbidden, "permissions"},
		{http.StatusTooManyRequests, "Rate limit"},
		{http.StatusServiceUnavailable, "Provider unavailable"},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer existing-secret" {
					w.WriteHeader(http.StatusTeapot)
					return
				}
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(srv.Close)
			ws := &keyTestWorkspace{}
			com := newTestAPIKeyInput().com
			com.Workspace = ws
			p := catwalk.Provider{ID: "openai", Name: "OpenAI", APIEndpoint: srv.URL}
			m, cmd := NewDetectedAPIKey(com, p, config.ProviderConfig{ID: "openai", APIKey: "existing-secret", BaseURL: srv.URL})
			draw := func() string {
				s := uv.NewScreenBuffer(80, 26)
				m.Draw(s, s.Bounds())
				return s.String()
			}
			result := checkedKey(t, cmd)
			require.Empty(t, m.input.Value())
			require.NotContains(t, draw(), "existing-secret")
			action := m.HandleMsg(result)
			require.Empty(t, ws.saved)
			if tc.status == http.StatusOK {
				require.Equal(t, "openai", action.(ActionSelectModel).Model.Provider)
				return
			}
			require.Nil(t, action)
			require.Equal(t, APIKeyInputStateError, m.state)
			require.Contains(t, m.dialogTitle(), tc.message)
			require.True(t, m.offerSignIn())
			require.Contains(t, draw(), "Sign In")
			m.HandleMsg(tea.PasteMsg{Content: "replacement-secret"})
			require.Equal(t, "replacement-secret", m.input.Value())
			require.NotContains(t, draw(), "replacement-secret")
			require.Empty(t, ws.saved)
		})
	}
}

func TestAPIKeyConfirmation(t *testing.T) {
	t.Parallel()
	for _, result := range []string{"accepted", "skipped", "inconclusive"} {
		m := newTestAPIKeyInput()
		m.state = APIKeyInputStateVerifying
		m.input.SetValue("example")
		m.HandleMsg(apiKeyResult{from: m, check: config.APIKeyCheck{Result: result}})
		require.Equal(t, APIKeyInputStateVerified, m.state)
		if result == "accepted" {
			require.Contains(t, m.dialogTitle(), "validated")
		} else {
			require.Contains(t, m.dialogTitle(), "Save your")
			require.NotContains(t, m.dialogTitle(), "validated")
		}
	}
}

func TestAPIKeyCancelAndSave(t *testing.T) {
	t.Parallel()
	ws := &keyTestWorkspace{}
	com := newTestAPIKeyInput().com
	com.Workspace = ws
	p := catwalk.Provider{ID: "bedrock", Name: "Amazon Bedrock"}
	newPrompt := func() *APIKeyInput {
		m, _ := NewAPIKeyInput(com, true, p, config.SelectedModel{Provider: "bedrock"}, config.SelectedModelTypeLarge)
		m.HandleMsg(tea.PasteMsg{Content: "ABSK-test"})
		return m
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	first := newPrompt()
	cmd := first.HandleMsg(enter).(ActionCmd).Cmd
	require.Equal(t, ActionClose{}, first.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEsc}))
	for _, msg := range runCmds(cmd) {
		_, delivered := msg.(apiKeyResult)
		require.False(t, delivered)
	}
	m := newPrompt()
	require.Nil(t, m.HandleMsg(apiKeyResult{from: first}))
	require.Equal(t, APIKeyInputStateInitial, m.state)
	m.HandleMsg(checkedKey(t, m.HandleMsg(enter).(ActionCmd).Cmd))
	require.Equal(t, APIKeyInputStateVerified, m.state)
	require.Empty(t, ws.saved)
	cmd = m.HandleMsg(enter).(ActionCmd).Cmd
	require.Nil(t, m.HandleMsg(enter))
	result := m.HandleMsg(checkedKey(t, cmd))
	require.Equal(t, "ABSK-test", ws.saved)
	require.Equal(t, "bedrock", result.(ActionSelectModel).Model.Provider)
}

func TestAPIKeyOnboardingEvents(t *testing.T) {
	t.Parallel()
	com := newTestAPIKeyInput().com
	com.Workspace = &keyTestWorkspace{}
	var started, results, failures, steps []string
	com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
		require.NotContains(t, fmt.Sprint(props...), "private")
		values := make(map[string]any)
		for i := 0; i < len(props); i += 2 {
			values[props[i].(string)] = props[i+1]
		}
		switch name {
		case "crush onboarding credential check started":
			started = append(started, values["credential source"].(string))
		case "crush onboarding credential check finished":
			results = append(results, values["result"].(string))
		case "crush onboarding failed":
			failures = append(failures, values["operation"].(string))
		case "crush onboarding step entered":
			steps = append(steps, values["step"].(string))
		}
	})
	com.Onboarding.Start()
	p := catwalk.Provider{ID: "bedrock"}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	esc := tea.KeyPressMsg{Code: tea.KeyEsc}

	// An existing key fails, then a replacement passes the format check.
	m, cmd := NewDetectedAPIKey(com, p, config.ProviderConfig{
		ID: "bedrock", APIKey: "private", APIKeyTemplate: "$private",
	})
	m.HandleMsg(checkedKey(t, cmd))
	m.HandleMsg(tea.PasteMsg{Content: "ABSK-private"})
	require.Len(t, started, 1)
	m.HandleMsg(checkedKey(t, m.HandleMsg(enter).(ActionCmd).Cmd))
	m.HandleMsg(enter)
	m.HandleMsg(apiKeyResult{from: m, problem: "private save error"})
	require.Equal(t, []string{"credential save"}, failures)
	require.Equal(t, []string{"provider list", "key verification", "key entry", "key verification", "key verified", "saving", "key entry"}, steps)

	// Cancelling a retry closes its check. Later key edits outside onboarding
	// must never be included, even when they share the same UI context.
	m.HandleMsg(enter)
	m.HandleMsg(esc)
	other, _ := NewAPIKeyInput(com, false, p, config.SelectedModel{}, config.SelectedModelTypeLarge)
	other.HandleMsg(tea.PasteMsg{Content: "private"})
	other.HandleMsg(enter)
	other.HandleMsg(esc)
	require.Equal(t, []string{"environment", "entered", "entered"}, started)
	require.Equal(t, []string{"rejected", "inconclusive", "cancelled"}, results)
}
