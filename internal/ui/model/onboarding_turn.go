package model

import "github.com/google/uuid"

// onboardingTurn identifies a prompt from this client. Neither ID is sent
// to analytics. A session can also receive unrelated runs from other clients.
type onboardingTurn struct {
	sessionID string
	finish    func(outcome, reason string)
}

// Track independent user submissions. Submission IDs are passive labels,
// separate from the RunID used to request an independent agent turn.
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
	// A folded or dropped prompt can have no terminal event. A fresh
	// submission in the same idle session supersedes that observation.
	for id, turn := range m.activation {
		if turn.sessionID == sessionID {
			delete(m.activation, id)
		}
	}
	id := uuid.NewString()
	m.activation[id] = onboardingTurn{sessionID: sessionID, finish: finish}
	return id
}

func (m *UI) finishOnboardingTurn(sessionID, submissionID string, cancelled, failed bool, reason string) {
	turn, ok := m.activation[submissionID]
	if !ok || turn.sessionID != sessionID {
		return
	}
	delete(m.activation, submissionID)
	if len(m.activation) == 0 {
		m.activation = nil
	}
	switch {
	case cancelled:
		turn.finish("cancelled", "")
	case failed:
		// A remote server can send arbitrary strings, including secrets.
		switch reason {
		case "auth", "permission denied", "quota", "rate limit", "network", "timeout", "service unavailable", "provider error", "content filter":
		default:
			reason = "unknown"
		}
		turn.finish("error", reason)
	default:
		turn.finish("done", "")
	}
}
