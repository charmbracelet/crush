package event

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type capturedEvent struct {
	name  string
	props map[string]any
}

type captures []capturedEvent

func (c *captures) record(name string, args ...any) {
	*c = append(*c, capturedEvent{name, pairsToProps(args...)})
}

func (c *captures) recordIf(claim func() bool, name string, args ...any) {
	if claim == nil || claim() {
		c.record(name, args...)
	}
}

func (c captures) matching(suffix string) []map[string]any {
	var out []map[string]any
	for _, e := range c {
		if e.name == "crush onboarding "+suffix {
			out = append(out, e.props)
		}
	}
	return out
}

func TestOnboardingOptOut(t *testing.T) {
	dir := t.TempDir()
	require.False(t, started.Load())
	o := OpenOnboarding(dir, true, "", "")
	require.Nil(t, o)
	o.Start()
	o.Chosen("custom", "", "", ProviderPick{})
	o.Step("auth method")
	o.BeginOAuth("device")
	o.OAuth("code displayed")
	o.CheckStarted("entered")
	o.CheckFinished("remote", "accepted", "")
	o.Failed("credential save", "write", true)
	o.Completed("picker")
	require.Nil(t, o.PromptSent("custom", "api key"))
	o.Exited()
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestOnboardingRetryAndSwitch(t *testing.T) {
	t.Parallel()
	var got captures
	o := NewOnboarding(got.record)
	o.Start()
	o.Start()
	o.Step("provider list")
	o.Chosen("private-provider", "api key", "environment", ProviderPick{Position: 1, Found: true})
	o.CheckStarted("environment")
	o.CheckFinished("remote", "rejected", "invalid credential")
	o.CheckFinished("remote", "rejected", "invalid credential")
	o.Step("key entry")
	o.CheckStarted("entered")
	o.CheckFinished("remote", "inconclusive", "timeout")
	o.Step("key entry")
	o.BeginOAuth("browser")
	o.OAuth("granted")
	o.Step("saving")
	o.Step("agent startup")
	o.Completed("picker")
	o.Completed("picker")
	o.Exited()
	o.Step("key entry")

	require.NotContains(t, fmt.Sprint(got), "private-provider")
	require.Len(t, got.matching("started"), 1)
	require.Len(t, got.matching("completed"), 1)
	require.Empty(t, got.matching("exited"))
	require.Len(t, got.matching("credential check started"), 2)
	checks := got.matching("credential check finished")
	require.Len(t, checks, 2)
	require.Equal(t, "environment", checks[0]["credential source"])
	require.Equal(t, "rejected", checks[0]["result"])
	require.Equal(t, "entered", checks[1]["credential source"])
	require.Equal(t, "inconclusive", checks[1]["result"])
	require.Equal(t, 2, checks[1]["try"])
	require.Equal(t, "oauth browser", got.matching("completed")[0]["method"])
	require.Equal(t, "custom", got.matching("completed")[0]["provider"])
	entered, ended := got.matching("step entered"), got.matching("step ended")
	require.Len(t, ended, len(entered))
	for i, step := range entered {
		require.Equal(t, i+1, step["visit"])
		require.Equal(t, step["step"], ended[i]["step"])
		require.Equal(t, step["try"], ended[i]["try"])
	}
	require.Equal(t, "failed", ended[1]["outcome"])
	require.Equal(t, "failed", ended[3]["outcome"])
	require.Equal(t, "switched", ended[4]["outcome"])
	for i, e := range got {
		require.Equal(t, i+1, e.props["sequence"])
		require.Equal(t, got[0].props["onboarding id"], e.props["onboarding id"])
	}
}

func TestOnboardingCorrection(t *testing.T) {
	t.Parallel()
	var got captures
	o := NewOnboarding(got.record)
	o.Start()
	o.Chosen("azure", "", "", ProviderPick{})
	o.Method("api key", "", "azure endpoint")
	o.InlineError("cloud configuration", "invalid endpoint")
	o.Step("cloud configuration")
	o.Failed("cloud configuration", "unavailable", true)
	o.Step("azure endpoint")
	require.Len(t, got.matching("failed"), 2)
	ended := got.matching("step ended")
	require.Len(t, ended, 3)
	require.Equal(t, "continued", ended[1]["outcome"])
	require.Equal(t, "failed", ended[2]["outcome"])
}

func TestOnboardingAcrossLaunches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "onboarding.json")
	var got captures
	open := func(show bool) *Onboarding {
		return openOnboarding(dir, show, "openai", "oauth", got.recordIf)
	}
	o := open(true)
	o.Start()
	o.Chosen("openai", "", "", ProviderPick{Featured: true})
	o.Method("api key", "entered", "key entry")
	o.Exited()
	o.Exited()
	require.Len(t, got.matching("exited"), 1)
	require.Equal(t, false, got.matching("exited")[0]["submitted"])
	require.Empty(t, got.matching("credential check started"))
	o = open(true)
	o.Start()
	o.Chosen("openai", "", "", ProviderPick{Featured: true})
	o.CheckStarted("entered")
	o.Exited()
	require.Equal(t, "cancelled", got.matching("credential check finished")[0]["result"])
	require.Equal(t, "key verification", got.matching("exited")[1]["last step"])

	o = open(false)
	o.Completed("external")
	o.Completed("external")
	require.Equal(t, 3, got.matching("completed")[0]["launch"])
	require.Len(t, got.matching("completed"), 1)
	require.Equal(t, "external", got.matching("completed")[0]["via"])
	o.PromptSent("openai", "oauth")("error", "auth")
	require.True(t, o.AwaitingResponse())
	o = open(false)
	require.True(t, o.AwaitingResponse())
	done := o.PromptSent("openai", "oauth")
	done("done", "")
	done("done", "")
	require.False(t, o.AwaitingResponse())
	require.Nil(t, open(false))
	require.Len(t, got.matching("first prompt sent"), 1)
	require.Len(t, got.matching("first turn finished"), 1)
	require.Len(t, got.matching("first successful response"), 1)
	require.Equal(t, "crush first launch", got[0].name)
	for _, e := range got[1:] {
		require.Equal(t, got[1].props["onboarding id"], e.props["onboarding id"])
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.JSONEq(t, "{}", string(data))
}

