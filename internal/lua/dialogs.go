package lua

import (
	"context"
	"errors"
	"time"
)

// ErrDismissed is the UI's answer to a dialog the user closed without
// deciding.
var ErrDismissed = errors.New("dismissed")

type (
	// Confirm asks the user a yes or no question. The result is a bool.
	Confirm struct {
		Plugin   string
		Question string
		Detail   string
		Yes, No  string // the buttons, "" for the UI's words
		// Default is the button that starts selected.
		Default bool
		// Danger marks a yes that cannot be undone.
		Danger bool
		// Timeout answers for the user, with Default, once it has passed.
		// Zero waits forever.
		Timeout time.Duration
	}

	// Choose asks the user to pick from a list. The result is the indexes
	// of the picked items, a []int.
	Choose struct {
		Plugin      string
		Title       string
		Placeholder string
		Items       []Choice
		Selected    []int
		// Multiple lets the user pick any number of items instead of one.
		Multiple bool
	}

	// Choice is an item of [Choose].
	Choice struct {
		Label  string
		Detail string
	}

	// Input asks the user for a line of text. The result is a string.
	Input struct {
		Plugin      string
		Title       string
		Detail      string
		Placeholder string
		Value       string
		// Password hides what is typed.
		Password bool
		// Validate returns what is wrong with a text, or "". It waits for
		// the plugin, so it must not be called on the UI's goroutine. Nil
		// accepts everything.
		Validate func(ctx context.Context, text string) string
	}
)
