package permission

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
	"golang.org/x/sync/semaphore"
)

// hookApprovalKey is the unexported context key used to mark a tool call as
// pre-approved by a PreToolUse hook. The value is the tool call ID so an
// approval can't be reused across calls that happen to share a context.
type hookApprovalKey struct{}

// WithHookApproval returns a context that marks the given tool call ID as
// pre-approved by a hook. When the permission service sees a matching
// request it short-circuits the normal prompt and grants immediately.
func WithHookApproval(ctx context.Context, toolCallID string) context.Context {
	return context.WithValue(ctx, hookApprovalKey{}, toolCallID)
}

// hookApproved reports whether the context carries a hook approval for the
// given tool call ID.
func hookApproved(ctx context.Context, toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	v, _ := ctx.Value(hookApprovalKey{}).(string)
	return v == toolCallID
}

// promptGrantedKey is the context key for the callback run when a prompt
// that made the call wait is granted.
type promptGrantedKey struct{}

// WithPromptGranted returns a context whose permission prompts call fn once
// the person grants them, so the caller can tell waiting from running.
func WithPromptGranted(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, promptGrantedKey{}, fn)
}

func promptGranted(ctx context.Context) {
	if fn, _ := ctx.Value(promptGrantedKey{}).(func()); fn != nil {
		fn()
	}
}

// PermissionMode represents the current permission mode.
type PermissionMode int

const (
	// PermissionModeNormal prompts for all non-safe commands.
	PermissionModeNormal PermissionMode = iota
	// PermissionModeAuto has a safety classifier decide each command the
	// cheaper rules leave open, escalating to a prompt when it is unsure.
	PermissionModeAuto
	// PermissionModeYolo never prompts and refuses dangerous commands.
	PermissionModeYolo
	// PermissionModeSysadmin never prompts and refuses nothing.
	PermissionModeSysadmin
)

// SkipsPrompts reports whether the mode answers requests without asking.
func (m PermissionMode) SkipsPrompts() bool {
	return m == PermissionModeYolo || m == PermissionModeSysadmin
}

// AutoClassifies reports whether a safety classifier, rather than a human
// or a blanket rule, decides what happens to a request.
func (m PermissionMode) AutoClassifies() bool {
	return m == PermissionModeAuto
}

// RefusesDangerous reports whether a dangerous command is refused instead of asked about.
func (m PermissionMode) RefusesDangerous() bool {
	return m == PermissionModeYolo || m == PermissionModeAuto
}

type CreatePermissionRequest struct {
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Params      any    `json:"params"`
	Path        string `json:"path"`
	Danger      string `json:"danger,omitempty"`
	// GrantKey narrows what "allow for this session" covers. Leave it empty
	// when Path already says what is being acted on; set it when it does
	// not, as for a shell command, where Path is only the directory.
	GrantKey string `json:"grant_key,omitempty"`
}

type PermissionNotification struct {
	// RequestID is the ID of the [PermissionRequest]. Servers of earlier
	// versions leave it out.
	RequestID  string `json:"request_id,omitempty"`
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	Granted    bool   `json:"granted"`
	Denied     bool   `json:"denied"`
	// Cancelled is set when the request was abandoned before a decision
	// (the turn was cancelled while the prompt was open).
	Cancelled bool `json:"cancelled"`
	// Reason optionally explains a denial, e.g. a classifier verdict. It is
	// empty when the denial came from the user or from an automatic path
	// that has nothing to say.
	Reason string `json:"reason,omitempty"`
	// Classifying marks the pair of notifications that bracket a policy
	// hook's work: true while the auto-mode classifier is deciding, false
	// when it has finished. Nothing else about the request has changed at
	// either end, so hosts should show a status and not a prompt.
	Classifying bool `json:"classifying,omitempty"`
}

// IsFor reports whether the notification is about a request of a tool call. A
// call can make several, so its ID only counts for lack of the request's own.
func (n PermissionNotification) IsFor(requestID, toolCallID string) bool {
	if n.RequestID == "" {
		return n.ToolCallID == toolCallID
	}
	return n.RequestID == requestID
}

