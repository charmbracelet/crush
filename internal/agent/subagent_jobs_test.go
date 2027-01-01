package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// heldJob runs until the test calls [jobFixture.finishJob], then prints
// it-passed. A job that ends on a timer can beat the turns before it.
const heldJob = "until [ -e release ]; do sleep 0.05; done; echo it-passed"

type jobFixture struct {
	c     *coordinator
	env   fakeEnv
	model *todoScriptModel
	entry *dispatchedAgent
	job   *shell.BackgroundShell
	done  chan fantasy.ToolResponse
	// again runs on each "noop" call after the first.
	again func()
}

// startSubAgentWithJob runs a subagent that plays steps, and whose first
// "noop" call starts command as a background job.
func startSubAgentWithJob(t *testing.T, command string, steps ...string) *jobFixture {
	t.Helper()
	return startJobFixture(t, command, func(*jobFixture) {}, steps...)
}

func startJobFixture(t *testing.T, command string, setup func(*jobFixture), steps ...string) *jobFixture {
	t.Helper()
	c, env := newOverrideTestCoordinator(t)
	c.interactive, c.shellOwner, c.roots = true, c, &session.Roots{}
	c.cfg.Config().Options.DataDirectory = t.TempDir()
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	child, err := env.sessions.CreateTaskSession(t.Context(), "child-"+parent.ID, parent.ID, "child")
	require.NoError(t, err)

	f := &jobFixture{c: c, env: env, model: &todoScriptModel{steps: steps}, done: make(chan fantasy.ToolResponse, 1)}
	setup(f)
	noop := fantasy.NewAgentTool("noop", "Start the job.", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		if f.job != nil {
			if f.again != nil {
				f.again()
			}
			return fantasy.NewTextResponse("ok"), nil
		}
		jobs := shell.GetBackgroundShellManager()
		job, err := jobs.Start(context.WithoutCancel(ctx), shell.JobScope{Owner: c, Session: parent.ID}, &shell.Options{WorkingDir: env.workingDir}, command, "", 5)
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		job.MarkBackground(child.ID)
		job.ReportWhenDone(func() { c.reportJob(child.ID, job) })
		f.job = job
		return fantasy.NewTextResponse("started"), nil
	})
	large := c.mainModels().Large
	model := Model{Model: f.model, CatwalkCfg: large.CatwalkCfg, ModelCfg: large.ModelCfg}
	model.CatwalkCfg.ContextWindow = 200_000
	agent := NewSessionAgent(SessionAgentOptions{
		MCP: mcp.NewManager(nil), Cfg: c.cfg, Models: fixedModels(model, model),
		Sessions: env.sessions, Messages: env.messages, IsSubAgent: true, Tools: []fantasy.AgentTool{noop},
	})
	f.entry = newDispatchedAgent("betty-job", accessRead, child.ID, parent.ID, agent)
	c.dispatched.Set(dispatchKey(parent.ID, "betty-job"), f.entry)
	ctx, gen, ok := f.entry.claim()
	require.True(t, ok)
	f.entry.runInline(gen)
	c.runDispatched(ctx, f.entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		call, err := c.subAgentCall(agent, child.ID, "do it")
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		turn, err := c.runSubAgentToEnd(ctx, agent, call)
		if err != nil {
			resp := fantasy.NewTextErrorResponse(withEarlierAnswer(err.Error(), turn))
			f.done <- resp
			return resp, nil
		}
		resp, _ := c.subAgentTurnResponse(ctx, agent, child.ID, "betty-job", true, turn)
		f.done <- resp
		return resp, nil
	})
	return f
}

func (f *jobFixture) answer(t *testing.T) string {
	t.Helper()
	select {
	case resp := <-f.done:
		require.True(t, f.entry.awaitSettled(10*time.Second))
		return resp.Content
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the subagent never finished")
		return ""
	}
}

func TestSubAgentWaitsForItsJob(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, heldJob, "noop", "Tests are running.", "Waiting.", "All tests pass.")
	f.finishJob(t)
	require.Equal(t, "All tests pass.", f.answer(t))
	require.Contains(t, f.model.prompts[3], "it-passed", "the report reaches the subagent")

	msgs, err := f.env.messages.List(t.Context(), f.entry.ParentSessionID)
	require.NoError(t, err)
	require.Empty(t, msgs, "the job is no business of the parent")
}

// A server never ends, so it must not keep the subagent open.
func TestSubAgentLeavesAServerBehind(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "The page renders.", "done")
	require.Equal(t, "The page renders.", f.answer(t))
	require.True(t, f.job.IsDone(), "its job ends with it")
}

