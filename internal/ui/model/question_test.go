package model

import (
	"context"
	"strconv"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// questionWorkspace is a countingWorkspace that records the answers the
// question form submits.
type questionWorkspace struct {
	*countingWorkspace
	answers [][]question.Answer
}

func (w *questionWorkspace) QuestionAnswer(_ string, responses []question.Answer) bool {
	w.answers = append(w.answers, responses)
	return true
}

// recordingNotifier is a notification backend that records what it is
// asked to send.
type recordingNotifier struct {
	sent []notification.Notification
}

func (r *recordingNotifier) Send(n notification.Notification) tea.Cmd {
	r.sent = append(r.sent, n)
	return nil
}

// newQuestionUI builds a UI that runs question events through Update with
// CRUSH_QUESTIONS_PIPED set to piped, so a value inherited from the
// environment cannot leak in. The chat starts scrolled to the top and the
// window unfocused, so the scroll and the notification a question triggers
// can be observed.
func newQuestionUI(t *testing.T, piped string) (*UI, *questionWorkspace, *recordingNotifier) {
	t.Helper()
	t.Setenv("CRUSH_QUESTIONS_PIPED", piped)

	u := newProgramStatusUI(t)
	ws := &questionWorkspace{countingWorkspace: u.com.Workspace.(*countingWorkspace)}
	u.com.Workspace = ws
	notifier := &recordingNotifier{}
	u.notifyBackend = notifier
	u.caps.ReportFocusEvents = true
	u.notifyWindowFocused = false

	msgs := make([]chat.MessageItem, 0, 60)
	for i := range 60 {
		msgs = append(msgs, testMessageItem{
			id:   "m-" + strconv.Itoa(i),
			text: "message " + strconv.Itoa(i),
		})
	}
	setChatMessages(t, u.chat, msgs...)
	u.updateLayoutAndSize()
	u.chat.ScrollToTop()
	require.False(t, u.chat.AtBottom())
	return u, ws, notifier
}

// questionEvent is the event the workspace publishes when the agent asks
// the batch with the given ID, and again whenever the batch is replayed.
func questionEvent(id string) pubsub.Event[question.Request] {
	return pubsub.Event[question.Request]{
		Type: pubsub.CreatedEvent,
		Payload: question.Request{
			ID:        id,
			SessionID: "s1",
			Questions: []question.Question{{
				ID:          id + "-q1",
				Type:        question.TypeFreeText,
				Text:        "Anything else?",
				Description: "Free-form notes.",
			}},
		},
	}
}

func TestQuestionRequestOpensForm(t *testing.T) {
	u, _, notifier := newQuestionUI(t, "")

	_, _ = u.Update(questionEvent("b1"))

	require.IsType(t, &dialog.QuestionForm{}, u.activeInline)
	require.True(t, u.hasPendingQuestion())
	require.True(t, u.chat.AtBottom())
	require.Len(t, notifier.sent, 1)
}

func TestQuestionRequestPiped(t *testing.T) {
	u, _, notifier := newQuestionUI(t, "1")

	_, _ = u.Update(questionEvent("b1"))

	require.Nil(t, u.activeInline)
	require.False(t, u.hasPendingQuestion())
	require.False(t, u.chat.AtBottom())
	require.Empty(t, notifier.sent)
}

func TestQuestionResolvedDismissesOnlyItsForm(t *testing.T) {
	u, _, _ := newQuestionUI(t, "")
	resolved := func(id string) pubsub.Event[question.Notification] {
		return pubsub.Event[question.Notification]{
			Type:    pubsub.CreatedEvent,
			Payload: question.Notification{BatchID: id, SessionID: "s1"},
		}
	}

	_, _ = u.Update(questionEvent("b1"))
	// Another batch resolving, as when a run in another session is
	// cancelled, must not take the form away from this one.
	_, _ = u.Update(resolved("b2"))
	require.IsType(t, &dialog.QuestionForm{}, u.activeInline)

	_, _ = u.Update(resolved("b1"))
	require.Nil(t, u.activeInline)
}

func TestQuestionReplayKeepsForm(t *testing.T) {
	u, ws, notifier := newQuestionUI(t, "")

	_, _ = u.Update(questionEvent("b1"))
	form := u.activeInline
	_, _ = u.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	u.chat.ScrollToTop()

	// The server re-sends the pending batch whenever a client reports its
	// session; the replay must not wipe what was typed, nor scroll the chat
	// or notify again.
	_, _ = u.Update(questionEvent("b1"))
	require.Same(t, form, u.activeInline)
	require.False(t, u.chat.AtBottom())
	require.Len(t, notifier.sent, 1)

	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Nil(t, u.activeInline)
	require.Equal(t, [][]question.Answer{{{QuestionID: "b1-q1", FillInText: "x"}}}, ws.answers)
}

func questionResolved(id string) pubsub.Event[question.Notification] {
	return pubsub.Event[question.Notification]{Type: pubsub.CreatedEvent, Payload: question.Notification{BatchID: id}}
}

func shownQuestion(u *UI) string {
	if f, ok := u.activeInline.(*dialog.QuestionForm); ok {
		return f.BatchID
	}
	return ""
}

func questionFrom(id, sessionID string) pubsub.Event[question.Request] {
	ev := questionEvent(id)
	ev.Payload.SessionID = sessionID
	return ev
}

func showSession(u *UI, id string) {
	_, _ = u.Update(loadSessionMsg{seq: u.sessionLoad.seq, session: &session.Session{ID: id, Title: "Title of " + id}})
}

func screenText(u *UI) string {
	scr := uv.NewScreenBuffer(80, 20)
	u.activeInline.Draw(scr, scr.Bounds())
	return scr.String()
}

// Questions wait for the open form in the order they came, those of the session
// on screen first.
func TestQuestionsQueue(t *testing.T) {
	u, ws, _ := newQuestionUI(t, "")
	_, _ = u.Update(questionEvent("b1"))
	_, _ = u.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	other := questionFrom("b2", "s2")
	for _, ev := range []tea.Msg{other, questionEvent("b3"), questionEvent("b4"), other, questionEvent("b1")} {
		_, _ = u.Update(ev)
		require.Equal(t, "b1", shownQuestion(u), "nothing replaces an open form of this session")
	}
	_, _ = u.Update(questionResolved("b3"))
	_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, "x", ws.answers[0][0].FillInText, "what was typed is kept")
	require.Equal(t, "b4", shownQuestion(u), "b3 was resolved while it waited, and b2 is another session's")
	_, _ = u.Update(questionResolved("b4"))
	require.Equal(t, "b2", shownQuestion(u))
	_, _ = u.Update(questionResolved("b2"))
	require.Nil(t, u.activeInline, "a replay adds nothing to the queue")
	require.True(t, u.textarea.Focused())
}

