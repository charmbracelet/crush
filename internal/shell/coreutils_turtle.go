//go:build !noturtle

package shell

import "charm.land/turtle/shcoreutils"

// coreutilsHandler builds the Turtle coreutils middleware for mode, or nil
// when mode is off. An empty or unknown mode means no workspace config is
// available (crushrc execution, standalone helpers) and runs Turtle.
func coreutilsHandler(mode CoreutilsMode) execMiddleware {
	switch mode {
	case CoreutilsOff:
		return nil
	case CoreutilsSystem:
		return shcoreutils.New(shcoreutils.WithPriority(shcoreutils.PrioritySystem))
	case CoreutilsAuto:
		return shcoreutils.New(shcoreutils.WithPriority(shcoreutils.PriorityAuto))
	default:
		return shcoreutils.New(shcoreutils.WithPriority(shcoreutils.PriorityTurtle))
	}
}
