package tools

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
)

// errNoSession is returned when a job tool runs outside any session, where
// there is no session for its jobs to belong to.
var errNoSession = errors.New("background jobs need a session")

// BackgroundJobs scopes the background job tools to the jobs their owner
// started in the current session tree. A subagent's jobs belong to the
// session that dispatched it, so the parent can read and stop them.
type BackgroundJobs struct {
	owner    any
	sessions session.Getter
	roots    *session.Roots
	report   JobReporter
	// after overrides when commands move to the background, for tests.
	after    time.Duration
	instance string
}

// JobReporter tells sessionID that one of its background jobs finished.
type JobReporter func(sessionID string, job *shell.BackgroundShell)

// WithReports returns b with finished jobs reported through report. A
// headless run should not have them, as it exits before one could arrive.
func (b BackgroundJobs) WithReports(report JobReporter) BackgroundJobs {
	b.report = report
	return b
}

// WithInstance returns b with the jobs it starts marked as this instance's.
func (b BackgroundJobs) WithInstance(id string) BackgroundJobs {
	b.instance = id
	return b
}

const (
	// autoBackgroundAfter is when a command that reports back moves to the
	// background.
	autoBackgroundAfter = time.Minute
	// unreportedBackgroundAfter is longer, as such an agent can only wait.
	unreportedBackgroundAfter = 5 * time.Minute
)

// backgroundAfter is how long a command may hold up the agent.
func (b BackgroundJobs) backgroundAfter() time.Duration {
	switch {
	case b.after > 0:
		return b.after
	case b.Reports():
		return autoBackgroundAfter
	default:
		return unreportedBackgroundAfter
	}
}

// Reports reports whether finished jobs report back.
func (b BackgroundJobs) Reports() bool { return b.report != nil }

// nextSteps tells the agent what to do now that a job runs in the
// background.
func (b BackgroundJobs) nextSteps() string {
	if !b.Reports() {
		return "Use job_output tool to view output or job_kill to terminate."
	}
	return "You will get a <job-report> when it finishes, so keep working, or end your turn if the rest of your work needs its result. Use job_output to check on it sooner or job_kill to terminate."
}

// watch arranges for job to be reported to the session that started it.
func (b BackgroundJobs) watch(job *shell.BackgroundShell) {
	if !b.Reports() || job.StartedIn() == "" {
		return
	}
	job.ReportWhenDone(func() { b.report(job.StartedIn(), job) })
}

// NewBackgroundJobs returns a scope for jobs started on behalf of owner.
// sessions resolves subagent sessions to their top-level session, nil
// treating every session as top-level; roots remembers each resolution.
func NewBackgroundJobs(owner any, sessions session.Getter, roots *session.Roots) BackgroundJobs {
	return BackgroundJobs{owner: owner, sessions: sessions, roots: roots}
}

// Scope returns the job scope for the session running ctx. It fails rather
// than guess when there is no session or its top-level session cannot be
// found, since a job tagged with the wrong session would be lost to the
// session it really belongs to.
func (b BackgroundJobs) Scope(ctx context.Context) (shell.JobScope, error) {
	id := GetSessionFromContext(ctx)
	if id == "" {
		return shell.JobScope{}, errNoSession
	}
	root, err := b.roots.Resolve(ctx, b.sessions, id)
	if err != nil {
		return shell.JobScope{}, fmt.Errorf("could not find the session this job belongs to: %w", err)
	}
	return shell.JobScope{Owner: b.owner, Session: root}, nil
}
