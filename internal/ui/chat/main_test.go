package chat

import (
	"os"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"
)

// TestMain stops chroma's per-match regexp timeout from firing on a stalled CI
// runner. Code is shown without colors when it does, so two renders of the same diff differ.
// regexp2 adds its check period to every deadline, so a day-long period
// means the deadline is never reached.
func TestMain(m *testing.M) {
	regexp2.SetTimeoutCheckPeriod(24 * time.Hour)
	os.Exit(m.Run())
}
