//go:build notelemetry

package event

// Init is a no-op stub for the notelemetry build.
func Init() {}

// Flush is a no-op stub for the notelemetry build.
func Flush() {}

// GetID returns "" when telemetry is disabled.
func GetID() string { return "" }

// Error is a no-op stub for the notelemetry build.
func Error(errToLog any, props ...any) {}

// SetNonInteractive is a no-op stub for the notelemetry build.
func SetNonInteractive(nonInteractive bool) {}

// SetContinueBySessionID is a no-op stub for the notelemetry build.
func SetContinueBySessionID(continueBySessionID bool) {}

// SetContinueLastSession is a no-op stub for the notelemetry build.
func SetContinueLastSession(continueLastSession bool) {}

// send is a no-op stub for the notelemetry build, called by all.go helpers.
func send(event string, props ...any) {}
