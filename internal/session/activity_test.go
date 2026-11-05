package session

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActivityTrackerContinuousRun(t *testing.T) {
	t.Parallel()
	var tracker ActivityTracker
	release := tracker.Hold("root")
	initial := tracker.Snapshot()["root"]
	require.Equal(t, ActivityWorking, initial.State)
	require.False(t, initial.StartedAt.IsZero())
	outer := tracker.Begin("root")
	release()
	attempt := tracker.Begin("root")
	attempt(errors.New("retryable failure"))
	require.Equal(t, initial, tracker.Snapshot()["root"])
	retry := tracker.Begin("root")
	retry(nil)
	require.Equal(t, initial, tracker.Snapshot()["root"])
	outer(nil)
	require.Empty(t, tracker.Snapshot())
}

func TestActivityTrackerTerminalOutcome(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		err  error
		want ActivityState
	}{
		{name: "success"},
		{name: "cancel", err: context.Canceled},
		{name: "failure", err: errors.New("provider failed"), want: ActivityError},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var tracker ActivityTracker
			release := tracker.Hold("root")
			finish := tracker.Begin("root")
			finish(test.err)
			require.Equal(t, ActivityWorking, tracker.Snapshot()["root"].State)
			release()
			require.Equal(t, test.want, tracker.Snapshot()["root"].State)
			finish = tracker.Begin("root")
			require.Equal(t, ActivityWorking, tracker.Snapshot()["root"].State)
			finish(nil)
			require.Empty(t, tracker.Snapshot())
		})
	}
}

func TestActivityTrackerConcurrentSnapshots(t *testing.T) {
	t.Parallel()
	var tracker ActivityTracker
	outer := tracker.Begin("root")
	initial := tracker.Snapshot()["root"]
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			finish := tracker.Begin("root")
			assert.Equal(t, initial, tracker.Snapshot()["root"])
			finish(nil)
		})
	}
	group.Wait()
	outer(nil)
	require.Empty(t, tracker.Snapshot())
	var unsupported *ActivityTracker
	require.Nil(t, unsupported.Snapshot())
}