// Outcome is how a permission prompt the user saw was resolved.
type Outcome string

const (
	OutcomeGranted   Outcome = "granted"
	OutcomeDenied    Outcome = "denied"
	OutcomeCancelled Outcome = "cancelled"
)

// PromptObserver hears about every prompt the user is shown and how it
// was resolved, in that order. Auto-approved calls show no prompt and
// are not reported. Calls run off the requesting goroutine, so a slow
// observer never delays the prompt or the tool.
type PromptObserver interface {
	PromptShown(ctx context.Context, req PermissionRequest)
	PromptResolved(ctx context.Context, req PermissionRequest, outcome Outcome)
}

// PromptDecider is a [PromptObserver] that may answer in the user's place.
type PromptDecider interface {
	// Decide returns OutcomeGranted or OutcomeDenied for a request the user
	// is about to be asked, or "" to leave it to them. It may take its time:
	// only this request waits for it.
	Decide(ctx context.Context, req PermissionRequest) Outcome
}

// ModeChangedEvent is published whenever the permission mode changes.
type ModeChangedEvent struct {
	Mode PermissionMode `json:"mode"`
}

type PermissionRequest struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Params      any    `json:"params"`
	Path        string `json:"path"`
	Danger      string `json:"danger,omitempty"`
	// GrantKey narrows what a session grant covers. See
	// [CreatePermissionRequest.GrantKey].
	GrantKey string `json:"grant_key,omitempty"`
}

// SessionScope maps a session to the scope its permission requests are
// processed in. A request is only shown once the earlier requests in its
// scope are resolved, so each scope shows one prompt at a time, while
// requests in different scopes never wait for each other.
type SessionScope func(ctx context.Context, sessionID string) string

type Service interface {
	pubsub.Subscriber[PermissionRequest]
	// GrantPersistent grants a permission request and remembers the grant
	// for the session. It returns true if this call actually resolved the
	// pending request; false if the request had already been resolved
	// (e.g., by another concurrent caller) or is unknown.
	GrantPersistent(permission PermissionRequest) bool
	// Grant grants a permission request. It returns true if this call
	// actually resolved the pending request; false if the request had
	// already been resolved or is unknown.
	Grant(permission PermissionRequest) bool
	// Deny denies a permission request. It returns true if this call
	// actually resolved the pending request; false if the request had
	// already been resolved or is unknown.
	Deny(permission PermissionRequest) bool
	Request(ctx context.Context, opts CreatePermissionRequest) (bool, error)
	// ActiveRequests returns the requests that are currently awaiting a
	// decision, at most one per scope (see SessionScope). A request is
	// only reported while it can still be resolved; a request whose
	// waiter was cancelled is not returned.
	ActiveRequests() []PermissionRequest
	// SetSessionScope makes requests wait only for earlier requests in
	// the same scope instead of every earlier request. A nil scope
	// restores the default of one scope for the whole service.
	SetSessionScope(scope SessionScope)
	AutoApproveSession(sessionID string)
	// InheritAutoApproval approves the child session automatically when its
	// parent session already is. A child of any other session keeps
	// prompting.
	InheritAutoApproval(parentSessionID, childSessionID string)
	SetPermissionMode(mode PermissionMode)
	PermissionMode() PermissionMode
	// SetPermissionHooks installs optional external policy hooks, replacing
	// any previous implementation. It is meant to be called once at
	// startup; the native auto mode installs here and decides the requests
	// that PermissionModeAuto leaves open.
	SetPermissionHooks(hooks PermissionHooks)
	// DenialReason returns and clears the reason recorded for a denied tool
	// call, so a tool can tell the model why the classifier or a hook
	// refused it. It is empty when the denial carried no reason.
	DenialReason(toolCallID string) string
	// EscalationNote returns and clears the note recorded when the user
	// approved a request that auto mode escalated, so a tool can tell the
	// model the call needed human approval.
	EscalationNote(toolCallID string) string
	SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[PermissionNotification]
	SubscribeModeChanges(ctx context.Context) <-chan pubsub.Event[ModeChangedEvent]
}

