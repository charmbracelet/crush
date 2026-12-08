package app

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/stretchr/testify/require"
)

// latestRelease is an update client whose latest release is tag.
type latestRelease struct{ tag string }

func (r latestRelease) Latest(context.Context) (*update.Release, error) {
	return &update.Release{TagName: r.tag, HTMLURL: "https://example.org", Body: "## Fixed"}, nil
}

// useLatestRelease makes tag the latest release for the test. Tests that
// call it cannot run in parallel.
func useLatestRelease(t *testing.T, tag string) {
	t.Helper()
	orig := update.Default
	update.Default = latestRelease{tag}
	t.Cleanup(func() { update.Default = orig })
}

// TestCheckForUpdatesWaitsForASubscriber verifies that an update found
// before the TUI subscribes still reaches it, instead of being published
// to nobody.
func TestCheckForUpdatesWaitsForASubscriber(t *testing.T) {
	useLatestRelease(t, "v99.0.0")

	app := &App{events: pubsub.NewBroker[tea.Msg]()}
	done := make(chan struct{})
	go func() {
		app.checkForUpdates(t.Context())
		close(done)
	}()

	// The release is known at once; give the check time to finish while
	// nothing listens.
	time.Sleep(200 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("the update was published while nothing listened")
	default:
	}

	events := app.events.Subscribe(t.Context())
	select {
	case ev := <-events:
		msg, ok := ev.Payload.(UpdateAvailableMsg)
		require.True(t, ok, "got %T", ev.Payload)
		require.Equal(t, "99.0.0", msg.LatestVersion)
		require.Equal(t, "## Fixed", msg.Notes)
		require.Equal(t, "https://example.org", msg.URL)
	case <-time.After(5 * time.Second):
		t.Fatal("the update never reached the subscriber")
	}
	<-done
}

// TestCheckForUpdatesWithoutSubscribers verifies the check gives up when
// nothing ever listens, as in crush run.
func TestCheckForUpdatesWithoutSubscribers(t *testing.T) {
	useLatestRelease(t, "v99.0.0")
	orig := updateListenTimeout
	updateListenTimeout = 100 * time.Millisecond
	t.Cleanup(func() { updateListenTimeout = orig })

	app := &App{events: pubsub.NewBroker[tea.Msg]()}
	done := make(chan struct{})
	go func() {
		app.checkForUpdates(t.Context())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the check kept waiting for a listener")
	}
}
