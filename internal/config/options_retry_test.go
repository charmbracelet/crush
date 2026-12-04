package config

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOptionsRetryDefaults(t *testing.T) {
	t.Parallel()

	var options Options
	require.Equal(t, 0, options.GetRetryMaxAttempts())
	require.Equal(t, 2*time.Second, options.GetRetryInitialDelay())
	require.Equal(t, 30*time.Second, options.GetRetryMaxDelay())
}

func TestOptionsRetryValues(t *testing.T) {
	t.Parallel()

	attempts, initial, ceiling := 5, 1, 60
	options := Options{
		RetryMaxAttempts:  &attempts,
		RetryInitialDelay: &initial,
		RetryMaxDelay:     &ceiling,
	}
	require.Equal(t, 5, options.GetRetryMaxAttempts())
	require.Equal(t, time.Second, options.GetRetryInitialDelay())
	require.Equal(t, time.Minute, options.GetRetryMaxDelay())
}

func TestOptionsRetryNonPositive(t *testing.T) {
	t.Parallel()

	attempts, initial, ceiling := -1, 0, -1
	options := Options{
		RetryMaxAttempts:  &attempts,
		RetryInitialDelay: &initial,
		RetryMaxDelay:     &ceiling,
	}
	require.Equal(t, 0, options.GetRetryMaxAttempts(), "negative attempts mean unlimited")
	require.Equal(t, DefaultRetryInitialDelay, options.GetRetryInitialDelay())
	require.Equal(t, DefaultRetryMaxDelay, options.GetRetryMaxDelay())
}

func TestOptionsRetryFromJSON(t *testing.T) {
	t.Parallel()

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"retry_max_attempts":4,"retry_initial_delay":3,"retry_max_delay":45}}`), &cfg))
	require.Equal(t, 4, cfg.Options.GetRetryMaxAttempts())
	require.Equal(t, 3*time.Second, cfg.Options.GetRetryInitialDelay())
	require.Equal(t, 45*time.Second, cfg.Options.GetRetryMaxDelay())
}
