package model

import "github.com/google/uuid"

// onboardingTurn identifies a prompt from this client. Neither ID is sent
// to analytics. A session can also receive unrelated runs from other clients.
type onboardingTurn struct {
	sessionID string
	finish    func(outcome, reason string)
}

// Only independent user turns get an ID. Giving one to a queued follow-up
// would prevent the agent from folding it into the current turn.
func (m *UI) beginOnboardingTurn(sessionID string) string {
	// Submission has already verified readiness, even if the initial
	// probe is still in flight after setup outside Crush.
	if m.state != uiOnboarding {
		m.com.Onboarding.Completed("external")
	}
	if !m.com.Onboarding.AwaitingResponse() {
		return ""
	}
	model, _ := m.currentModel()
	provider := model.ModelCfg.Provider
	var method string
	if cfg := m.com.Config(); cfg != nil && cfg.Providers != nil {
		if pc, ok := cfg.Providers.Get(provider); ok {
			method = onboardingMethod(pc)
		}
	}
	finish := m.com.Onboarding.PromptSent(provider, method)
	if finish == nil {
		return ""
	}
	if m.activation == nil {
		m.activation = make(map[string]onboardingTurn)
	}
	runID := uuid.NewString()
	m.activation[runID] = onboardingTurn{sessionID: sessionID, finish: finish}
	return runID
}

func (m *UI) finishOnboardingTurn(sessionID, runID string, cancelled, failed bool, reason string) {
	turn, ok := m.activation[runID]
	if !ok || turn.sessionID != sessionID {
		return
	}
	delete(m.activation, runID)
	if len(m.activation) == 0 {
		m.activation = nil
	}
	switch {
	case cancelled:
		turn.finish("cancelled", "")
	case failed:
		// A remote server can send arbitrary strings, including secrets.
		switch reason {
		case "auth", "permission denied", "quota", "rate limit", "network", "timeout", "service unavailable":
		default:
			reason = "unknown"
		}
		turn.finish("error", reason)
	default:
		turn.finish("done", "")
	}
}
