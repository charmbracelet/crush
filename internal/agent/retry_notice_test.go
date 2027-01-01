package agent

import (
	"net/http"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/stretchr/testify/require"
)

// TestRun_AnnouncesRetries fails a turn's first request with an error worth
// retrying. The wait looks like a hang to clients that are not told of it.
func TestRun_AnnouncesRetries(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := newOverflowModel(&fantasy.Error{
		Kind:       fantasy.ErrTransient,
		Status:     http.StatusInternalServerError,
		RetryAfter: time.Millisecond,
	}, 1)
	notifier := &recordNotifier{}
	sa := testSessionAgentWithNotifier(env, model, fastModel{}, "system", notifier, probeTool())
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "run-1", Prompt: "hi"})
	require.NoError(t, err)
	require.Equal(t, []notify.Notification{{
		SessionID:    sess.ID,
		SessionTitle: "session",
		RunID:        "run-1",
		Type:         "retrying",
		Progress:     "Internal Server Error. Retrying in 1s.",
	}}, notifier.byType("retrying"))
}

// A failure that is not the provider's own, such as a dropped connection,
// has no title.
func TestPublishRetrying_WithoutProviderError(t *testing.T) {
	t.Parallel()
	notifier := &recordNotifier{}
	(&sessionAgent{notify: notifier}).publishRetrying(SessionAgentCall{}, "", nil, 10*time.Second)
	require.Equal(t, "Provider Error. Retrying in 10s.", notifier.sent[0].Progress)
}