// awaitWaiting returns once the subagent was asked, and answered, that it waits.
func (f *jobFixture) awaitWaiting(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		msgs, err := f.env.messages.List(t.Context(), f.entry.SessionID)
		if err != nil || len(msgs) == 0 {
			return false
		}
		last := msgs[len(msgs)-1]
		return last.Role == message.Assistant && strings.HasPrefix(strings.ToLower(last.Content().Text), "waiting") && last.IsFinished()
	}, 10*time.Second, 10*time.Millisecond)
	require.True(t, f.entry.runner().HasActiveTurn(f.entry.SessionID), "the session stays held")
}

// finishJob ends a [heldJob] once the subagent waits for it.
func (f *jobFixture) finishJob(t *testing.T) {
	t.Helper()
	f.awaitWaiting(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.env.workingDir, "release"), nil, 0o644))
}

func (f *jobFixture) send(t *testing.T, prompt string) {
	t.Helper()
	call, err := f.c.subAgentCall(f.entry.runner(), f.entry.SessionID, prompt)
	require.NoError(t, err)
	call.QueueOnly = true
	_, err = f.entry.runner().Run(t.Context(), call)
	require.NoError(t, err)
}

func TestSubAgentTakesAMessageWhileWaiting(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "Running.", "waiting", "Never mind, then.", "done")
	f.awaitWaiting(t)
	f.send(t, "skip the tests")
	require.Equal(t, "Never mind, then.", f.answer(t))
	require.Contains(t, f.model.prompts[3], "skip the tests")
}

func TestStoppingAWaitingSubAgentStopsItsJob(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "Running.", "waiting")
	f.awaitWaiting(t)
	require.True(t, f.entry.stop("not needed"))
	require.True(t, f.entry.awaitSettled(10*time.Second))
	require.True(t, f.job.IsDone())
}

// A job killed by hand reports nothing, so the wait must notice by itself.
func TestKilledJobEndsTheWait(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "Running.", "waiting")
	f.awaitWaiting(t)
	require.NoError(t, shell.GetBackgroundShellManager().Kill(t.Context(), f.job.ID))
	require.Equal(t, "Running.", f.answer(t))
}

func TestWordyWaitingStillWaits(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, heldJob, "noop", "Tests are running.", "Waiting for the tests.", "All tests pass.")
	f.finishJob(t)
	require.Equal(t, "All tests pass.", f.answer(t))
}

func TestUnclearReplyKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "The full answer.", "Okay.", "Okay.")
	require.Equal(t, "The full answer.", f.answer(t))
	require.True(t, f.job.IsDone())
}

func TestUnclearReplyIsAskedAgain(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, heldJob, "noop", "Running.", "I still need its result.", "waiting", "All tests pass.")
	f.finishJob(t)
	require.Equal(t, "All tests pass.", f.answer(t))
}

func TestReadJobReply(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]jobReply{
		"waiting": jobReplyWaiting, "**Waiting.**": jobReplyWaiting, "Still waiting for the tests.": jobReplyWaiting,
		"I'll wait.": jobReplyWaiting, "I’m waiting on it": jobReplyWaiting, "Waiting, please.": jobReplyWaiting,
		"done": jobReplyDone, "`Done`": jobReplyDone, "Done, no need to wait.": jobReplyDone, "All done, not waiting.": jobReplyDone,
		"": jobReplyUnclear, "Okay.": jobReplyUnclear, "No need to wait.": jobReplyUnclear, "Not done yet.": jobReplyUnclear,
		"I'm not waiting for it. Done.": jobReplyUnclear, "I still need its result.": jobReplyUnclear, "Waiting is not needed.": jobReplyUnclear,
	} {
		got, _ := readJobReply(text)
		require.Equal(t, want, got, text)
	}
}

// Looking at the job before replying does not make the reply an answer.
func TestReplyAfterWorkIsNotTheAnswer(t *testing.T) {
	t.Parallel()
	for name, replies := range map[string][]string{
		"done":              {"noop", "done"},
		"waiting then done": {"noop", "waiting", "Never mind.", "done"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := startSubAgentWithJob(t, "sleep 60", append([]string{"noop", "The full answer."}, replies...)...)
			if len(replies) > 2 {
				f.awaitWaiting(t)
				f.send(t, "stop it")
				require.Equal(t, "Never mind.", f.answer(t))
				return
			}
			require.Equal(t, "The full answer.", f.answer(t))
		})
	}
}

func TestKilledJobAfterTheQuestionKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	f := startJobFixture(t, "sleep 60", func(f *jobFixture) {
		f.again = func() { _ = shell.GetBackgroundShellManager().Kill(context.Background(), f.job.ID) }
	}, "noop", "The full answer.", "noop", "done")
	require.Equal(t, "The full answer.", f.answer(t))
}