// PermissionKey is a composite key for session permission lookups.
type PermissionKey struct {
	SessionID string
	ToolName  string
	Action    string
	Path      string
	// Grant narrows a session grant to one specific operation. For tools
	// whose Path already identifies what is being touched, such as reading
	// or editing a file, it is empty and the path carries the meaning. For
	// bash it holds the command, because there the path is only the working
	// directory: without this, approving `ls` for the session would approve
	// every later command run in the same directory, `sudo` included.
	Grant string
}

// pendingRequest couples a request with the channel its caller waits on.
//
// Keeping the request rather than only the channel means a resolution is
// recorded against what the server actually asked, not against whatever the
// answering client says it was answering. Those are the same thing when the
// client is honest and the difference matters when it is not.
type pendingRequest struct {
	req    PermissionRequest
	respCh chan bool
}

type permissionService struct {
	*pubsub.Broker[PermissionRequest]

	notificationBroker    *pubsub.Broker[PermissionNotification]
	modeBroker            *pubsub.Broker[ModeChangedEvent]
	workingDir            string
	sessionPermissions    *csync.Map[PermissionKey, bool]
	pendingRequests       *csync.Map[string, pendingRequest]
	autoApproveSessions   map[string]bool
	autoApproveSessionsMu sync.RWMutex
	allowedTools          []string
	observer              PromptObserver
	hooksMu               sync.RWMutex
	hooks                 PermissionHooks
	hooksWG               sync.WaitGroup
	denialReasons         *csync.Map[string, string]
	escalatedCalls        *csync.Map[string, bool]
	escalationNotes       *csync.Map[string, string]
	reevalWG              sync.WaitGroup
	decider               PromptDecider
	mode                  PermissionMode
	modeMu                sync.RWMutex // guards mode and allowedTools

	// Requests are processed one at a time per scope (see SessionScope).
	// turns holds whose turn it is in each scope, and activeRequests the
	// request each scope is showing, by ID.
	scope          atomic.Pointer[SessionScope]
	turns          map[string]*semaphore.Weighted
	turnsMu        sync.Mutex
	activeRequests *csync.Map[string, PermissionRequest]
}

// resolve atomically removes the pending request entry for the given
// permission and, if it was still pending, publishes exactly one
// PermissionNotification and forwards the outcome to the waiter on
// respCh. It returns true if this call resolved the request, false if
// it had already been resolved (e.g., by another concurrent caller) or
// the request ID is unknown.
//
// If onResolve is non-nil it runs after the pending entry has been
// taken but before the notification is published or the waiter is
// unblocked. This lets GrantPersistent record the session permission
// only when it actually wins the race, so a losing GrantPersistent
// that lost to a Deny does not leak an auto-approve entry.
//
// All three public resolution methods (Grant, GrantPersistent, Deny)
// route through this helper so multi-subscriber UIs can race safely:
// the first caller wins, the rest become no-ops.
func (s *permissionService) resolve(permission PermissionRequest, granted, denied bool, onResolve func(PermissionRequest)) bool {
	pending, ok := s.pendingRequests.Take(permission.ID)
	if !ok {
		return false
	}

	// Everything below describes the request the server issued, not the copy
	// the answer arrived with. Only the ID is taken from the caller, and it
	// is unguessable and single-use. A client that echoed back a different
	// session, tool, action or path would otherwise have that echo recorded
	// as the thing being approved.
	req := pending.req

	if onResolve != nil {
		onResolve(req)
	}

	s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
		RequestID:  req.ID,
		SessionID:  req.SessionID,
		ToolCallID: req.ToolCallID,
		Granted:    granted,
		Denied:     denied,
	})
	if _, escalated := s.escalatedCalls.Take(req.ToolCallID); escalated && granted {
		s.escalationNotes.Set(req.ToolCallID,
			"This action was blocked by auto mode and required manual approval by the user.")
	}
	if denied {
		s.dispatchPermissionDenied(req)
	} else if h := s.currentHooks(); h != nil {
		// A human said yes, so any classifier tally that was counting
		// toward pausing starts over.
		if obs, ok := h.(GrantObserver); ok {
			obs.OnAutoModeGrant(req.SessionID)
		}
	}

	// respCh is buffered (cap 1) and only ever has at most one sender
	// per request because Take removes the entry under the map lock,
	// so this send never blocks.
	pending.respCh <- granted
	return true
}

