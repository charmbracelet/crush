package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/stringext"
)

// HostedShellCommand is the hidden Crush subcommand an editor's terminal
// starts to run a command in Crush's own shell.
const HostedShellCommand = "__shell"

// hostedShellEnv carries the [HostedShell] to the subcommand. It is data in
// the environment, not an argument, as editors may pass arguments through a
// shell of their own.
const hostedShellEnv = "CRUSH_HOSTED_SHELL"

// maxHostedShell bounds the encoded [HostedShell]: Windows allows 32767
// characters in a variable, and Linux 128 KiB.
const maxHostedShell = 30000

// HostedShell is a command and the rules Crush's shell runs it under, for
// another Crush process to run just as this one would.
type HostedShell struct {
	Command    string              `json:"command"`
	WorkingDir string              `json:"working_dir"`
	Coreutils  shell.CoreutilsMode `json:"coreutils,omitempty"`
	// HardenGit is set for a command nobody approved.
	HardenGit bool `json:"harden_git,omitempty"`
	// Unrestricted lifts the block list, as Sysadmin mode does.
	Unrestricted bool `json:"unrestricted,omitempty"`
	// Blocked is the list of dangerous commands. ApprovedNames and
	// ApprovedWrappers are what the user approved of it.
	Blocked          []string   `json:"blocked,omitempty"`
	ApprovedNames    []string   `json:"approved_names,omitempty"`
	ApprovedWrappers [][]string `json:"approved_wrappers,omitempty"`
}

// Encode returns the environment entry that hands s to the subcommand. It
// reports false when s is too long for one.
func (s HostedShell) Encode() (string, bool) {
	data, err := json.Marshal(s)
	if err != nil {
		return "", false
	}
	value := base64.StdEncoding.EncodeToString(data)
	return hostedShellEnv + "=" + value, len(value) <= maxHostedShell
}

// blockFuncs rebuilds the block list s describes.
func (s HostedShell) blockFuncs() []shell.BlockFunc {
	if s.Unrestricted {
		return nil
	}
	return shell.Approve(blockFuncs(s.Blocked), shell.CommandCheck{Names: s.ApprovedNames, Wrappers: s.ApprovedWrappers})
}

// runHostedShell runs the [HostedShell] in this process's environment.
func runHostedShell(ctx context.Context, stdout, stderr io.Writer) error {
	value := os.Getenv(hostedShellEnv)
	if value == "" {
		return errors.New("no command to run")
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return fmt.Errorf("could not decode the command: %w", err)
	}
	var s HostedShell
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("could not decode the command: %w", err)
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, hostedShellEnv+"=") {
			env = append(env, kv)
		}
	}
	// gpg asks for passphrases through the Crush that sent the command.
	pinentry.UseHost()
	// The shell clears the prompt scope it inherits, and this one is ours:
	// it leads password prompts back to the Crush that sent the command.
	if scope := os.Getenv(credprompt.ScopeEnv); scope != "" {
		ctx = shell.WithEnv(ctx, credprompt.ScopeEnv+"="+scope)
	}
	return shell.NewShell(&shell.Options{
		WorkingDir: s.WorkingDir,
		Env:        env,
		BlockFuncs: s.blockFuncs(),
		Coreutils:  s.Coreutils,
		HardenGit:  s.HardenGit,
	}).ExecStream(ctx, s.Command, stdout, stderr)
}

// hostedShellWorker is the argument that makes the subcommand run the
// command itself, rather than start and watch over the process that does.
const hostedShellWorker = "worker"

// HostedShellMain is the [HostedShellCommand] subcommand. It returns the exit
// code of the command it ran.
//
// An editor may kill it outright, which would leave the command running, as
// commands get a session of their own. So a second process, out of the
// editor's reach, runs the command, and stops it once the pipe from this one
// closes.
func HostedShellMain(ctx context.Context, args []string) int {
	var err error
	if len(args) == 1 && args[0] == hostedShellWorker {
		workerCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		// Writing to a terminal that is gone must not end this process before
		// it has stopped the command. Commands don't inherit this, as they
		// would if the signal were ignored.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
		err = runHostedShell(workerCtx, os.Stdout, os.Stderr)
	} else {
		err = superviseHostedShell(ctx)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return max(exit.ExitCode(), 1)
	}
	if err != nil && !shell.IsExitStatus(err) {
		fmt.Fprintln(os.Stderr, stringext.PrintableError(err))
	}
	return shell.ExitCode(err)
}

func superviseHostedShell(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, HostedShellCommand, hostedShellWorker) //nolint:noctx // Closing its stdin stops it.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	shell.DetachProcess(cmd)
	alive, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = alive.Close() })
	defer stop()
	return cmd.Wait()
}
