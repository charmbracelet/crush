package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPickEffort(t *testing.T) {
	t.Parallel()

	levels := []string{"low", "medium", "high"}

	tests := []struct {
		name       string
		levels     []string
		candidates []string
		want       string
	}{
		{name: "no levels", levels: nil, candidates: []string{"high"}, want: ""},
		{name: "preferred declared level", levels: levels, candidates: []string{"high", "low"}, want: "high"},
		{name: "skips empty", levels: levels, candidates: []string{"", "medium"}, want: "medium"},
		{name: "skips made-up level", levels: levels, candidates: []string{"made-up", "low"}, want: "low"},
		{name: "nothing declared falls back to first", levels: levels, candidates: []string{"made-up"}, want: "low"},
		{name: "no candidates falls back to first", levels: levels, want: "low"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, pickEffort(tt.levels, tt.candidates...))
		})
	}
}

func TestDefaultKeyMapHasEffort(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	require.Equal(t, []string{"ctrl+shift+e"}, km.Effort.Keys())
}

func TestRememberReasoningEffort(t *testing.T) {
	t.Parallel()

	ui := newTestUIWithConfig(t, nil)
	ui.rememberReasoningEffort(config.SelectedModelTypeLarge, "high")
	require.Equal(t, "high", ui.lastReasoningEffort[config.SelectedModelTypeLarge])

	ui.rememberReasoningEffort(config.SelectedModelTypeLarge, "")
	require.Equal(t, "high", ui.lastReasoningEffort[config.SelectedModelTypeLarge], "empty effort must not clear the memory")

	ui.rememberReasoningEffort(config.SelectedModelTypeSmall, "low")
	require.Equal(t, "low", ui.lastReasoningEffort[config.SelectedModelTypeSmall])
}
