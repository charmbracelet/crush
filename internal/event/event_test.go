//go:build !notelemetry

package event

// These tests verify that the Error function correctly handles various
// scenarios. These tests will not log anything.

import (
	"reflect"
	"testing"
	"time"

	"github.com/posthog/posthog-go"
	"github.com/stretchr/testify/require"
)

func TestSetNonInteractive(t *testing.T) {
	originalNonInteractive := baseProps[nonInteractiveAttrName]
	originalNonInteractiveNested := baseProps[nonInteractiveNestedAttrName]
	t.Cleanup(func() {
		baseProps = baseProps.
			Set(nonInteractiveAttrName, originalNonInteractive).
			Set(nonInteractiveNestedAttrName, originalNonInteractiveNested)
	})

	tests := []struct {
		name                     string
		nonInteractive           bool
		crush                    string
		wantNonInteractiveNested bool
	}{
		{
			name: "interactive direct invocation",
		},
		{
			name:           "non-interactive direct invocation",
			nonInteractive: true,
		},
		{
			name:  "interactive nested invocation",
			crush: "1",
		},
		{
			name:                     "non-interactive nested invocation",
			nonInteractive:           true,
			crush:                    "1",
			wantNonInteractiveNested: true,
		},
		{
			name:           "non-interactive invocation with unrecognized marker",
			nonInteractive: true,
			crush:          "0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CRUSH", tt.crush)
			SetNonInteractive(tt.nonInteractive)

			if got := baseProps[nonInteractiveAttrName]; got != tt.nonInteractive {
				t.Errorf("%s = %v, want %v", nonInteractiveAttrName, got, tt.nonInteractive)
			}
			if got := baseProps[nonInteractiveNestedAttrName]; got != tt.wantNonInteractiveNested {
				t.Errorf("%s = %v, want %v", nonInteractiveNestedAttrName, got, tt.wantNonInteractiveNested)
			}
		})
	}
}

func TestError(t *testing.T) {
	t.Run("nil client does not panic", func(t *testing.T) {
		// When the PostHog client is not initialized, Error must return
		// early instead of panicking. These calls cover a plain message,
		// nil, an error value, and extra key-value properties.
		originalClient := client
		t.Cleanup(func() {
			client = originalClient
		})

		client = nil
		Error("test error", "key", "value")
		Error(nil)
		Error("some error")
		Error(newDefaultTestError("runtime error"), "key", "value")
		Error(
			"test error",
			"type", "test",
			"severity", "high",
			"source", "unit-test",
		)
	})
}

func TestPairsToProps(t *testing.T) {
	t.Run("sets valid key value pairs", func(t *testing.T) {
		got := pairsToProps("foo", "bar", "count", 3)
		want := posthog.NewProperties().
			Set("foo", "bar").
			Set("count", 3)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("pairsToProps() = %#v, want %#v", got, want)
		}
	})

	t.Run("returns empty properties for odd pairs", func(t *testing.T) {
		got := pairsToProps("foo", "bar", "count")
		if len(got) != 0 {
			t.Fatalf("pairsToProps() should return empty properties, got %#v", got)
		}
	})

	t.Run("ignores non-string key and continues", func(t *testing.T) {
		got := pairsToProps(123, "bad", "ok", true)
		want := posthog.NewProperties().Set("ok", true)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("pairsToProps() = %#v, want %#v", got, want)
		}
	})
}

// newDefaultTestError creates a test error that mimics runtime panic
// errors. This helps us testing that the Error function can handle various
// error types, including those that might be passed from a panic recovery
// scenario.
func newDefaultTestError(s string) error {
	return testError(s)
}

type testError string

func (e testError) Error() string {
	return string(e)
}

// TestFlushGivesUpWhenSetupHangs guards exit against telemetry: if setting
// the client up never finishes, Flush must still return on time.
func TestFlushGivesUpWhenSetupHangs(t *testing.T) {
	started.Store(true) // As if Init ran, but its setup never finishes.
	t.Cleanup(func() { started.Store(false) })

	start := time.Now()
	Flush()
	require.Less(t, time.Since(start), 2*flushTimeout)
}
