package plan

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadyMarkerPresent(t *testing.T) {
	t.Parallel()

	require.True(t, ReadyMarkerPresent("plan\n"+ReadyMarker))
	require.True(t, ReadyMarkerPresent("plan\n  "+ReadyMarker+"  \ntrailing note"))
	// Inline-code backticks around the marker still count.
	require.True(t, ReadyMarkerPresent("plan\n`"+ReadyMarker+"`"))
	require.False(t, ReadyMarkerPresent("plan without marker"))
	require.False(t, ReadyMarkerPresent("I will end with "+ReadyMarker+" when done."))
}

func TestStripReadyMarker(t *testing.T) {
	t.Parallel()

	require.Equal(t, "plan", StripReadyMarker("plan\n"+ReadyMarker))
	require.Equal(t, "plan\nnote", StripReadyMarker("plan\n  "+ReadyMarker+"  \nnote"))
	// Mentions inside prose are left untouched.
	prose := "I will end with " + ReadyMarker + " when done."
	require.Equal(t, prose, StripReadyMarker(prose))
	require.Equal(t, "no marker here", StripReadyMarker("no marker here"))
	// Inline-code backticks around the marker are stripped with it.
	require.Equal(t, "plan", StripReadyMarker("plan\n`"+ReadyMarker+"`"))
	// A fence wrapping only the marker is removed whole, so no empty code
	// block is left behind.
	require.Equal(t, "plan", StripReadyMarker("plan\n```\n"+ReadyMarker+"\n```"))
	// A real code block above the marker keeps its fences.
	require.Equal(t,
		"plan\n```go\nfmt.Println(1)\n```",
		StripReadyMarker("plan\n```go\nfmt.Println(1)\n```\n"+ReadyMarker))
}

func TestStartMarkerPresent(t *testing.T) {
	t.Parallel()

	require.True(t, StartMarkerPresent(StartMarker+"\nplan"))
	require.True(t, StartMarkerPresent("note\n  "+StartMarker+"  \nplan"))
	// Inline-code backticks around the marker still count.
	require.True(t, StartMarkerPresent("`"+StartMarker+"`\nplan"))
	require.False(t, StartMarkerPresent("plan without marker"))
	require.False(t, StartMarkerPresent("It begins with "+StartMarker+" on its own line."))
	// The ready marker must not satisfy the start check.
	require.False(t, StartMarkerPresent("plan\n"+ReadyMarker))
}

func TestStripMarkers(t *testing.T) {
	t.Parallel()

	require.Equal(t,
		"plan",
		StripMarkers(StartMarker+"\nplan\n"+ReadyMarker))
	// A start marker whose ready companion never arrived (interrupted
	// plan) is stripped on its own.
	require.Equal(t,
		"half a plan",
		StripMarkers(StartMarker+"\nhalf a plan"))
	// Only the start marker is removed; prose mentions stay untouched.
	prose := "The plan begins with " + StartMarker + "."
	require.Equal(t, prose, StripMarkers(prose))
}