func TestOnboardingConcurrentLaunches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var got captures
	open := func(show bool) *Onboarding {
		return openOnboarding(dir, show, "openai", "oauth", got.recordIf)
	}

	a, b := open(true), open(true)
	a.Start()
	b.Start()
	require.Equal(t, a.record.ID, b.record.ID)
	require.Equal(t, a.record.Launch+1, b.record.Launch)
	a.Completed("picker")
	b.Completed("picker")

	// Both windows sent a prompt. The second gets a response while
	// the first is still waiting. Each milestone belongs to its winner.
	first := a.PromptSent("openai", "oauth")
	second := b.PromptSent("anthropic", "api key")
	second("done", "")
	first("done", "")
	require.Nil(t, open(false))
	for _, event := range []string{"completed", "first prompt sent", "first turn finished", "first successful response"} {
		require.Len(t, got.matching(event), 1, event)
	}
	require.Equal(t, "openai", got.matching("first turn finished")[0]["provider"])
	require.Equal(t, "anthropic", got.matching("first successful response")[0]["provider"])
}

func TestOnboardingDelayedClaims(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var got captures
	var pending []func()
	slow := openOnboarding(dir, true, "", "", func(claim func() bool, name string, props ...any) {
		pending = append(pending, func() { got.recordIf(claim, name, props...) })
	})
	slow.Start()
	slow.Completed("picker")
	slow.PromptSent("openai", "api key")("done", "")

	// Another process finishes before the first uploader drains its queue.
	fast := openOnboarding(dir, true, "", "", got.recordIf)
	require.Equal(t, slow.record.ID, fast.record.ID)
	fast.Start()
	fast.Completed("picker")
	fast.PromptSent("anthropic", "api key")("done", "")
	for _, capture := range pending {
		capture()
	}
	first := 0
	for _, e := range got {
		if e.name == "crush first launch" {
			first++
		}
	}
	require.Equal(t, 1, first)
	for _, name := range []string{"completed", "first prompt sent", "first turn finished", "first successful response"} {
		rows := got.matching(name)
		require.Len(t, rows, 1, name)
		require.Equal(t, fast.record.Launch, rows[0]["launch"])
	}
	require.Nil(t, openOnboarding(dir, false, "", "", got.recordIf))
}

func TestOnboardingExpiryAndBypass(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var got captures
	open := func(show bool) *Onboarding {
		return openOnboarding(dir, show, "", "configured", got.recordIf)
	}
	require.Nil(t, open(false))
	require.Nil(t, open(false))
	require.Len(t, got, 1)
	require.Equal(t, false, got[0].props["onboarding shown"])
	o := open(true)
	o.Start()
	require.True(t, updateOnboarding(filepath.Join(dir, "onboarding.json"), func(r *onboardingRecord, _ bool) bool {
		r.Started = time.Now().Add(-8 * 24 * time.Hour)
		return true
	}))
	require.Nil(t, open(false))
	next := open(true)
	require.NotEqual(t, o.record.ID, next.record.ID)
	require.Equal(t, 1, next.record.Launch)
}

func TestOnboardingStateNeverCapturesArbitraryIDs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "onboarding.json")
	data := fmt.Sprintf(`{"id":"private","launch":1,"started":%q}`, time.Now().UTC().Format(time.RFC3339))
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	var got captures
	o := openOnboarding(dir, true, "", "", got.recordIf)
	o.Start()
	require.NotContains(t, fmt.Sprint(got), "private")
	require.Equal(t, 1, got[0].props["launch"])
}
