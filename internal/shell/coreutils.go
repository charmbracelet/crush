package shell

// CoreutilsMode selects how core utilities run in Crush shells.
type CoreutilsMode string

const (
	// CoreutilsTurtle always uses the Turtle implementations.
	CoreutilsTurtle CoreutilsMode = "turtle"
	// CoreutilsSystem prefers the system utilities, falling back to Turtle
	// when a command is not found in PATH.
	CoreutilsSystem CoreutilsMode = "system"
	// CoreutilsAuto uses the system utilities where they exist and Turtle
	// on Windows.
	CoreutilsAuto CoreutilsMode = "auto"
	// CoreutilsOff skips the coreutils middleware entirely.
	CoreutilsOff CoreutilsMode = "off"
)
