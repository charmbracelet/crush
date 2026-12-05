package pluginhost

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/stretchr/testify/require"
)

func runJob(t *testing.T, job Job) Result {
	t.Helper()
	if job.Dir == "" {
		job.Dir = t.TempDir()
	}
	return Run(t.Context(), job)
}

// fakeCrush puts an executable named crush, which echoes its arguments, in a
// directory of its own and returns that directory.
func fakeCrush(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows PATH lookup requires an extension-matched binary")
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "crush"), []byte("#!/bin/sh\necho real crush \"$@\"\n"), 0o755))
	return bin
}

func TestRunRecordsActionsInOrder(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: `
crush prompt hello   world
crush notify --warn careful
crush widget w some text
crush widget w --clear
printf 'a\nb\n' | crush prompt
echo done | crush notify --error
printf 'x\n\n' | crush widget w
crush widget w
crush notify in the background & wait
`})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{
		Prompt{Text: "hello world"},
		Notify{Level: LevelWarn, Text: "careful"},
		SetWidget{Name: "w", Text: "some text"},
		SetWidget{Name: "w", Clear: true},
		Prompt{Text: "a\nb"},
		Notify{Level: LevelError, Text: "done"},
		SetWidget{Name: "w", Text: "x"},
		SetWidget{Name: "w"},
		Notify{Level: LevelInfo, Text: "in the background"},
	}, res.Actions)
}

func TestRunNotifyFlags(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: `
crush notify plain
crush notify --error --success done
crush notify -- --warn is text
`})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{
		Notify{Level: LevelInfo, Text: "plain"},
		Notify{Level: LevelSuccess, Text: "done"},
		Notify{Level: LevelInfo, Text: "--warn is text"},
	}, res.Actions)
}

func TestRunDropsEmptyPromptsAndNotifications(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: `
crush prompt
crush prompt "  "
printf '\n\n' | crush prompt
crush notify --warn
echo | crush notify
`})
	require.NoError(t, res.Err)
	require.Empty(t, res.Actions)
}

func TestRunExpandsPromptAfterCommand(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{
		Command: `crush notify first`,
		Prompt:  `Tell me about $topic and $(echo dogs)`,
		Params:  map[string]string{"topic": "cats"},
	})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{
		Notify{Level: LevelInfo, Text: "first"},
		Prompt{Text: "Tell me about cats and dogs"},
	}, res.Actions)
}

// Prompts are full of Markdown code spans; backticks must read as written
// rather than run as commands, while $(...) still does.
func TestRunKeepsBackticksInPrompts(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Prompt: "Review `main.go` (\\`go vet\\` too, \\\\) on $(echo main)"})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{Prompt{Text: "Review `main.go` (`go vet` too, \\) on main"}}, res.Actions)
}

func TestRunSkipsPromptThatExpandsToNothing(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Prompt: "  $nothing\n\n$(printf ' ')\n"})
	require.NoError(t, res.Err)
	require.Empty(t, res.Actions)
}

func TestRunParamsNeverRunAsCode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	res := runJob(t, Job{
		Command: `echo "$evil" "${NotAVar-unset}"`,
		Prompt:  `Look at $evil`,
		Params:  map[string]string{"evil": "$(touch pwned)", "NotAVar": "x"},
		Dir:     dir,
	})
	require.NoError(t, res.Err)
	require.Equal(t, "$(touch pwned) unset", res.Output)
	require.Equal(t, []Action{Prompt{Text: "Look at $(touch pwned)"}}, res.Actions)
	require.NoFileExists(t, filepath.Join(dir, "pwned"))
}

func TestRunFailedCommandSendsNoPrompt(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{
		Command: `crush notify before
echo partial
printf '\n  no remote  \nmore\n' >&2
exit 3`,
		Prompt: "never",
	})
	require.EqualError(t, res.Err, "exited with code 3: no remote")
	require.Equal(t, "partial", res.Output)
	require.Equal(t, []Action{Notify{Level: LevelInfo, Text: "before"}}, res.Actions)
}

func TestRunCapsQuotedStderrLine(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{
		Command: `echo "$long" >&2; exit 1`,
		Params:  map[string]string{"long": strings.Repeat("x", 300)},
	})
	require.EqualError(t, res.Err, "exited with code 1: "+strings.Repeat("x", maxErrLine-1)+"…")
}

