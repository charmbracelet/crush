package sdk

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestMain lets the test binary stand in for a crush binary that fails to
// start, when StartServer runs it with crushHelperEnv set.
func TestMain(m *testing.M) {
	if os.Getenv(crushHelperEnv) == "exit" {
		os.Exit(3)
	}
	os.Exit(m.Run())
}

const crushHelperEnv = "CRUSH_SDK_TEST_HELPER"

func TestStartServerMissingBinary(t *testing.T) {
	t.Parallel()
	_, err := StartServer(context.Background(), ServerOptions{Binary: "crush-does-not-exist-" + newID()})
	if err == nil || !strings.Contains(err.Error(), "binary not found") {
		t.Fatalf("StartServer error = %v, want binary not found", err)
	}
}

func TestStartServerExitsEarly(t *testing.T) {
	t.Parallel()
	_, err := StartServer(context.Background(), ServerOptions{
		Binary: os.Args[0],
		Env:    []string{crushHelperEnv + "=exit"},
	})
	if err == nil || !strings.Contains(err.Error(), "exited before it was ready") {
		t.Fatalf("StartServer error = %v, want an early exit", err)
	}
}
