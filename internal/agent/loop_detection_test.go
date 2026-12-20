package agent

import (
	"fmt"
	"testing"

	"charm.land/fantasy/v2"
)

// makeStep creates a StepResult with the given tool calls and results.
func makeStep(calls []fantasy.ToolCall, results []fantasy.ToolResult) StepResult {
	return StepResult{
		ToolCalls:   calls,
		ToolResults: results,
	}
}

// makeToolStep creates a step with a single tool call and matching text result.
func makeToolStep(name, input, output string) StepResult {
	callID := fmt.Sprintf("call_%s_%s", name, input)
	call := fantasy.ToolCall{ID: callID, Name: name, Input: []byte(input)}
	return makeStep(
		[]fantasy.ToolCall{call},
		[]fantasy.ToolResult{{
			CallID: callID,
			Name:   name,
			Parts:  []fantasy.Part{fantasy.TextPart(output)},
		}},
	)
}

// makeEmptyStep creates a step with no tool calls (e.g. a text-only response).
func makeEmptyStep() StepResult {
	return StepResult{
		Response: fantasy.Response{
			Message: fantasy.Assistant("thinking..."),
		},
	}
}

func TestHasRepeatedToolCalls(t *testing.T) {
	t.Run("no steps", func(t *testing.T) {
		result := hasRepeatedToolCalls(nil, 10, 5)
		if result {
			t.Error("expected false for empty steps")
		}
	})

	t.Run("fewer steps than window", func(t *testing.T) {
		steps := make([]StepResult, 5)
		for i := range steps {
			steps[i] = makeToolStep("read", `{"file":"a.go"}`, "content")
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if result {
			t.Error("expected false when fewer steps than window size")
		}
	})

	t.Run("all different signatures", func(t *testing.T) {
		steps := make([]StepResult, 10)
		for i := range steps {
			steps[i] = makeToolStep("tool", fmt.Sprintf(`{"i":%d}`, i), fmt.Sprintf("result-%d", i))
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if result {
			t.Error("expected false when all signatures are different")
		}
	})

	t.Run("exact repeat at threshold not detected", func(t *testing.T) {
		// maxRepeats=5 means > 5 is needed, so exactly 5 should return false
		steps := make([]StepResult, 10)
		for i := range 5 {
			steps[i] = makeToolStep("read", `{"file":"a.go"}`, "content")
		}
		for i := 5; i < 10; i++ {
			steps[i] = makeToolStep("tool", fmt.Sprintf(`{"i":%d}`, i), fmt.Sprintf("result-%d", i))
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if result {
			t.Error("expected false when count equals maxRepeats (threshold is >)")
		}
	})

	t.Run("loop detected", func(t *testing.T) {
		// 6 identical steps in a window of 10 with maxRepeats=5 → detected
		steps := make([]StepResult, 10)
		for i := range 6 {
			steps[i] = makeToolStep("read", `{"file":"a.go"}`, "content")
		}
		for i := 6; i < 10; i++ {
			steps[i] = makeToolStep("tool", fmt.Sprintf(`{"i":%d}`, i), fmt.Sprintf("result-%d", i))
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if !result {
			t.Error("expected true when same signature appears more than maxRepeats times")
		}
	})

	t.Run("steps without tool calls are skipped", func(t *testing.T) {
		// Mix of tool steps and empty steps — empty ones should not affect counts
		steps := make([]StepResult, 10)
		for i := range 4 {
			steps[i] = makeToolStep("read", `{"file":"a.go"}`, "content")
		}
		for i := 4; i < 8; i++ {
			steps[i] = makeEmptyStep()
		}
		for i := 8; i < 10; i++ {
			steps[i] = makeToolStep("write", `{"file":"b.go"}`, "ok")
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if result {
			t.Error("expected false: only 4 repeated tool calls, empty steps should be skipped")
		}
	})

	t.Run("multiple different patterns alternating", func(t *testing.T) {
		// Two patterns alternating: each appears 5 times — not above threshold
		steps := make([]StepResult, 10)
		for i := range steps {
			if i%2 == 0 {
				steps[i] = makeToolStep("read", `{"file":"a.go"}`, "content-a")
			} else {
				steps[i] = makeToolStep("write", `{"file":"b.go"}`, "content-b")
			}
		}
		result := hasRepeatedToolCalls(steps, 10, 5)
		if result {
			t.Error("expected false: two patterns each appearing 5 times (not > 5)")
		}
	})
}

func TestGetToolInteractionSignature(t *testing.T) {
	t.Run("empty content returns empty string", func(t *testing.T) {
		sig := getToolInteractionSignature(StepResult{})
		if sig != "" {
			t.Errorf("expected empty string, got %q", sig)
		}
	})

	t.Run("text only content returns empty string", func(t *testing.T) {
		step := StepResult{
			Response: fantasy.Response{Message: fantasy.Assistant("hello")},
		}
		sig := getToolInteractionSignature(step)
		if sig != "" {
			t.Errorf("expected empty string, got %q", sig)
		}
	})

	t.Run("tool call with result produces signature", func(t *testing.T) {
		step := StepResult{
			ToolCalls: []fantasy.ToolCall{{ID: "1", Name: "read", Input: []byte(`{"file":"a.go"}`)}},
			ToolResults: []fantasy.ToolResult{{
				CallID: "1",
				Name:   "read",
				Parts:  []fantasy.Part{fantasy.TextPart("content")},
			}},
		}
		sig := getToolInteractionSignature(step)
		if sig == "" {
			t.Error("expected non-empty signature")
		}
	})

	t.Run("same interactions produce same signature", func(t *testing.T) {
		step1 := StepResult{
			ToolCalls: []fantasy.ToolCall{{ID: "1", Name: "read", Input: []byte(`{"file":"a.go"}`)}},
			ToolResults: []fantasy.ToolResult{{
				CallID: "1",
				Name:   "read",
				Parts:  []fantasy.Part{fantasy.TextPart("content")},
			}},
		}
		step2 := StepResult{
			ToolCalls: []fantasy.ToolCall{{ID: "2", Name: "read", Input: []byte(`{"file":"a.go"}`)}},
			ToolResults: []fantasy.ToolResult{{
				CallID: "2",
				Name:   "read",
				Parts:  []fantasy.Part{fantasy.TextPart("content")},
			}},
		}
		sig1 := getToolInteractionSignature(step1)
		sig2 := getToolInteractionSignature(step2)
		if sig1 != sig2 {
			t.Errorf("expected same signature for same interactions, got %q and %q", sig1, sig2)
		}
	})

	t.Run("different inputs produce different signatures", func(t *testing.T) {
		step1 := StepResult{
			ToolCalls: []fantasy.ToolCall{{ID: "1", Name: "read", Input: []byte(`{"file":"a.go"}`)}},
			ToolResults: []fantasy.ToolResult{{
				CallID: "1",
				Name:   "read",
				Parts:  []fantasy.Part{fantasy.TextPart("content")},
			}},
		}
		step2 := StepResult{
			ToolCalls: []fantasy.ToolCall{{ID: "1", Name: "read", Input: []byte(`{"file":"b.go"}`)}},
			ToolResults: []fantasy.ToolResult{{
				CallID: "1",
				Name:   "read",
				Parts:  []fantasy.Part{fantasy.TextPart("content")},
			}},
		}
		sig1 := getToolInteractionSignature(step1)
		sig2 := getToolInteractionSignature(step2)
		if sig1 == sig2 {
			t.Error("expected different signatures for different inputs")
		}
	})
}