// The form of the session on screen is in front, whichever asked first, and a
// draft is kept while the user is away.
func TestQuestionOfTheSessionOnScreenComesFirst(t *testing.T) {
	for name, asked := range map[string][]string{"s1 asks first": {"s1", "s2"}, "s2 asks first": {"s2", "s1"}} {
		t.Run(name, func(t *testing.T) {
			u, ws, _ := newQuestionUI(t, "")
			showSession(u, "s1")
			for _, id := range asked {
				_, _ = u.Update(questionFrom("of-"+id, id))
			}
			require.Equal(t, "of-s1", shownQuestion(u))
			require.NotContains(t, screenText(u), "From another session")
			_, _ = u.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})

			showSession(u, "s2")
			require.Equal(t, "of-s2", shownQuestion(u))
			require.NotContains(t, screenText(u), "From another session")
			showSession(u, "s1")
			_, _ = u.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
			_, _ = u.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			require.Equal(t, "xy", ws.answers[0][0].FillInText)
		})
	}
}

// A form of another session says so, until the session on screen asks.
func TestQuestionNamesAnotherSession(t *testing.T) {
	u, _, _ := newQuestionUI(t, "")
	showSession(u, "s1")
	_, _ = u.Update(questionFrom("b1", "s1"))
	showSession(u, "s2")
	require.Equal(t, "b1", shownQuestion(u))
	require.Contains(t, screenText(u), "From another session: Title of s1")
	u.focusActiveInline(uiFocusMain)
	_, _ = u.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: session.Session{ID: "s1", Title: "Renamed"}})
	require.Equal(t, uiFocusMain, u.focus, "the form on screen does not take the focus back")
	require.Contains(t, screenText(u), "From another session: Renamed")

	_, _ = u.Update(questionFrom("b2", "s2"))
	require.Equal(t, "b2", shownQuestion(u))
	require.NotContains(t, screenText(u), "From another session")
}

