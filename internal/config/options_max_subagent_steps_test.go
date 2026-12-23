package config

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOptionsGetMaxSubagentSteps(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		options  *Options
		expected int
	}{
		{"nil options", nil, DefaultMaxSubagentSteps},
		{"unset", &Options{}, DefaultMaxSubagentSteps},
		{"zero means default", &Options{MaxSubagentSteps: ptr(0)}, DefaultMaxSubagentSteps},
		{"negative means default", &Options{MaxSubagentSteps: ptr(-5)}, DefaultMaxSubagentSteps},
		{"configured", &Options{MaxSubagentSteps: ptr(300)}, 300},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, tt.options.GetMaxSubagentSteps())
		})
	}
}

func TestOptionsMaxSubagentStepsFromJSON(t *testing.T) {
	t.Parallel()

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"max_subagent_steps":120}}`), &cfg))
	require.Equal(t, 120, cfg.Options.GetMaxSubagentSteps())
}
