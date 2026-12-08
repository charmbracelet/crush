package permission

import (
	"context"
)

// HookDecision is the outcome of a permission-hook evaluation.
type HookDecision int

const (
	// HookDecisionNone means the hook expressed no opinion; the normal
	// prompt proceeds.
	HookDecisionNone HookDecision = iota
	// HookDecisionAllow means the hook approved the call, so the prompt is
	// skipped and the call is granted.
	HookDecisionAllow
	// HookDecisionDeny means the hook blocked the call, so the prompt is
	// skipped and the call is denied with Reason surfacing to the UI.
	HookDecisionDeny
)

// PreHookResult is the outcome of a PrePermission hook evaluation.
type PreHookResult struct {
	Decision HookDecision
	Reason   string
}

// PermissionHooks lets another layer decide what happens to a request that
// would otherwise prompt the user. Implementations are optional, and the
// service behaves exactly as before when none is installed.
//
// PrePermission runs only once a request is about to prompt: the tool
// allowlists, PreToolUse approvals, session auto-approvals and previous
// grants have all been exhausted by then. Returning allow or deny
// short-circuits the prompt; none hands the decision to the human. The
// active permission mode comes along so a hook can restrict itself to, say,
// auto mode instead of tracking that state itself.
//
// PermissionDenied is a fire-and-forget notification that a request was
// denied. It never blocks the denial.
type PermissionHooks interface {
	PrePermission(ctx context.Context, req PermissionRequest, mode PermissionMode) PreHookResult
	PermissionDenied(ctx context.Context, req PermissionRequest)
}

// GrantObserver is an optional hook method: a member that wants to know a
// human approved a request, so auto mode can treat the approval as a reset
// of its consecutive-denial count.
type GrantObserver interface {
	OnAutoModeGrant(sessionID string)
}

// SetPermissionHooks installs the external policy hooks, replacing any
// previously installed implementation.
func (s *permissionService) SetPermissionHooks(hooks PermissionHooks) {
	s.hooksMu.Lock()
	s.hooks = hooks
	s.hooksMu.Unlock()
}

func (s *permissionService) currentHooks() PermissionHooks {
	s.hooksMu.RLock()
	h := s.hooks
	s.hooksMu.RUnlock()
	return h
}

// recordDenial stores why a tool call was refused so the tool can tell the
// model. An empty reason leaves nothing to look up.
func (s *permissionService) recordDenial(toolCallID, reason string) {
	if toolCallID == "" || reason == "" {
		return
	}
	s.denialReasons.Set(toolCallID, reason)
}

// DenialReason returns and clears the reason recorded for a denied tool
// call. Reading it clears it, so a reason is surfaced once and cannot go
// stale across turns.
func (s *permissionService) DenialReason(toolCallID string) string {
	if toolCallID == "" {
		return ""
	}
	reason, _ := s.denialReasons.Take(toolCallID)
	return reason
}

// dispatchPermissionDenied fires the PermissionDenied hook on a background
// context: denials must not wait on hook execution, and a hook must not
// inherit a request context that is about to be cancelled. In-flight
// dispatches are tracked so tests can wait for them.
func (s *permissionService) dispatchPermissionDenied(req PermissionRequest) {
	h := s.currentHooks()
	if h == nil {
		return
	}
	s.hooksWG.Add(1)
	go func() {
		defer s.hooksWG.Done()
		h.PermissionDenied(context.Background(), req)
	}()
}

// waitForHookDispatches blocks until every in-flight PermissionDenied hook
// dispatch has completed. Test-only helper.
func (s *permissionService) waitForHookDispatches() {
	s.hooksWG.Wait()
}

// reevaluateOpenRequests gives the installed hooks a second chance at the
// prompts that are already open. Changing permission mode is the moment
// this matters: switching into auto mode should settle the prompt the user
// is staring at instead of leaving it for them, and switching out leaves
// the remaining prompts alone for the human to answer.
func (s *permissionService) reevaluateOpenRequests() {
	h := s.currentHooks()
	if h == nil {
		return
	}
	mode := s.PermissionMode()
	for _, req := range s.ActiveRequests() {
		s.reevalWG.Add(1)
		go func(req PermissionRequest) {
			defer s.reevalWG.Done()
			res := h.PrePermission(context.Background(), req, mode)
			switch res.Decision {
			case HookDecisionAllow:
				s.resolve(req, true, false, nil)
			case HookDecisionDeny:
				s.recordDenial(req.ToolCallID, res.Reason)
				s.resolve(req, false, true, nil)
			}
		}(req)
	}
}

// waitForReevaluation blocks until the in-flight re-evaluations of open
// prompts have finished. Test-only helper.
func (s *permissionService) waitForReevaluation() {
	s.reevalWG.Wait()
}

// noteEscalation records that a request was escalated to a human while a
// classifier was deciding. The note is attached to the tool response when
// the human approves, so the model learns the call was not free.
func (s *permissionService) noteEscalation(toolCallID string) {
	if toolCallID == "" {
		return
	}
	s.escalatedCalls.Set(toolCallID, true)
}

// clearEscalation forgets an escalation whose prompt was abandoned without
// a decision, so a later approval of a different call cannot inherit it.
func (s *permissionService) clearEscalation(toolCallID string) {
	if toolCallID == "" {
		return
	}
	s.escalatedCalls.Del(toolCallID)
}

// EscalationNote returns and clears the note recorded when the user
// approved a request that auto mode had escalated. It is empty for calls
// that were not escalated, and reading it clears it so the note reaches the
// model once.
func (s *permissionService) EscalationNote(toolCallID string) string {
	if toolCallID == "" {
		return ""
	}
	note, _ := s.escalationNotes.Take(toolCallID)
	return note
}