// permissionKeyFor builds the session-grant key for a request.
func permissionKeyFor(req PermissionRequest) PermissionKey {
	return PermissionKey{
		SessionID: req.SessionID,
		ToolName:  req.ToolName,
		Action:    req.Action,
		Path:      req.Path,
		Grant:     req.GrantKey,
	}
}

func (s *permissionService) GrantPersistent(permission PermissionRequest) bool {
	// Record the persistent grant only if this call wins the
	// pending-request race. Otherwise a losing GrantPersistent that
	// lost to a Deny would still leave an auto-approve entry behind,
	// silently flipping later denied calls to allowed.
	return s.resolve(permission, true, false, func(req PermissionRequest) {
		s.sessionPermissions.Set(permissionKeyFor(req), true)
	})
}

func (s *permissionService) Grant(permission PermissionRequest) bool {
	return s.resolve(permission, true, false, nil)
}

func (s *permissionService) Deny(permission PermissionRequest) bool {
	return s.resolve(permission, false, true, nil)
}

func (s *permissionService) Request(ctx context.Context, opts CreatePermissionRequest) (bool, error) {
	s.modeMu.RLock()
	mode, allowedTools := s.mode, s.allowedTools
	s.modeMu.RUnlock()

	if mode.SkipsPrompts() {
		return true, nil
	}

	// Check if the tool/action combination is in the allowlist
	commandKey := opts.ToolName + ":" + opts.Action
	if slices.Contains(allowedTools, commandKey) || slices.Contains(allowedTools, opts.ToolName) {
		return true, nil
	}

	// A PreToolUse hook that returned decision=allow stamps the context
	// with the tool call ID. Treat that as a pre-approval and skip the
	// prompt entirely. We still publish a granted notification so the UI
	// and audit subscribers see the outcome.
	if hookApproved(ctx, opts.ToolCallID) {
		s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
			RequestID:  uuid.New().String(), // not that of any prompt
			SessionID:  opts.SessionID,
			ToolCallID: opts.ToolCallID,
			Granted:    true,
		})
		return true, nil
	}

	dir := opts.Path
	if info, err := os.Stat(opts.Path); err == nil && !info.IsDir() {
		dir = filepath.Dir(opts.Path)
	}
	if dir == "." {
		dir = s.workingDir
	}
	permission := PermissionRequest{
		ID:          uuid.New().String(),
		Path:        dir,
		SessionID:   opts.SessionID,
		ToolCallID:  opts.ToolCallID,
		ToolName:    opts.ToolName,
		Description: opts.Description,
		Action:      opts.Action,
		Params:      opts.Params,
		Danger:      opts.Danger,
		GrantKey:    opts.GrantKey,
	}

	// What is already approved does not wait behind another prompt.
	if s.isApproved(permission) {
		s.notifyGranted(permission)
		return true, nil
	}
	if s.decider != nil {
		outcome := s.decider.Decide(ctx, permission)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		switch outcome {
		case OutcomeDenied:
			return false, nil
		case OutcomeGranted:
			promptGranted(ctx)
			s.notifyGranted(permission)
			return true, nil
		}
	}
	endTurn, err := s.awaitTurn(ctx, opts.SessionID)
	if err != nil {
		return false, err
	}
	defer endTurn()
	// The prompt this waited for may have approved this one as well.
	if s.isApproved(permission) {
		promptGranted(ctx)
		s.notifyGranted(permission)
		return true, nil
	}

	// Policy hooks decide only when a prompt would actually happen: the
	// allowlists, hook approvals, session auto-approvals and previous
	// grants have all been exhausted at this point. The native auto mode
	// installs here. They run while it is this request's turn, so a slow
	// hook delays the prompts behind it; hooks that classify should keep a
	// short timeout.
	if h := s.currentHooks(); h != nil {
		// Tell hosts the decision is being worked out: a classifier can take
		// a second or two, and a prompt that appears out of nowhere after
		// that silence reads as a hang.
		classifying := mode.AutoClassifies()
		if classifying {
			s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
				RequestID:   permission.ID,
				SessionID:   opts.SessionID,
				ToolCallID:  opts.ToolCallID,
				Classifying: true,
			})
		}
		res := h.PrePermission(ctx, permission, mode)
		if classifying {
			s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
				RequestID:   permission.ID,
				SessionID:   opts.SessionID,
				ToolCallID:  opts.ToolCallID,
				Classifying: false,
			})
		}
		switch res.Decision {
		case HookDecisionAllow:
			s.notifyGranted(permission)
			return true, nil
		case HookDecisionDeny:
			s.recordDenial(opts.ToolCallID, res.Reason)
			s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
				RequestID:  permission.ID,
				SessionID:  opts.SessionID,
				ToolCallID: opts.ToolCallID,
				Denied:     true,
				Reason:     res.Reason,
			})
			return false, nil
		}
	}

	// Only now tell the UI a decision is owed: everything automatic that
	// could answer has, so this is the point where a human really is needed.
	s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
		RequestID:  permission.ID,
		SessionID:  opts.SessionID,
		ToolCallID: opts.ToolCallID,
	})

	if mode.AutoClassifies() {
		// A human is about to be asked even though a classifier was
		// installed. Remember it: approval is worth reporting back to the
		// model, denial is already explained by the refusal itself.
		s.noteEscalation(permission.ToolCallID)
	}

	s.activeRequests.Set(permission.ID, permission)
	defer s.activeRequests.Del(permission.ID)

	respCh := make(chan bool, 1)
	s.pendingRequests.Set(permission.ID, pendingRequest{req: permission, respCh: respCh})
	defer s.pendingRequests.Del(permission.ID)

	// Publish the request
	s.Publish(pubsub.CreatedEvent, permission)
	resolved := s.observe(ctx, permission)

	select {
	case <-ctx.Done():
		// The prompt is abandoned without a decision; tell subscribers
		// so the request they saw is not left open.
		s.clearEscalation(permission.ToolCallID)
		if _, ok := s.pendingRequests.Take(permission.ID); ok {
			s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
				RequestID:  permission.ID,
				SessionID:  opts.SessionID,
				ToolCallID: opts.ToolCallID,
				Cancelled:  true,
			})
			resolved(OutcomeCancelled)
			return false, ctx.Err()
		}
		// A decision won the race; resolve always delivers it.
		resolved(outcomeOf(<-respCh))
		return false, ctx.Err()
	case granted := <-respCh:
		resolved(outcomeOf(granted))
		if granted {
			promptGranted(ctx)
		}
		return granted, nil
	}
}

