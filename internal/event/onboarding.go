package event

import (
	"slices"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
)

type onboardingCapture func(claim func() bool, name string, props ...any)

// Onboarding follows a single interactive setup through the first successful
// turn. The UI owns the in-memory record. Disabled metrics use a nil receiver.
type Onboarding struct {
	record  onboardingRecord
	capture onboardingCapture
	store   onboardingStore

	active, activated                bool
	provider, method, source         string
	step, lastResult                 string
	entered, checking                time.Time
	sequence, choice, visit, attempt int
	submitted, failed                bool
}

// NewOnboarding starts an in-memory tracker with the given event sink.
func NewOnboarding(capture func(string, ...any)) *Onboarding {
	return &Onboarding{
		record: newOnboardingRecord(),
		capture: func(_ func() bool, name string, props ...any) {
			capture(name, props...)
		},
	}
}

// Never send identifiers chosen by a user or plugin.
func onboardingProvider(id string) string {
	switch id {
	case "", "ollama", "llamacpp", "lmstudio", "omlx", "litellm":
		return id
	case "bedrock-europe":
		return "bedrock"
	}
	if slices.Contains(catwalk.KnownProviders(), catwalk.InferenceProvider(id)) {
		return id
	}
	return "custom"
}

func (o *Onboarding) emit(name string, extra ...any) {
	o.emitIf(nil, name, extra...)
}

func (o *Onboarding) emitIf(claim func() bool, name string, extra ...any) {
	o.sequence++
	props := []any{
		"flow version", "provider first",
		"onboarding id", o.record.ID,
		"launch", o.record.Launch,
		"sequence", o.sequence,
		"seconds since start", int64(time.Since(o.record.Started).Seconds()),
	}
	if o.choice > 0 {
		props = append(props, "choice", o.choice)
	}
	if o.step != "" {
		props = append(props, "step", o.step, "visit", o.visit)
	}
	if o.attempt > 0 {
		props = append(props, "try", o.attempt)
	}
	if o.provider != "" {
		props = append(props, "provider", o.provider)
	}
	if o.method != "" {
		props = append(props, "method", o.method)
	}
	if o.source != "" {
		props = append(props, "credential source", o.source)
	}
	o.capture(claim, "crush onboarding "+name, append(props, extra...)...)
}

// Start counts exposure once per launch, including a resumed setup.
func (o *Onboarding) Start() {
	if o == nil || o.active || o.sequence > 0 || !o.record.Completed.IsZero() {
		return
	}
	o.active = true
	o.emit("started")
	o.Step("provider list")
}

// ProviderPick contains chooser metadata only. Search text, provider labels
// and credential hints can contain private data.
type ProviderPick struct {
	Position                  int
	Featured, Searched, Found bool
}

// Chosen records a confirmation, including a switch after going back.
func (o *Onboarding) Chosen(provider, method, source string, pick ProviderPick) {
	if o == nil || !o.active {
		return
	}
	section := "more"
	if pick.Featured {
		section = "featured"
	}
	elapsed := int64(time.Since(o.entered).Seconds())
	o.end("continued", "")
	o.choice++
	o.provider, o.method, o.source = onboardingProvider(provider), method, source
	o.attempt, o.submitted, o.lastResult = 0, false, ""
	o.emit("provider chosen", "section", section, "position", pick.Position,
		"searched", pick.Searched, "credential found", pick.Found,
		"seconds since chooser shown", elapsed)
}

func (o *Onboarding) end(outcome, next string) {
	if o.step == "" {
		return
	}
	// A failed probe returns the user to the entry field. Inconclusive
	// probes that allow setup to proceed are still a completed step.
	retryKey := o.step == "key verification" && next == "key entry"
	if (o.failed || retryKey) && outcome == "continued" {
		outcome = "failed"
	}
	o.emit("step ended", "outcome", outcome, "next step", next,
		"duration in seconds", int64(time.Since(o.entered).Seconds()))
	o.step, o.failed = "", false
}

// Step is idempotent while the same visit is visible.
func (o *Onboarding) Step(step string) {
	if o == nil || !o.active || o.step == step {
		return
	}
	o.end("continued", step)
	if step == "provider list" {
		o.provider, o.method, o.source = "", "", ""
		o.attempt, o.submitted, o.lastResult = 0, false, ""
	}
	o.visit++
	o.step, o.entered = step, time.Now()
	o.emit("step entered")
}

// Back ends the current visit. The restored screen starts its own visit.
func (o *Onboarding) Back() {
	if o == nil || !o.active {
		return
	}
	o.end("back", "")
}

// Method starts a visit with the authentication path actually selected.
func (o *Onboarding) Method(method, source, step string) {
	if o == nil || !o.active {
		return
	}
	if o.step == step && o.method == method && o.source == source {
		return
	}
	outcome := "continued"
	if o.method != "" && method != "" && o.method != method {
		outcome = "switched"
		o.submitted, o.lastResult = false, ""
	}
	o.end(outcome, step)
	o.method, o.source = method, source
	if step == "key verification" || step == "oauth initializing" {
		o.attempt++
	}
	o.Step(step)
}