func TestRunEnvironment(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	source := filepath.Join(t.TempDir(), "plugin.sh")
	res := runJob(t, Job{
		Trigger:   TriggerPalette,
		Name:      "deploy",
		SessionID: "session-1",
		Source:    source,
		Dir:       dir,
		Env:       map[string]string{"GREETING": "hi", "CRUSH_TRIGGER": "spoofed"},
		Command:   `printf '%s\n' "$CRUSH_TRIGGER" "$CRUSH_TRIGGER_NAME" "$CRUSH_SESSION_ID" "$CRUSH_PLUGIN_DIR" "$CRUSH_PROJECT_DIR" "$CRUSH_VERSION" "$CRUSH" "$GREETING"`,
	})
	require.NoError(t, res.Err)
	require.Equal(t, strings.Join([]string{"palette", "deploy", "session-1", filepath.Dir(source), dir, version.Version, "1", "hi"}, "\n"), res.Output)
}

func TestRunTrimsOutput(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: `printf '  12:00\n\n\n'`})
	require.NoError(t, res.Err)
	require.Equal(t, "  12:00", res.Output)
}

// A job has no input, but builtins that read stdin unconditionally, like
// jq, must still run.
func TestRunGivesJobsAnEmptyStdin(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: `jq -n '1 + 1' && jq . >/dev/null && echo read`})
	require.NoError(t, res.Err)
	require.Equal(t, "2\nread", res.Output)
}

func TestRunTimeout(t *testing.T) {
	t.Parallel()

	start := time.Now()
	res := runJob(t, Job{Command: "crush notify started\nsleep 5", Prompt: "never", Timeout: 200 * time.Millisecond})
	require.EqualError(t, res.Err, "timed out after 200ms")
	require.Less(t, time.Since(start), 3*time.Second)
	require.Equal(t, []Action{Notify{Level: LevelInfo, Text: "started"}}, res.Actions)
}

func TestRunTimeoutDropsInputCutShort(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{Command: "{ echo partial; sleep 5; } | crush prompt", Timeout: 200 * time.Millisecond})
	require.EqualError(t, res.Err, "timed out after 200ms")
	require.Empty(t, res.Actions)
}

func TestRunCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := Run(ctx, Job{Command: "echo hi", Dir: t.TempDir()})
	require.ErrorIs(t, res.Err, context.Canceled)
}

func TestRunAbandonsAStuckInterpreter(t *testing.T) {
	release := make(chan struct{})
	original := runShell
	runShell = func(context.Context, shell.RunOptions) error {
		<-release
		return nil
	}
	t.Cleanup(func() {
		runShell = original
		close(release)
	})

	start := time.Now()
	res := runJob(t, Job{Command: "true", Prompt: "never", Timeout: 50 * time.Millisecond})
	require.EqualError(t, res.Err, "timed out after 50ms")
	require.Less(t, time.Since(start), 3*time.Second)
}

func TestCrushBuiltinUsageErrors(t *testing.T) {
	t.Parallel()

	for _, command := range []string{"crush widget", "crush widget --clear", "crush notify --loud hi"} {
		res := runJob(t, Job{Command: command})
		require.ErrorContains(t, res.Err, "exited with code 2: usage: crush ", command)
		require.Empty(t, res.Actions, command)
	}
}

func TestCrushBuiltinPassesThroughOutsideJobs(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	err := shell.Run(t.Context(), shell.RunOptions{
		Command: "crush prompt hi",
		Cwd:     t.TempDir(),
		Env:     []string{"PATH=" + fakeCrush(t)},
		Stdout:  &stdout,
	})
	require.NoError(t, err)
	require.Equal(t, "real crush prompt hi\n", stdout.String())
}

func TestCrushBuiltinPassesThroughOtherVerbs(t *testing.T) {
	t.Parallel()

	res := runJob(t, Job{
		Command: "crush --version\ncrush\ncrush run hi\ncrush prompt hi",
		Env:     map[string]string{"PATH": fakeCrush(t)},
	})
	require.NoError(t, res.Err)
	require.Equal(t, "real crush --version\nreal crush\nreal crush run hi", res.Output)
	require.Equal(t, []Action{Prompt{Text: "hi"}}, res.Actions)
}

// A crushrc may reword a plugin's prompt: the prompt then finds files next to
// the crushrc while the plugin's command still finds its own.
func TestRunGivesCommandAndPromptTheirOwnPluginFile(t *testing.T) {
	t.Parallel()

	plugin := filepath.Join(t.TempDir(), "plugin.sh")
	crushrc := filepath.Join(t.TempDir(), "crushrc")
	res := runJob(t, Job{
		Command:      `crush notify "$CRUSH_PLUGIN_FILE"`,
		Prompt:       `from $CRUSH_PLUGIN_FILE`,
		Source:       plugin,
		PromptSource: crushrc,
	})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{Notify{Level: LevelInfo, Text: plugin}, Prompt{Text: "from " + crushrc}}, res.Actions)

	res = runJob(t, Job{Prompt: `from $CRUSH_PLUGIN_FILE`, Source: plugin})
	require.NoError(t, res.Err)
	require.Equal(t, []Action{Prompt{Text: "from " + plugin}}, res.Actions, "without its own source the prompt shares the command's")
}
