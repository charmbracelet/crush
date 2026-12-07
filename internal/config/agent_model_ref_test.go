package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseModelRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		provider string
		model    string
		effort   string
		wantErr  bool
	}{
		{
			name:     "provider and model",
			input:    "anthropic/claude",
			provider: "anthropic",
			model:    "claude",
		},
		{
			name:     "with effort",
			input:    "anthropic/claude#high",
			provider: "anthropic",
			model:    "claude",
			effort:   "high",
		},
		{
			name:     "model with extra slash splits on first",
			input:    "openrouter/anthropic/claude-3",
			provider: "openrouter",
			model:    "anthropic/claude-3",
		},
		{
			name:     "model with slash and effort",
			input:    "openrouter/anthropic/claude-3#low",
			provider: "openrouter",
			model:    "anthropic/claude-3",
			effort:   "low",
		},
		{
			name:     "effort splits on first hash",
			input:    "anthropic/claude#high#extra",
			provider: "anthropic",
			model:    "claude",
			effort:   "high#extra",
		},
		{
			name:    "missing slash",
			input:   "anthropic",
			wantErr: true,
		},
		{
			name:    "empty input",
			input:   "",
			wantErr: true,
		},
		{
			name:    "empty provider",
			input:   "/claude",
			wantErr: true,
		},
		{
			name:    "empty model",
			input:   "anthropic/",
			wantErr: true,
		},
		{
			name:    "empty model with effort",
			input:   "anthropic/#high",
			wantErr: true,
		},
		{
			name:    "trailing hash",
			input:   "anthropic/claude#",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider, model, effort, err := ParseModelRef(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.provider, provider)
			require.Equal(t, tt.model, model)
			require.Equal(t, tt.effort, effort)
		})
	}
}