// CheckStarted counts a submitted key or an automatic verification.
func (o *Onboarding) CheckStarted(source string) {
	if o == nil || !o.active || !o.checking.IsZero() {
		return
	}
	o.Method("api key", source, "key verification")
	o.checking, o.submitted, o.lastResult = time.Now(), true, ""
	o.emit("credential check started")
}

// CheckFinished records one definitive or inconclusive result per probe.
func (o *Onboarding) CheckFinished(kind, result, reason string) {
	if o == nil || !o.active || o.checking.IsZero() {
		return
	}
	o.emit("credential check finished", "check kind", kind, "result", result,
		"reason", reason, "duration in seconds", int64(time.Since(o.checking).Seconds()))
	o.checking, o.lastResult = time.Time{}, result
}

// BeginOAuth opens a new sign-in attempt.
func (o *Onboarding) BeginOAuth(flow string) {
	if o == nil || !o.active {
		return
	}
	o.Method("oauth "+flow, "entered", "oauth initializing")
}

// OAuth records milestones, never codes, URLs or poll ticks.
func (o *Onboarding) OAuth(action string) {
	if o == nil || !o.active {
		return
	}
	switch action {
	case "manual submitted", "browser requested":
		o.submitted = true
	case "granted", "denied", "expired", "exchange failed":
		o.lastResult = action
	}
	o.emit("oauth action", "flow", strings.TrimPrefix(o.method, "oauth "), "action", action)
}

// Failed accepts only fixed categories from the setup operation.
func (o *Onboarding) Failed(operation, reason string, retryable bool) {
	if o == nil || !o.active {
		return
	}
	o.failed = true
	o.reportFailure(operation, reason, retryable)
}

// InlineError keeps the current visit open for a correction.
func (o *Onboarding) InlineError(operation, reason string) {
	if o == nil || !o.active {
		return
	}
	o.reportFailure(operation, reason, true)
}

func (o *Onboarding) reportFailure(operation, reason string, retryable bool) {
	o.lastResult = reason
	o.emit("failed", "operation", operation, "reason", reason, "retryable", retryable)
}

// Exited records an observed quit, leaving the journey open for a relaunch.
func (o *Onboarding) Exited() {
	if o == nil || !o.active {
		return
	}
	o.CheckFinished("", "cancelled", "")
	last := o.step
	o.end("quit", "")
	o.emit("exited", "last step", last, "submitted", o.submitted, "last result", o.lastResult)
	o.active = false
}

// Completed requires a usable selection and an initialized agent.
func (o *Onboarding) Completed(via string) {
	if o == nil || o.record.ID == "" || !o.record.Completed.IsZero() || (!o.active && via != "external") {
		return
	}
	o.end("continued", "")
	o.record.Completed, o.active = time.Now(), false
	o.emitIf(o.store.complete(o.record.Completed), "completed", "via", via,
		"duration in seconds", int64(o.record.Completed.Sub(o.record.Started).Seconds()))
}

// AwaitingResponse remains true after a failed or cancelled turn.
func (o *Onboarding) AwaitingResponse() bool {
	return o != nil && !o.activated && !o.record.Completed.IsZero() && time.Since(o.record.Started) < onboardingLifetime
}

// PromptSent returns a completion callback bound to this turn. Different
// sessions can submit prompts concurrently and finish in either order.
func (o *Onboarding) PromptSent(provider, method string) func(outcome, reason string) {
	if !o.AwaitingResponse() {
		return nil
	}
	id := onboardingProvider(provider)
	if id == "" {
		id = o.provider
	}
	if id == o.provider && (method == "" || method == "oauth" && strings.HasPrefix(o.method, "oauth ")) {
		method = o.method
	}
	source := o.source
	if id != o.provider || method != o.method {
		source = ""
	}
	first := !o.record.PromptSent
	if first {
		o.record.PromptSent = true
		o.provider, o.method, o.source = id, method, source
		o.emitIf(o.store.prompt, "first prompt sent",
			"seconds since onboarding completed", int64(time.Since(o.record.Completed).Seconds()))
	}
	finished := false
	return func(outcome, reason string) {
		// A second session can succeed before the first turn finishes.
		if finished || time.Since(o.record.Started) >= onboardingLifetime || o.activated && !first {
			return
		}
		finished = true
		o.provider, o.method, o.source = id, method, source
		if first {
			o.emitIf(o.store.firstTurn, "first turn finished", "outcome", outcome, "reason", reason)
		}
		if outcome == "done" && !o.activated {
			o.emitIf(o.store.success, "first successful response")
			o.activated = true
		}
	}
}
