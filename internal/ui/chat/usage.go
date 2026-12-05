package chat

import (
	"fmt"
	"time"

	"github.com/charmbracelet/crush/internal/message"
)

// cacheReuseDropThreshold is the minimum cached-token count a step must
// carry before a drop in reuse is treated as a likely cache bust. Small
// prompts legitimately cache few tokens, so ignoring them avoids noisy
// warnings.
const cacheReuseDropThreshold int64 = 1024

// UsageStep is one assistant step's token usage, as shown in the per-step
// token table beneath the assistant footer.
type UsageStep struct {
	New    int64
	Cached int64
	Total  int64
	Reason message.FinishReason
}

// usageSteps projects a turn's finish records into table rows. It returns
// nil when no step reported token usage, so old turns do not render an
// empty table. A total of zero falls back to the sum of the individual
// counters, matching the footer's token math.
func usageSteps(finishes []message.Finish) []UsageStep {
	if len(finishes) == 0 {
		return nil
	}
	steps := make([]UsageStep, 0, len(finishes))
	var anyTokens bool
	for _, f := range finishes {
		total := f.TotalTokens
		if total <= 0 {
			total = f.InputTokens + f.CachedTokens + f.OutputTokens
		}
		if total > 0 {
			anyTokens = true
		}
		steps = append(steps, UsageStep{
			New:    f.InputTokens,
			Cached: f.CachedTokens,
			Total:  total,
			Reason: f.Reason,
		})
	}
	if !anyTokens {
		return nil
	}
	return steps
}

// usageTotal sums the total tokens recorded for every step.
func usageTotal(steps []UsageStep) int64 {
	var total int64
	for _, step := range steps {
		total += step.Total
	}
	return total
}

// usageSummary formats the compact summary row shown under the footer, for
// example: "Tokens: 3 steps · latest: 1.2K new · 800 cached · 5.4K total".
// It returns an empty string when there are no steps to summarize.
func usageSummary(steps []UsageStep) string {
	if len(steps) == 0 {
		return ""
	}
	latest := steps[len(steps)-1]
	return fmt.Sprintf(
		"Tokens: %d %s · latest: %s new · %s cached · %s total",
		len(steps),
		pluralizeSteps(len(steps)),
		formatTokenCount(latest.New),
		formatTokenCount(latest.Cached),
		formatTokenCount(usageTotal(steps)),
	)
}

// cacheReuseDrop reports whether cached-context reuse fell sharply from one
// step to the next, which usually means the prompt cache was invalidated.
func cacheReuseDrop(steps []UsageStep) bool {
	for i := 1; i < len(steps); i++ {
		prev, cur := steps[i-1], steps[i]
		if prev.Cached < cacheReuseDropThreshold || cur.Total <= 0 {
			continue
		}
		if cur.Cached*2 < prev.Cached {
			return true
		}
	}
	return false
}

// tokensPerSecond formats an output-token rate. It reports false when the
// step has no output tokens or no duration to divide by.
func tokensPerSecond(output int64, duration time.Duration) (string, bool) {
	if output <= 0 || duration <= 0 {
		return "", false
	}
	rate := float64(output) / duration.Seconds()
	if rate <= 0 {
		return "", false
	}
	if rate >= 10 {
		return fmt.Sprintf("%.0f tok/s", rate), true
	}
	return fmt.Sprintf("%.1f tok/s", rate), true
}

// turnDuration is the elapsed time from the user prompt to the finish.
func turnDuration(f *message.Finish, lastUserMessageTime time.Time) time.Duration {
	if f == nil {
		return 0
	}
	return time.Unix(f.Time, 0).Sub(lastUserMessageTime)
}

// pluralizeSteps returns the singular or plural noun for a step count.
func pluralizeSteps(n int) string {
	if n == 1 {
		return "step"
	}
	return "steps"
}