// observe reports the prompt to the observer and returns the function
// that reports its outcome. Both run on one goroutine so the observer
// always hears them in order, and outlive ctx so a cancelled turn still
// reports the cancellation.
func (s *permissionService) observe(ctx context.Context, req PermissionRequest) func(Outcome) {
	if s.observer == nil {
		return func(Outcome) {}
	}
	ctx = context.WithoutCancel(ctx)
	outcome := make(chan Outcome, 1)
	go func() {
		s.observer.PromptShown(ctx, req)
		s.observer.PromptResolved(ctx, req, <-outcome)
	}()
	return func(o Outcome) { outcome <- o }
}

func outcomeOf(granted bool) Outcome {
	if granted {
		return OutcomeGranted
	}
	return OutcomeDenied
}

// isApproved reports whether req needs no prompt, because its session is
// approved automatically or already granted it.
func (s *permissionService) isApproved(req PermissionRequest) bool {
	s.autoApproveSessionsMu.RLock()
	defer s.autoApproveSessionsMu.RUnlock()
	if s.autoApproveSessions[req.SessionID] {
		return true
	}
	_, granted := s.sessionPermissions.Get(permissionKeyFor(req))
	return granted
}

func (s *permissionService) notifyGranted(req PermissionRequest) {
	s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
		RequestID:  req.ID,
		SessionID:  req.SessionID,
		ToolCallID: req.ToolCallID,
		Granted:    true,
	})
}

