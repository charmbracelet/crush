package agent

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// rollUpFixture is a parent session with one dispatched subagent whose child
// session exists, the state Crush finds on disk after a restart.
type rollUpFixture struct {
	c       *coordinator
	env     fakeEnv
	parent  session.Session
	childID string
}

func newRollUpFixture(t *testing.T) rollUpFixture {
	t.Helper()
	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{dispatchOverrideCall(t, "c1", "worker", "", "", "")},
	})
	require.NoError(t, err)

	childID := env.sessions.CreateAgentToolSessionID(assistant.ID, "c1")
	_, err = env.sessions.CreateTaskSession(ctx, childID, parent.ID, "Subagent")
	require.NoError(t, err)
	return rollUpFixture{c: c, env: env, parent: parent, childID: childID}
}

// spend records that the subagent has cost total so far, the way the agent
// persists it after every step.
func (f rollUpFixture) spend(t *testing.T, total float64) {
	t.Helper()
	child, err := f.env.sessions.Get(t.Context(), f.childID)
	require.NoError(t, err)
	child.Cost = total
	_, err = f.env.sessions.Save(t.Context(), child)
	require.NoError(t, err)
}

func (f rollUpFixture) parentCost(t *testing.T) float64 {
	t.Helper()
	parent, err := f.env.sessions.Get(t.Context(), f.parent.ID)
	require.NoError(t, err)
	return parent.Cost
}

// resume is what a restart followed by a follow-up message does: rebuild the
// entry from disk.
func (f rollUpFixture) resume(t *testing.T) *dispatchedAgent {
	t.Helper()
	entry, err := f.c.rehydrateDispatch(t.Context(), f.parent.ID, "worker")
	require.NoError(t, err)
	return entry
}

// Crash during a run: the child's cost was persisted per step, but the run
// never reached its roll-up, so the parent was billed nothing. Resuming and
// finishing must bill the whole child cost, once.
func TestRollUpDispatchCostBillsRunLostToCrash(t *testing.T) {
	t.Parallel()
	f := newRollUpFixture(t)

	f.spend(t, 1.00)
	require.Zero(t, f.parentCost(t), "the crash left the parent unbilled")

	entry := f.resume(t)
	f.spend(t, 1.10) // The resumed run spends 0.10 more.
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.10, f.parentCost(t), 1e-9)

	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.10, f.parentCost(t), 1e-9, "a second roll-up adds nothing")

	// Neither does a later restart.
	f.c.rollUpDispatchCost(t.Context(), f.resume(t))
	require.InDelta(t, 1.10, f.parentCost(t), 1e-9)
}

// A run that was rolled up, by finishing or by a graceful shutdown, which
// bills the parent without writing a report, must not be billed again when
// the subagent is resumed after a restart.
func TestRollUpDispatchCostSkipsRunAlreadyBilled(t *testing.T) {
	t.Parallel()
	f := newRollUpFixture(t)

	f.spend(t, 1.00)
	f.c.rollUpDispatchCost(t.Context(), &dispatchedAgent{SessionID: f.childID, ParentSessionID: f.parent.ID})
	require.InDelta(t, 1.00, f.parentCost(t), 1e-9)

	entry := f.resume(t)
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.00, f.parentCost(t), 1e-9, "nothing was spent since")

	f.spend(t, 1.10)
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.10, f.parentCost(t), 1e-9, "only the new run is billed")
}

// An earlier run was reported and billed, the subagent was reopened, and the
// later run crashed: resuming bills the later run, and only it.
func TestRollUpDispatchCostBillsOnlyRemainderAfterPartialRollUp(t *testing.T) {
	t.Parallel()
	f := newRollUpFixture(t)

	f.spend(t, 1.00)
	f.c.rollUpDispatchCost(t.Context(), &dispatchedAgent{SessionID: f.childID, ParentSessionID: f.parent.ID})
	require.InDelta(t, 1.00, f.parentCost(t), 1e-9)

	f.spend(t, 1.50) // The reopened run spends 0.50, then Crush is killed.
	require.InDelta(t, 1.00, f.parentCost(t), 1e-9)

	entry := f.resume(t)
	f.spend(t, 1.75) // The resumed run spends 0.25 more.
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.75, f.parentCost(t), 1e-9)

	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 1.75, f.parentCost(t), 1e-9, "a second roll-up adds nothing")
}

// An inline subagent bills its parent through updateParentSessionCost. A
// dispatch rehydrated from the same session later must see that as billed.
func TestUpdateParentSessionCostIsSeenByLaterDispatchRollUp(t *testing.T) {
	t.Parallel()
	f := newRollUpFixture(t)

	f.spend(t, 0.40)
	require.NoError(t, f.c.updateParentSessionCost(t.Context(), f.childID, f.parent.ID))
	require.InDelta(t, 0.40, f.parentCost(t), 1e-9)

	// Billing the same session again only adds what it spent since.
	require.NoError(t, f.c.updateParentSessionCost(t.Context(), f.childID, f.parent.ID))
	require.InDelta(t, 0.40, f.parentCost(t), 1e-9)

	entry := f.resume(t)
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 0.40, f.parentCost(t), 1e-9, "the inline roll-up already billed it")

	f.spend(t, 0.65)
	f.c.rollUpDispatchCost(t.Context(), entry)
	require.InDelta(t, 0.65, f.parentCost(t), 1e-9)
}

// Saving a stale copy of the child must not erase the record of what was
// billed, or the next roll-up would bill it again.
func TestSaveDoesNotClobberRolledUpCost(t *testing.T) {
	t.Parallel()
	f := newRollUpFixture(t)

	stale, err := f.env.sessions.Get(t.Context(), f.childID)
	require.NoError(t, err)

	f.spend(t, 1.00)
	f.c.rollUpDispatchCost(t.Context(), &dispatchedAgent{SessionID: f.childID, ParentSessionID: f.parent.ID})

	stale.Cost = 1.00
	_, err = f.env.sessions.Save(t.Context(), stale)
	require.NoError(t, err)

	child, err := f.env.sessions.Get(t.Context(), f.childID)
	require.NoError(t, err)
	require.InDelta(t, 1.00, child.RolledUpCost, 1e-9)

	f.c.rollUpDispatchCost(t.Context(), f.resume(t))
	require.InDelta(t, 1.00, f.parentCost(t), 1e-9)
}
