package completions

import (
	"os"
	"testing"

	"github.com/charmbracelet/crush/internal/keybinds"
)

func TestMain(m *testing.M) {
	if err := keybinds.Load(nil); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
