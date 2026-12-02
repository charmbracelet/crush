package config

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func TestTUIKeybindingsFromJSON(t *testing.T) {
	t.Parallel()

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"tui":{"keybindings":{"commands":"cmd+shift+p"}}}}`), &cfg))
	require.Equal(t, "cmd+shift+p", cfg.Options.TUI.Keybindings["commands"])
}

func TestOptionsGetRequestTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		options  *Options
		expected time.Duration
	}{
		{
			name:     "nil options",
			options:  nil,
			expected: DefaultRequestTimeout,
		},
		{
			name:     "unset field",
			options:  &Options{},
			expected: DefaultRequestTimeout,
		},
		{
			name:     "disabled",
			options:  &Options{RequestTimeout: ptr(0)},
			expected: 0,
		},
		{
			name:     "negative disables too",
			options:  &Options{RequestTimeout: ptr(-1)},
			expected: 0,
		},
		{
			name:     "seconds to duration",
			options:  &Options{RequestTimeout: ptr(300)},
			expected: 5 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, tt.options.GetRequestTimeout())
		})
	}
}

func TestOptionsRequestTimeoutFromJSON(t *testing.T) {
	t.Parallel()

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"request_timeout":300}}`), &cfg))
	require.Equal(t, 300, *cfg.Options.RequestTimeout)
	require.Equal(t, 5*time.Minute, cfg.Options.GetRequestTimeout())
}

func TestOptionsGetCacheWarmingInterval(t *testing.T) {
	t.Parallel()

	require.Zero(t, (*Options)(nil).GetCacheWarmingInterval())
	require.Zero(t, (&Options{}).GetCacheWarmingInterval())
	require.Zero(t, (&Options{CacheWarmingInterval: ptr(60)}).GetCacheWarmingInterval())
	require.Equal(t, DefaultCacheWarmingInterval, (&Options{CacheWarming: true}).GetCacheWarmingInterval())
	require.Equal(t, DefaultCacheWarmingInterval, (&Options{CacheWarming: true, CacheWarmingInterval: ptr(0)}).GetCacheWarmingInterval())
	require.Equal(t, time.Minute, (&Options{CacheWarming: true, CacheWarmingInterval: ptr(60)}).GetCacheWarmingInterval())
}