// titleWorkspace reads sessions as they were before the last update.
type titleWorkspace struct{ *questionWorkspace }

func (titleWorkspace) GetSession(_ context.Context, id string) (session.Session, error) {
	return session.Session{ID: id, Title: "Old \x1b[31mtitle\u202e of " + id}, nil
}

func TestQuestionSessionTitleIsRead(t *testing.T) {
	u, ws, _ := newQuestionUI(t, "")
	u.com.Workspace = titleWorkspace{ws}
	showSession(u, "s2")
	_, _ = u.Update(questionFrom("b1", "s1"))
	read := u.loadQuestionSession("s1")()
	_, _ = u.Update(read)
	require.Contains(t, screenText(u), "From another session: Old title of s1", "without what changes how it looks")

	_, _ = u.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: session.Session{ID: "s1", Title: "Renamed"}})
	_, _ = u.Update(read)
	require.Contains(t, screenText(u), "From another session: Renamed", "a late read changes nothing")

	showSession(u, "s1")
	_, _ = u.Update(read)
	require.Equal(t, "Title of s1", u.session.Title, "nor the session on screen")
}

// Resolutions missed while offline are made up for after reconnecting.
func TestQuestionsResolvedWhileOffline(t *testing.T) {
	u, _, _ := newQuestionUI(t, "")
	for _, id := range []string{"b1", "b2", "b3"} {
		_, _ = u.Update(questionEvent(id))
	}
	recovered := workspace.ConnectionEvent{State: workspace.ConnectionRecovered}
	_, _ = u.Update(recovered)
	require.Equal(t, "b1", shownQuestion(u), "an older server does not say what is pending")
	recovered.Questions = []string{"b3"}
	_, _ = u.Update(recovered)
	require.Equal(t, "b3", shownQuestion(u))
	recovered.Questions = []string{}
	_, _ = u.Update(recovered)
	require.Nil(t, u.activeInline)
}

// The server re-sends what is pending when a client reports its session, and
// that may arrive after the news that it was resolved.
func TestQuestionReplayAfterResolution(t *testing.T) {
	u, _, notifier := newQuestionUI(t, "")
	_, _ = u.Update(questionEvent("b1"))
	_, _ = u.Update(questionResolved("b1"))
	_, _ = u.Update(questionEvent("b1"))
	require.Nil(t, u.activeInline)
	require.Len(t, notifier.sent, 1)
}

// Leaving a session keeps its form, and another inline prompt only covers it.
func TestQuestionSurvivesSessionSwitch(t *testing.T) {
	u, _, _ := newQuestionUI(t, "")
	_, _ = u.Update(questionEvent("b1"))
	form := u.activeInline
	u.openPlanHandoff()
	_, _ = u.Update(questionEvent("b2"))
	require.IsType(t, &dialog.PlanHandoffInline{}, u.activeInline, "a question does not replace it")
	showSession(u, "s2")
	require.Same(t, form, u.activeInline)
}
