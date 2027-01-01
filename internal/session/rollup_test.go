package session

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// rollUpTree is a database with a top session, for building subagents under.
type rollUpTree struct {
	Service
	conn *sql.DB
	top  string
}

func newRollUpTree(t *testing.T) rollUpTree {
	t.Helper()
	dataDir := t.TempDir()
	conn, err := db.Connect(t.Context(), dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Release(dataDir)) })
	sessions := NewService(db.New(conn), conn)
	top, err := sessions.Create(t.Context(), "top")
	require.NoError(t, err)
	return rollUpTree{sessions, conn, top.ID}
}

// child adds a subagent session that has spent cost.
func (r rollUpTree) child(t *testing.T, id, parentID string, cost float64) string {
	t.Helper()
	_, err := r.CreateTaskSession(t.Context(), id, parentID, id)
	require.NoError(t, err)
	r.spend(t, id, cost)
	return id
}

func (r rollUpTree) spend(t *testing.T, id string, cost float64) {
	t.Helper()
	_, err := r.AddCost(t.Context(), id, cost)
	require.NoError(t, err)
}

// window opens the database a second time, as another Crush window does.
func (r rollUpTree) window(t *testing.T) *sql.DB {
	t.Helper()
	var path string
	require.NoError(t, r.conn.QueryRowContext(t.Context(), `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path))
	conn, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate&_pragma=busy_timeout(30000)")
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (r rollUpTree) requireCost(t *testing.T, want float64, id string) {
	t.Helper()
	sess, err := r.Get(t.Context(), id)
	require.NoError(t, err)
	require.InDelta(t, want, sess.Cost, 1e-9)
}

func TestRollUpCostBillsOnlyWhatIsOwed(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	r.spend(t, r.top, 2)
	one := r.child(t, "one", r.top, 0.05)
	r.child(t, "two", r.top, 0.03)
	r.child(t, "free", r.top, 0)

	// One call bills every subagent, and repeating it adds nothing.
	for range 3 {
		require.NoError(t, r.RollUpCost(t.Context(), one))
		r.requireCost(t, 2.08, r.top)
	}
	r.spend(t, one, 0.5)
	for range 3 {
		require.NoError(t, r.RollUpCost(t.Context(), r.top))
		r.requireCost(t, 2.58, r.top)
	}
}

func TestRollUpCostReachesTheTopFromAnyDepth(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	search := r.child(t, "search", child, 0.1)
	deepest := r.child(t, "deepest", search, 0.01)
	other := r.child(t, "other", r.top, 10)

	require.NoError(t, r.RollUpCost(t.Context(), other))
	r.requireCost(t, 0.11, search)
	r.requireCost(t, 1.11, child)
	r.requireCost(t, 11.11, r.top)

	// A search can outlive the subagent that started it.
	r.spend(t, deepest, 0.02)
	require.NoError(t, r.RollUpCost(t.Context(), deepest))
	require.NoError(t, r.RollUpCost(t.Context(), child))
	r.requireCost(t, 1.13, child)
	r.requireCost(t, 11.13, r.top)
}

// The charge and its record are one transaction, so a failure between them
// must undo the charge.
func TestRollUpCostBillsNothingWhenItFails(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	r.child(t, "search", child, 0.1)
	_, err := r.conn.ExecContext(t.Context(), `CREATE TRIGGER broken BEFORE UPDATE OF unbilled_cost ON sessions
		WHEN new.id = 'child' AND new.unbilled_cost = 0 BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, r.RollUpCost(t.Context(), child), "broken")
	r.requireCost(t, 1, child)
	r.requireCost(t, 0, r.top)

	_, err = r.conn.ExecContext(t.Context(), `DROP TRIGGER broken`)
	require.NoError(t, err)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	r.requireCost(t, 1.1, r.top)
}

func TestRollUpCostNeedsATopSession(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	require.ErrorIs(t, r.RollUpCost(t.Context(), "missing"), ErrNotFound)
	orphan := r.child(t, "orphan", "missing", 1)
	require.ErrorIs(t, r.RollUpCost(t.Context(), orphan), ErrNotFound)
}

func TestRollUpCostOnlyTouchesSessionsItCharges(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	backdate := func() {
		_, err := r.conn.ExecContext(t.Context(), `UPDATE sessions SET updated_at = 100`)
		require.NoError(t, err)
	}
	updatedAt := func(id string) int64 {
		sess, err := r.Get(t.Context(), id)
		require.NoError(t, err)
		return sess.UpdatedAt
	}
	backdate()
	require.NoError(t, r.RollUpCost(t.Context(), child))
	require.Greater(t, updatedAt(r.top), int64(100))
	require.EqualValues(t, 100, updatedAt(child))

	backdate()
	require.NoError(t, r.RollUpCost(t.Context(), child))
	require.EqualValues(t, 100, updatedAt(r.top), "nothing was owed, so the session is not recent")
}

// oldCrush does what a Crush from before unbilled_cost does on an upgraded
// database, as in a window left open during the upgrade: its Save writes the
// child's whole cost, and when the run ends it bills the parent itself.
func (r rollUpTree) oldCrush(t *testing.T, child string, cost, bill float64) {
	t.Helper()
	_, err := r.conn.ExecContext(t.Context(), `UPDATE sessions SET cost = ? WHERE id = ?`, cost, child)
	require.NoError(t, err)
	_, err = r.conn.ExecContext(t.Context(), `UPDATE sessions SET cost = cost + ? WHERE id = ?`, bill, r.top)
	require.NoError(t, err)
}

func TestRollUpCostLeavesToAnOlderCrushWhatItBills(t *testing.T) {
	t.Parallel()
	t.Run("it reopens a subagent of this version", func(t *testing.T) {
		t.Parallel()
		r := newRollUpTree(t)
		child := r.child(t, "child", r.top, 1)
		require.NoError(t, r.RollUpCost(t.Context(), child))
		r.oldCrush(t, child, 1.5, 0.5)
		require.NoError(t, r.RollUpCost(t.Context(), r.top))
		r.requireCost(t, 1.5, r.top)

		// What this version spends on it after that is billed as usual.
		r.spend(t, child, 0.25)
		require.NoError(t, r.RollUpCost(t.Context(), child))
		r.requireCost(t, 1.75, r.top)
	})
	t.Run("its subagent still runs", func(t *testing.T) {
		t.Parallel()
		r := newRollUpTree(t)
		_, err := r.conn.ExecContext(t.Context(), `INSERT INTO sessions
			(id, parent_session_id, title, created_at, updated_at) VALUES ('old', ?, 'old', 100, 100)`, r.top)
		require.NoError(t, err)
		r.oldCrush(t, "old", 1, 0)
		require.NoError(t, r.RollUpCost(t.Context(), r.top))
		r.requireCost(t, 0, r.top)
		r.oldCrush(t, "old", 2, 2)
		require.NoError(t, r.RollUpCost(t.Context(), r.top))
		r.requireCost(t, 2, r.top)
	})
}

// A title is generated in the background and can land after its subagent was
// billed.
func TestRollUpCostBillsTitles(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	require.NoError(t, r.UpdateTitleAndUsage(t.Context(), child, "title", 1, 1, 0.1))
	_, err := r.Save(t.Context(), Session{ID: child}, 0.01)
	require.NoError(t, err)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	r.requireCost(t, 1.11, r.top)
}

func TestRollUpCostAnnouncesEachChargedParent(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	r.child(t, "one", child, 0.1)
	r.child(t, "two", child, 0.2)
	events := r.Subscribe(t.Context())

	require.NoError(t, r.RollUpCost(t.Context(), child))
	require.NoError(t, r.RollUpCost(t.Context(), child))
	// Events arrive in order, so this one shows that no more were sent.
	_, err := r.Rename(t.Context(), r.top, "last")
	require.NoError(t, err)

	for _, want := range []struct {
		id, title string
		cost      float64
	}{{child, "child", 1.3}, {r.top, "top", 1.3}, {r.top, "last", 1.3}} {
		ev := <-events
		require.Equal(t, pubsub.UpdatedEvent, ev.Type)
		require.Equal(t, want.id, ev.Payload.ID)
		require.Equal(t, want.title, ev.Payload.Title)
		require.InDelta(t, want.cost, ev.Payload.Cost, 1e-9)
	}
}

// Another window can hold the write lock for long. A prompt with nothing to
// settle must not wait for it.
func TestRollUpCostNeedsNoWriteLockWhenNothingIsOwed(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	r.spend(t, r.top, 1)
	child := r.child(t, "child", r.top, 1)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	_, err := r.conn.ExecContext(t.Context(), `PRAGMA busy_timeout = 0`)
	require.NoError(t, err)

	tx, err := r.window(t).BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck
	require.NoError(t, r.RollUpCost(t.Context(), child))

	// With something owed it does need the lock.
	require.NoError(t, tx.Rollback())
	r.spend(t, child, 1)
	tx, err = r.window(t).BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck
	require.Error(t, r.RollUpCost(t.Context(), child))
}

// A step reads its session, and a subagent is billed before the step saves.
func TestSaveKeepsACostRolledUpMeanwhile(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	child := r.child(t, "child", r.top, 1)
	stale, err := r.Get(t.Context(), r.top)
	require.NoError(t, err)
	require.NoError(t, r.RollUpCost(t.Context(), child))

	stale.PromptTokens = 42
	saved, err := r.Save(t.Context(), stale, 0.1)
	require.NoError(t, err)
	require.InDelta(t, 1.1, saved.Cost, 1e-9)
	require.EqualValues(t, 42, saved.PromptTokens)

	// A stale child does not bring back what was already billed either.
	staleChild, err := r.Get(t.Context(), child)
	require.NoError(t, err)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	_, err = r.Save(t.Context(), staleChild, 0)
	require.NoError(t, err)
	require.NoError(t, r.RollUpCost(t.Context(), child))
	r.requireCost(t, 1.1, r.top)
}

// Subagents finish while others, and the top session, still spend. The two
// services have a connection each, as two Crush windows do.
func TestConcurrentRollUpsBillOnce(t *testing.T) {
	t.Parallel()
	r := newRollUpTree(t)
	other := r.window(t)
	windows := []Service{r.Service, NewService(db.New(other), other)}

	const agents, steps = 4, 5
	var wg sync.WaitGroup
	errs := make(chan error, 2*agents*steps*3)
	work := func(window Service, id string, spend func(context.Context) error) {
		wg.Go(func() {
			for range steps {
				errs <- spend(context.Background())
				errs <- window.RollUpCost(context.Background(), id)
			}
		})
	}
	for i := range agents {
		window := windows[i%len(windows)]
		child := r.child(t, fmt.Sprintf("child-%d", i), r.top, 0)
		search := r.child(t, fmt.Sprintf("search-%d", i), child, 0)
		for _, id := range []string{child, search} {
			work(window, id, func(ctx context.Context) error {
				_, err := window.AddCost(ctx, id, 1)
				return err
			})
		}
	}
	work(r, r.top, func(ctx context.Context) error {
		sess, err := r.Get(ctx, r.top)
		if err == nil {
			_, err = r.Save(ctx, sess, 1)
		}
		return err
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	r.requireCost(t, (2*agents+1)*steps, r.top)
}
