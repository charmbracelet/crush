package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/shell"
)

// backgroundWork is what still runs for a session after its turn ends.
type backgroundWork struct {
	// agents counts running subagents and reports on their way, which are
	// sure to wake the agent.
	agents int
	// jobs may include a server that never finishes.
	jobs []runningJob
}

type runningJob struct {
	name    string
	started time.Time
}

// backgroundWork reports what runs for sessionID and will report back to it.
func (c *coordinator) backgroundWork(ctx context.Context, sessionID string) (work backgroundWork) {
	// Read last: a report is counted before its sender stops running.
	defer func() { work.agents += c.reports.count(sessionID) }()
	for _, entry := range c.dispatched.Seq2() {
		if entry.ParentSessionID == sessionID && entry.running() && !entry.stopping() {
			work.agents++
		}
	}
	root, err := c.roots.Resolve(ctx, c.sessions, sessionID)
	if err != nil {
		return work
	}
	for _, job := range shell.GetBackgroundShellManager().Jobs(shell.JobScope{Owner: c.shellOwner, Session: root}) {
		switch {
		case !job.WillReport() || job.StartedIn() != sessionID:
		case job.IsDone():
			work.agents++
		default:
			work.jobs = append(work.jobs, runningJob{fmt.Sprintf("job %s (%s)", job.ID, tools.JobLabel(job)), job.StartedAt})
		}
	}
	return work
}

// reportDelivery is a report on its way to a session.
type reportDelivery struct {
	message.SubAgentReport
	// handedOver is called once the session's agent has it.
	handedOver func()
}

// reportsUnderway counts reports not yet handed to each session's agent.
type reportsUnderway struct {
	mu        sync.Mutex
	bySession map[string]int
}

// add counts one more report. The returned func, safe to call again, ends it.
func (r *reportsUnderway) add(sessionID string) (handedOver func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bySession == nil {
		r.bySession = make(map[string]int)
	}
	r.bySession[sessionID]++
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.bySession[sessionID]--; r.bySession[sessionID] == 0 {
			delete(r.bySession, sessionID)
		}
	})
}

func (r *reportsUnderway) count(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bySession[sessionID]
}
