//go:build noturtle

package shell

import "testing"

func TestCoreutilsHandlerDisabled(t *testing.T) {
	t.Parallel()

	for _, mode := range []CoreutilsMode{
		CoreutilsAuto,
		CoreutilsTurtle,
		CoreutilsSystem,
		CoreutilsOff,
		"",
		"bogus",
	} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()

			requireNil(t, coreutilsHandler(mode))
		})
	}

	if got := len(standardHandlers(nil, nil, CoreutilsTurtle)); got != 4 {
		t.Errorf("got %d handlers without turtle coreutils, want 4", got)
	}
}
