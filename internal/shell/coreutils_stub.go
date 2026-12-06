//go:build noturtle

package shell

// coreutilsHandler is a no-op when Turtle coreutils are excluded at build
// time: every mode falls back to the system utilities on PATH.
func coreutilsHandler(CoreutilsMode) execMiddleware {
	return nil
}