// awaitTurn waits until no earlier request in the scope of sessionID is
// awaiting a decision, or ctx ends. The returned func lets the next one in.
func (s *permissionService) awaitTurn(ctx context.Context, sessionID string) (func(), error) {
	var key string
	if scope := s.scope.Load(); scope != nil {
		key = (*scope)(ctx, sessionID)
	}

	s.turnsMu.Lock()
	turn, ok := s.turns[key]
	if !ok {
		turn = semaphore.NewWeighted(1)
		s.turns[key] = turn
	}
	s.turnsMu.Unlock()

	if err := turn.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	return func() { turn.Release(1) }, nil
}

// ActiveRequests returns the requests that are currently awaiting a
// decision. An entry outlives the decision on its request (or the
// cancellation of its waiter) until Request returns, so a request is
// only reported while its ID is still registered in pendingRequests,
// i.e. while Grant/Deny can actually resolve it.
func (s *permissionService) ActiveRequests() []PermissionRequest {
	var active []PermissionRequest
	for req := range s.activeRequests.Seq() {
		if _, ok := s.pendingRequests.Get(req.ID); ok {
			active = append(active, req)
		}
	}
	return active
}

func (s *permissionService) SetSessionScope(scope SessionScope) {
	if scope == nil {
		s.scope.Store(nil)
		return
	}
	s.scope.Store(&scope)
}

func (s *permissionService) AutoApproveSession(sessionID string) {
	s.autoApproveSessionsMu.Lock()
	s.autoApproveSessions[sessionID] = true
	s.autoApproveSessionsMu.Unlock()
}

func (s *permissionService) InheritAutoApproval(parentSessionID, childSessionID string) {
	s.autoApproveSessionsMu.Lock()
	defer s.autoApproveSessionsMu.Unlock()
	if s.autoApproveSessions[parentSessionID] {
		s.autoApproveSessions[childSessionID] = true
	}
}

func (s *permissionService) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[PermissionNotification] {
	return s.notificationBroker.Subscribe(ctx)
}

func (s *permissionService) SetPermissionMode(mode PermissionMode) {
	s.modeMu.Lock()
	changed := s.mode != mode
	s.mode = mode
	s.modeMu.Unlock()
	if !changed {
		return
	}
	s.modeBroker.Publish(pubsub.UpdatedEvent, ModeChangedEvent{Mode: mode})
	// Switching to or from auto mode changes what should happen to the
	// prompts already open: entering auto mode lets the classifier answer
	// them, leaving it hands them back to the human.
	s.reevaluateOpenRequests()
}

// SetAllowedTools replaces the tools that never ask.
func (s *permissionService) SetAllowedTools(tools []string) {
	s.modeMu.Lock()
	defer s.modeMu.Unlock()
	s.allowedTools = tools
}

func (s *permissionService) SubscribeModeChanges(ctx context.Context) <-chan pubsub.Event[ModeChangedEvent] {
	return s.modeBroker.Subscribe(ctx)
}

func (s *permissionService) PermissionMode() PermissionMode {
	s.modeMu.RLock()
	defer s.modeMu.RUnlock()
	return s.mode
}

func NewPermissionService(workingDir string, allowedTools []string, observer PromptObserver) Service {
	decider, _ := observer.(PromptDecider)
	return &permissionService{
		Broker:              pubsub.NewBroker[PermissionRequest](),
		notificationBroker:  pubsub.NewBroker[PermissionNotification](),
		modeBroker:          pubsub.NewBroker[ModeChangedEvent](),
		workingDir:          workingDir,
		sessionPermissions:  csync.NewMap[PermissionKey, bool](),
		autoApproveSessions: make(map[string]bool),
		mode:                PermissionModeNormal,
		allowedTools:        allowedTools,
		pendingRequests:     csync.NewMap[string, pendingRequest](),
		observer:            observer,
		decider:             decider,
		turns:               make(map[string]*semaphore.Weighted),
		activeRequests:      csync.NewMap[string, PermissionRequest](),
		denialReasons:       csync.NewMap[string, string](),
		escalatedCalls:      csync.NewMap[string, bool](),
		escalationNotes:     csync.NewMap[string, string](),
	}
}
