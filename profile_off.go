//go:build !profile

package main

import (
	"fmt"
	"os"
)

func startProfiling() {
	// Logging is not set up yet this early, so write to stderr directly.
	fmt.Fprintln(os.Stderr, "CRUSH_PROFILE is set but this build has no pprof; rebuild with -tags profile")
}
