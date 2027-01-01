package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"io"

	"charm.land/fantasy/v2"
)

const (
	loopDetectionWindowSize = 10
	loopDetectionMaxRepeats = 5
)

// hasRepeatedToolCalls checks whether the agent is stuck in a loop by looking
// at recent steps. It examines the last windowSize steps and returns true if
// any tool-call signature appears more than maxRepeats times.
func hasRepeatedToolCalls(steps []StepResult, windowSize, maxRepeats int) bool {
	if len(steps) < windowSize {
		return false
	}

	window := steps[len(steps)-windowSize:]
	counts := make(map[string]int)

	for _, step := range window {
		sig := getToolInteractionSignature(step)
		if sig == "" {
			continue
		}
		counts[sig]++
		if counts[sig] > maxRepeats {
			return true
		}
	}

	return false
}

// getToolInteractionSignature computes a hash signature for the tool
// interactions in a single step. It pairs tool calls with their results
// (matched by call ID) and returns a hex-encoded SHA-256 hash. If the step
// contains no tool calls, it returns "".
func getToolInteractionSignature(step StepResult) string {
	toolCalls := step.ToolCalls
	if len(toolCalls) == 0 {
		return ""
	}

	resultsByID := make(map[string]fantasy.ToolResult, len(step.ToolResults))
	for _, tr := range step.ToolResults {
		resultsByID[tr.CallID] = tr
	}

	h := sha256.New()
	for _, tc := range toolCalls {
		output := ""
		if tr, ok := resultsByID[tc.ID]; ok {
			output = toolResultOutputString(tr)
		}
		io.WriteString(h, tc.Name)
		io.WriteString(h, "\x00")
		h.Write(tc.Input)
		io.WriteString(h, "\x00")
		io.WriteString(h, output)
		io.WriteString(h, "\x00")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// toolResultOutputString converts a ToolResult to a stable string
// representation for signature comparison.
func toolResultOutputString(result fantasy.ToolResult) string {
	var out string
	for _, part := range result.Parts {
		switch part.Kind {
		case fantasy.PartText:
			out += part.Text
		case fantasy.PartFile:
			if part.File != nil {
				out += string(part.File.Data)
			}
		}
	}
	return out
}