// Compaction during the question must not turn it into the original task.
func TestQuestionSurvivesCompaction(t *testing.T) {
	t.Parallel()
	f := startJobFixture(t, "sleep 60", func(f *jobFixture) { f.model.fullAt = 2 },
		"noop", "The old answer.", "noop", "The new answer.", "done")
	require.Equal(t, "The new answer.", f.answer(t))
	require.Contains(t, f.model.prompts[3], "still running", "the question is asked again")
	require.NotContains(t, f.model.prompts[3], "do it")
}

func TestLaterFailureKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	// The script ends when the report comes in, which fails that turn.
	f := startSubAgentWithJob(t, heldJob, "noop", "The full answer.", "waiting")
	f.finishJob(t)
	answer := f.answer(t)
	require.Contains(t, answer, "the script has no step")
	require.Contains(t, answer, "The full answer.")
}

func keeperTurn(text string) turnOutcome {
	content := fantasy.ResponseContent{fantasy.TextContent{Text: text}}
	step := fantasy.StepResult{Response: fantasy.Response{Content: content, FinishReason: fantasy.FinishReasonStop}}
	return turnOutcome{result: &fantasy.AgentResult{Steps: []fantasy.StepResult{step}, Response: step.Response}}
}

func TestKeeperTellsAnswersFromReplies(t *testing.T) {
	t.Parallel()
	failure := errors.New("overloaded")
	joined := func(out turnOutcome) turnOutcome { out.joined = true; return out }
	for name, tt := range map[string]struct {
		out    turnOutcome
		answer string
		err    error
		phase  keeperPhase
	}{
		"question failed":              {turnOutcome{err: failure}, "The full answer.", nil, keeperOver},
		"message joined and failed":    {joined(turnOutcome{err: failure}), "The full answer.", failure, keeperOver},
		"message joined and answered":  {joined(keeperTurn("Will do.")), "Will do.", nil, keeperWorking},
		"message joined, then done":    {joined(keeperTurn("done")), "The full answer.", nil, keeperOver},
		"message joined, done and all": {joined(keeperTurn("Done, lint is clean.")), "Done, lint is clean.", nil, keeperWorking},
		"message joined, waiting":      {joined(keeperTurn("waiting")), "The full answer.", nil, keeperWaiting},
		"empty reply":                  {keeperTurn(""), "The full answer.", nil, keeperWorking},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var call SessionAgentCall
			k := &subAgentKeeper{}
			k.turnEnded(call, keeperTurn("The full answer."))
			k.turnEnded(call.ask("?"), tt.out)
			require.Equal(t, tt.answer, k.answer)
			require.Equal(t, tt.err, k.err)
			require.Equal(t, tt.phase, k.phase)
			if tt.err != nil {
				require.Equal(t, tt.answer, k.turn.earlier)
			}
		})
	}
}

// A message sent while a subagent wraps up gets its own turn after the report.
func TestWrapUpKeepsItsReport(t *testing.T) {
	t.Parallel()
	r := &turnRecorder{}
	r.turnEnded(SessionAgentCall{}, keeperTurn("The report."))
	r.turnEnded(SessionAgentCall{}, keeperTurn("Also did that."))
	require.Len(t, r.turns, 2)
	require.Equal(t, "The report.", subAgentResponse(r.turns[0]).Content)
}

// What a subagent's own search finds goes to that subagent, not to the main
// agent running in its session.
func TestNestedReportReachesTheWaitingSubAgent(t *testing.T) {
	t.Parallel()
	f := startSubAgentWithJob(t, "sleep 60", "noop", "Running.", "waiting", "Found it.", "done")
	f.awaitWaiting(t)
	handedOver := f.c.reports.add(f.entry.SessionID)
	f.c.deliverReport(f.entry.SessionID, reportDelivery{message.SubAgentReport{Label: "search", Output: "the-findings"}, handedOver})
	require.Equal(t, "Found it.", f.answer(t))
	require.Contains(t, f.model.prompts[3], "the-findings")
}

// limitKeeper keeps a run going for as long as it has steps left.
type limitKeeper struct{ steps []int }

func (k *limitKeeper) turnEnded(_ SessionAgentCall, out turnOutcome) {
	k.steps = append(k.steps, out.stepsTaken)
}

func (k *limitKeeper) next(_ context.Context, call SessionAgentCall) (*SessionAgentCall, bool) {
	if len(k.steps) == 3 || call.stepLimit.Load() {
		return nil, false
	}
	return new(call.followUp("go on", "")), false
}

func TestStepLimitCoversTheWholeRun(t *testing.T) {
	t.Parallel()
	agent, model, _, sess := todoAgent(t, "noop", "One.", "noop", "Two.", "noop", "Three.")
	keeper := &limitKeeper{}
	limited := new(atomic.Bool)
	_, err := agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "go", MaxSteps: 3, keeper: keeper, stepLimit: limited})
	require.NoError(t, err)
	require.Equal(t, []int{2, 3}, keeper.steps)
	require.True(t, limited.Load())
	require.Len(t, model.prompts, 3)
}
