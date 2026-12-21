package tools

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

type BashParams struct {
	Description         string `json:"description" description:"What it does, under ~30 characters"`
	Command             string `json:"command"`
	WorkingDir          string `json:"working_dir,omitempty" description:"Defaults to the project directory"`
	RunInBackground     bool   `json:"run_in_background,omitempty" description:"Start it as a background job"`
	AutoBackgroundAfter int    `json:"auto_background_after,omitempty" description:"Seconds before it moves to the background (default 60)"`
}

type BashPermissionsParams struct {
	Description         string `json:"description"`
	Command             string `json:"command"`
	WorkingDir          string `json:"working_dir"`
	RunInBackground     bool   `json:"run_in_background"`
	AutoBackgroundAfter int    `json:"auto_background_after"`
	// SessionProgram is set when "allow for session" would approve every
	// later call of this program rather than only this exact command, so
	// the prompt can say so.
	SessionProgram string `json:"session_program,omitempty"`
}

type BashResponseMetadata struct {
	StartTime        int64  `json:"start_time"`
	EndTime          int64  `json:"end_time"`
	Description      string `json:"description"`
	WorkingDirectory string `json:"working_directory"`
	Background       bool   `json:"background,omitempty"`
	ShellID          string `json:"shell_id,omitempty"`
	// Output is set only in sessions saved before the output was kept
	// once, in the result content; use BashDisplayOutput to read it.
	Output string `json:"output,omitempty"`
}

const (
	BashToolName = "bash"

	DefaultAutoBackgroundAfter = 60 // Commands taking longer automatically become background jobs
	MaxOutputLength            = 30000
	BashNoOutput               = "no output"

	// backgroundFastFailWait is how long a background command is watched
	// for an early exit before it is reported as a running job.
	backgroundFastFailWait = time.Second
)

//go:embed bash.md.tpl
var bashDescriptionTmpl []byte

var bashDescriptionTpl = template.Must(
	template.New("bashDescription").
		Parse(string(bashDescriptionTmpl)),
)

type bashDescriptionData struct {
	BannedCommands  string
	MaxOutputLength int
	Attribution     config.Attribution
	ModelID         string
	RgAvailable     bool
	GhAvailable     bool
	JobReports      bool
	Coreutils       bool
	Terminal        bool
}

// defaultBlockedCommands is the built-in dangerous-command list. It is a
// default, not a hardcoded policy: the `permissions` config block can add
// to it and take away from it (see resolveBlockedCommands).
var defaultBlockedCommands = []string{
	// Network/Download tools
	"alias",
	"aria2c",
	"axel",
	"chrome",
	"curl",
	"curlie",
	"firefox",
	"http-prompt",
	"httpie",
	"links",
	"lynx",
	"nc",
	"safari",
	"scp",
	"ssh",
	"telnet",
	"w3m",
	"wget",
	"xh",

	// System administration
	"doas",
	"su",
	"sudo",

	// Indirect execution. eval and xargs run commands the check can't see;
	// env and nohup are looked through, so these only catch them bare.
	"env",
	"eval",
	"nohup",
	"xargs",

	// Package managers
	"apk",
	"apt",
	"apt-cache",
	"apt-get",
	"dnf",
	"dpkg",
	"emerge",
	"home-manager",
	"makepkg",
	"opkg",
	"pacman",
	"paru",
	"pkg",
	"pkg_add",
	"pkg_delete",
	"portage",
	"rpm",
	"yay",
	"yum",
	"zypper",

	// System modification
	"at",
	"batch",
	"chkconfig",
	"crontab",
	"fdisk",
	"mkfs",
	"mount",
	"parted",
	"service",
	"systemctl",
	"umount",

	// Network configuration
	"firewall-cmd",
	"ifconfig",
	"ip",
	"iptables",
	"netstat",
	"pfctl",
	"route",
	"ufw",
}

// resolveBlockedCommands returns the effective dangerous-command list:
// the built-in defaults plus perms.BlockedCommands, minus
// perms.AllowedCommands.
//
// The built-in order is preserved and user additions are appended. The list is
// embedded verbatim in the tool description, so it has to be deterministic, but
// sorting it would scramble the category grouping the defaults are written in
// and churn the prompt for every existing user.
func resolveBlockedCommands(perms *config.Permissions) []string {
	if perms == nil {
		return slices.Clone(defaultBlockedCommands)
	}
	// Both sides are normalized the way the block list itself matches, so a
	// config entry spelled "/usr/bin/CURL" or " curl " lines up with the
	// "curl" already on the list. Without this, allowing a command by a
	// slightly different spelling did nothing at all, which is the worst way
	// for a permission setting to be wrong: it looks applied.
	allowed := make(map[string]struct{}, len(perms.AllowedCommands))
	for _, cmd := range perms.AllowedCommands {
		allowed[shell.NormalizeCommandName(cmd)] = struct{}{}
	}

	blocked := make([]string, 0, len(defaultBlockedCommands)+len(perms.BlockedCommands))
	blocked = append(blocked, defaultBlockedCommands...)
	for _, cmd := range perms.BlockedCommands {
		if name := shell.NormalizeCommandName(cmd); name != "" {
			blocked = append(blocked, name)
		}
	}
	blocked = slices.DeleteFunc(blocked, func(c string) bool {
		_, ok := allowed[shell.NormalizeCommandName(c)]
		return ok
	})

	seen := make(map[string]struct{}, len(blocked))
	deduped := blocked[:0]
	for _, cmd := range blocked {
		if _, dup := seen[cmd]; dup {
			continue
		}
		seen[cmd] = struct{}{}
		deduped = append(deduped, cmd)
	}
	return deduped
}

func bashDescription(attribution *config.Attribution, modelID string, blocked []string, jobReports bool, coreutils shell.CoreutilsMode, terminal bool) string {
	var out bytes.Buffer
	if err := bashDescriptionTpl.Execute(&out, bashDescriptionData{
		BannedCommands:  strings.Join(blocked, ", "),
		MaxOutputLength: MaxOutputLength,
		Attribution:     *attribution,
		ModelID:         modelID,
		RgAvailable:     getRg() != "",
		GhAvailable:     ghAvailable,
		JobReports:      jobReports,
		Coreutils:       coreutils != shell.CoreutilsOff,
		Terminal:        terminal,
	}); err != nil {
		// this should never happen.
		panic("failed to execute bash description template: " + err.Error())
	}
	return out.String()
}

// blockFuncs builds the block list from the resolved dangerous commands.
// The flat command list is configurable; the argument blockers below are
// structural rules about specific flags rather than a list of binaries, so
// they stay built in.
func blockFuncs(blocked []string) []shell.BlockFunc {
	return []shell.BlockFunc{
		shell.CommandsBlocker(blocked),
		shell.OpaqueWrapperBlocker(),

		// System package managers
		shell.ArgumentsBlocker("apk", []string{"add"}, nil),
		shell.ArgumentsBlocker("apt", []string{"install"}, nil),
		shell.ArgumentsBlocker("apt-get", []string{"install"}, nil),
		shell.ArgumentsBlocker("dnf", []string{"install"}, nil),
		shell.ArgumentsBlocker("pacman", nil, []string{"-S"}),
		shell.ArgumentsBlocker("pkg", []string{"install"}, nil),
		shell.ArgumentsBlocker("yum", []string{"install"}, nil),
		shell.ArgumentsBlocker("zypper", []string{"install"}, nil),

		// Language-specific package managers
		shell.ArgumentsBlocker("brew", []string{"install"}, nil),
		shell.ArgumentsBlocker("cargo", []string{"install"}, nil),
		shell.ArgumentsBlocker("gem", []string{"install"}, nil),
		shell.ArgumentsBlocker("go", []string{"install"}, nil),
		shell.ArgumentsBlocker("npm", []string{"install"}, []string{"--global"}),
		shell.ArgumentsBlocker("npm", []string{"install"}, []string{"-g"}),
		shell.ArgumentsBlocker("pip", []string{"install"}, []string{"--user"}),
		shell.ArgumentsBlocker("pip3", []string{"install"}, []string{"--user"}),
		shell.ArgumentsBlocker("pnpm", []string{"add"}, []string{"--global"}),
		shell.ArgumentsBlocker("pnpm", []string{"add"}, []string{"-g"}),
		shell.ArgumentsBlocker("yarn", []string{"global", "add"}, nil),

		// `go test -exec` can run arbitrary commands
		shell.ArgumentsBlocker("go", []string{"test"}, []string{"-exec"}),
	}
}

// NewBashTool returns the bash tool. Every shell it starts is tagged with
// the scope jobs gives it, so the job tools can find it and the owner can
// stop it with [shell.BackgroundShellManager.KillOwned]. env returns the
// environment commands start with. terminal says whether the agent also
// has the terminal tool, which bash then sends interactive commands to.
func NewBashTool(permissions permission.Service, workingDir, spillDir string, attribution *config.Attribution, modelID string, maxBackgroundJobs int, coreutils shell.CoreutilsMode, perms *config.Permissions, jobs BackgroundJobs, progress pubsub.Publisher[ToolProgress], env func() []string, terminal bool) fantasy.AgentTool {
	blocked := resolveBlockedCommands(perms)
	userSafe := userSafeCommands(perms)
	return fantasy.NewAgentTool(
		BashToolName,
		string(bashDescription(attribution, modelID, blocked, jobs.Reports(), coreutils, terminal)),
		func(ctx context.Context, params BashParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Command == "" {
				return fantasy.NewTextErrorResponse("missing command"), nil
			}

			// Determine working directory
			execWorkingDir := cmp.Or(params.WorkingDir, workingDir)

			// Check whether the command is dangerous so we can surface a
			// warning in the permission dialog.
			check := shell.CheckCommand(params.Command, blockFuncs(blocked))
			auto, gitReason := autoApproved(ctx, params.Command, execWorkingDir, check, userSafe)

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for executing shell command")
			}
			mode := permissions.PermissionMode()
			if !auto {
				if check.Matched && mode.RefusesDangerous() {
					return fantasy.NewTextErrorResponse(yoloBlockedMessage(check, blocked)), nil
				}

				// Path is only the working directory here, so key the
				// session grant to the program being run, or to the exact
				// command when a program-wide grant would be too broad.
				grantKey := bashGrantKey(params.Command, check.Matched)
				permParams := BashPermissionsParams{
					Description:         params.Description,
					Command:             params.Command,
					WorkingDir:          params.WorkingDir,
					RunInBackground:     params.RunInBackground,
					AutoBackgroundAfter: params.AutoBackgroundAfter,
				}
				description := fmt.Sprintf("Execute command: %s", params.Command)
				if grantKey != params.Command {
					permParams.SessionProgram = grantKey
					description += fmt.Sprintf(" (allow for session allows every `%s` command)", grantKey)
				}
				p, err := permissions.Request(
					ctx,
					permission.CreatePermissionRequest{
						SessionID:   sessionID,
						Path:        execWorkingDir,
						ToolCallID:  call.ID,
						ToolName:    BashToolName,
						Action:      "execute",
						Description: description,
						Params:      permParams,
						Danger:      cmp.Or(check.Reason, gitReason),
						GrantKey:    grantKey,
					},
				)
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !p {
					return PermissionDeniedResponse(permissions, call.ID), nil
				}
			}

			// A match reaching here was approved at a prompt. Waive exactly
			// what the prompt showed and keep the block list for
			// everything else, so approving one command cannot carry
			// another on the line past it.
			var blocksToUse []shell.BlockFunc
			if mode != permission.PermissionModeSysadmin {
				blocksToUse = shell.Approve(blockFuncs(blocked), check)
			}
			// An editor runs the command in a terminal of its own, where the
			// user watches it, when its shell enforces nothing Crush would:
			// the user is asked, or blocks nothing, and the command runs
			// exactly what the check saw.
			host := hostFor(ctx, HostRun)
			if host != nil && !(mode == permission.PermissionModeSysadmin || mode == permission.PermissionModeNormal && shell.IsStatic(params.Command)) {
				host = nil
			}
			if host != nil && !params.RunInBackground {
				return runOnHost(ctx, host, params, sessionID, call.ID, execWorkingDir, spillDir)
			}
			scope, err := jobs.Scope(ctx)
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}
			reporter := newProgressReporter(ctx, progress, sessionID, call.ID)
			shellOpts := &shell.Options{
				WorkingDir: execWorkingDir,
				Env:        env(),
				BlockFuncs: blocksToUse,
				Coreutils:  coreutils,
				// Nobody approved this command, so git runs hardened.
				HardenGit: auto,
			}
			if host != nil {
				shellOpts.Run = hostJob(host, CommandRequest{
					SessionID:   sessionID,
					ToolCallID:  call.ID,
					Command:     params.Command,
					WorkingDir:  execWorkingDir,
					OutputLimit: hostOutputLimit,
				})
			}
			return executeBashCommand(ctx, params, shellOpts, spillDir, maxBackgroundJobs, jobs, scope, reporter)
		},
	)
}

// autoApproved reports whether command may run without a prompt: it is
// read-only, the block list doesn't name it, and any git it runs sees only
// inert repository config. gitReason says why git config stopped it.
func autoApproved(ctx context.Context, command, dir string, check shell.CommandCheck, userSafe []safeCommand) (ok bool, gitReason string) {
	programs, safe := safeCommandsIn(command, userSafe)
	if !safe || check.Matched {
		return false, ""
	}
	if slices.Contains(programs, "git") {
		if reason, untrusted := shell.UntrustedGitConfig(ctx, dir); untrusted {
			return false, reason
		}
	}
	return true, ""
}

// yoloBlockedMessage names the way out so the model doesn't retry variations.
// `permissions unblock` only lifts the flat command list, so it is offered
// only for commands on it; the argument rules have no switch of their own.
func yoloBlockedMessage(check shell.CommandCheck, blocked []string) string {
	var fix string
	unblockable := slices.DeleteFunc(slices.Clone(check.Names), func(name string) bool {
		return !slices.Contains(blocked, name)
	})
	if len(unblockable) > 0 {
		fix += ", or drop it from the block list with `permissions unblock " + strings.Join(unblockable, " ") + "`"
	}
	// A wrapper named by path is opaque only because it may be any file,
	// so the way out is its bare name; anything else needs the wrapper gone.
	// The bare name only helps when no command on the line is refused by
	// name: `nice curl x` is still refused for curl.
	byPath := len(check.Names) == 0 && slices.ContainsFunc(check.Wrappers, shell.OpaqueOnlyByPath)
	hides := slices.ContainsFunc(check.Wrappers, func(argv []string) bool { return !shell.OpaqueOnlyByPath(argv) })
	if byPath {
		fix += ", or call the wrapper by its bare name instead of a path"
	}
	if hides || (check.Hidden && len(check.Wrappers) == 0) {
		fix += ", or run the command without the wrapper"
	}
	return fmt.Sprintf("blocked: %s, and yolo mode blocks dangerous commands without asking. Tell the user: they can switch to normal mode to be asked about it or use sysadmin mode to allow it%s.", check.Blocked(), fix)
}

func executeBashCommand(ctx context.Context, params BashParams, shellOpts *shell.Options, spillDir string, maxBackgroundJobs int, jobs BackgroundJobs, scope shell.JobScope, progress *progressReporter) (fantasy.ToolResponse, error) {
	// If explicitly requested as background, start immediately with detached context
	if params.RunInBackground {
		startTime := time.Now()
		bgManager := shell.GetBackgroundShellManager()
		// Detach from the call's cancellation but keep its values, such as the shell env.
		bgShell, err := bgManager.Start(context.WithoutCancel(ctx), scope, shellOpts, params.Command, params.Description, maxBackgroundJobs)
		if err != nil {
			return fantasy.NewTextErrorResponse("Failed to start background shell: " + err.Error()), nil
		}
		bgShell.MarkBackground()

		// Wait a short time to detect fast failures (blocked commands,
		// syntax errors, etc.), returning early when the command finishes
		// or the call is cancelled. A cancelled call still reports the
		// job, which keeps running detached.
		fastFailTimer := time.NewTimer(backgroundFastFailWait)
		select {
		case <-bgShell.Done():
		case <-fastFailTimer.C:
		case <-ctx.Done():
		}
		fastFailTimer.Stop()
		stdout, stderr, done, execErr := bgShell.GetOutput()

		if done {
			// Command failed or completed very quickly
			bgManager.Remove(bgShell.ID)

			stdout = formatOutput(ctx, stdout, stderr, execErr, spillDir)

			metadata := BashResponseMetadata{
				StartTime:        startTime.UnixMilli(),
				EndTime:          time.Now().UnixMilli(),
				Description:      params.Description,
				Background:       params.RunInBackground,
				WorkingDirectory: bgShell.WorkingDir,
			}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(bashOutput(stdout, bgShell.WorkingDir)), metadata), nil
		}

		// Still running after fast-failure check - return as background job
		jobs.watch(scope, bgShell)
		metadata := BashResponseMetadata{
			StartTime:        startTime.UnixMilli(),
			EndTime:          time.Now().UnixMilli(),
			Description:      params.Description,
			WorkingDirectory: bgShell.WorkingDir,
			Background:       true,
			ShellID:          bgShell.ID,
		}
		response := fmt.Sprintf("Background shell started with ID: %s\n\n%s", bgShell.ID, jobs.nextSteps())
		return fantasy.WithResponseMetadata(fantasy.NewTextResponse(response), metadata), nil
	}

	// Start synchronous execution with auto-background support
	startTime := time.Now()

	// Start with detached context so it can survive if moved to background
	bgManager := shell.GetBackgroundShellManager()
	bgShell, err := bgManager.Start(context.WithoutCancel(ctx), scope, shellOpts, params.Command, params.Description, maxBackgroundJobs)
	if err != nil {
		return fantasy.NewTextErrorResponse("Failed to start shell: " + err.Error()), nil
	}

	// Wait for either completion, auto-background threshold, or context cancellation
	autoBackgroundAfter := cmp.Or(params.AutoBackgroundAfter, DefaultAutoBackgroundAfter)
	autoBackgroundThreshold := time.Duration(autoBackgroundAfter) * time.Second
	timer := time.NewTimer(autoBackgroundThreshold)
	defer timer.Stop()
	progressTicker := time.NewTicker(progressPollInterval)
	defer progressTicker.Stop()

wait:
	for {
		select {
		case <-bgShell.Done():
			break wait
		case <-timer.C:
			break wait
		case <-progressTicker.C:
			progress.report(bgShell)
		case <-ctx.Done():
			// Incoming context was cancelled before we moved to background
			// Kill the shell and return error
			bgManager.Kill(ctx, bgShell.ID)
			return fantasy.ToolResponse{}, ctx.Err()
		}
	}
	stdout, stderr, done, execErr := bgShell.GetOutput()

	if done {
		// Command completed within threshold - return synchronously
		// Remove from background manager since we're returning directly
		// Don't call Kill() as it cancels the context and corrupts the exit code
		bgManager.Remove(bgShell.ID)

		stdout = formatOutput(ctx, stdout, stderr, execErr, spillDir)

		metadata := BashResponseMetadata{
			StartTime:        startTime.UnixMilli(),
			EndTime:          time.Now().UnixMilli(),
			Description:      params.Description,
			Background:       params.RunInBackground,
			WorkingDirectory: bgShell.WorkingDir,
		}
		return fantasy.WithResponseMetadata(fantasy.NewTextResponse(bashOutput(stdout, bgShell.WorkingDir)), metadata), nil
	}

	// Still running - keep as background job
	bgShell.MarkBackground()
	jobs.watch(scope, bgShell)
	metadata := BashResponseMetadata{
		StartTime:        startTime.UnixMilli(),
		EndTime:          time.Now().UnixMilli(),
		Description:      params.Description,
		WorkingDirectory: bgShell.WorkingDir,
		Background:       true,
		ShellID:          bgShell.ID,
	}
	response := fmt.Sprintf("Command is taking longer than expected and has been moved to background.\n\nBackground shell ID: %s\n\n%s", bgShell.ID, jobs.nextSteps())
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(response), metadata), nil
}

// runOnHost runs a command in a terminal of the editor the session runs in
// and waits for it to end.
func runOnHost(ctx context.Context, host Host, params BashParams, sessionID, callID, dir, spillDir string) (fantasy.ToolResponse, error) {
	start := time.Now()
	res, err := host.RunCommand(ctx, CommandRequest{
		SessionID:   sessionID,
		ToolCallID:  callID,
		Command:     params.Command,
		WorkingDir:  dir,
		OutputLimit: hostOutputLimit,
	})
	if err != nil {
		if ctx.Err() != nil {
			return fantasy.ToolResponse{}, ctx.Err()
		}
		return fantasy.NewTextErrorResponse("Failed to run the command in the editor's terminal: " + err.Error()), nil
	}
	output := truncateOutput(ctx, res.Output, spillDir)
	if res.Truncated {
		output = "[earlier output was cut]\n" + output
	}
	switch {
	case res.Signal != "":
		output += "\nKilled by signal " + res.Signal
	case res.ExitCode != nil && *res.ExitCode != 0:
		output += fmt.Sprintf("\nExit code %d", *res.ExitCode)
	}
	metadata := BashResponseMetadata{
		StartTime:        start.UnixMilli(),
		EndTime:          time.Now().UnixMilli(),
		Output:           output,
		Description:      params.Description,
		WorkingDirectory: dir,
	}
	if strings.TrimSpace(output) == "" {
		return fantasy.WithResponseMetadata(fantasy.NewTextResponse(BashNoOutput), metadata), nil
	}
	output += fmt.Sprintf("\n\n<cwd>%s</cwd>", normalizeWorkingDir(dir))
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(output), metadata), nil
}

// hostJob runs a background job in the editor's terminal, where the user
// watches it, passing its output on as it comes.
func hostJob(host Host, req CommandRequest) func(ctx context.Context, stdout, stderr io.Writer) error {
	return func(ctx context.Context, stdout, _ io.Writer) error {
		req.Output = stdout
		res, err := host.RunCommand(ctx, req)
		switch {
		case err != nil:
			return err
		case res.Signal != "":
			return fmt.Errorf("killed by signal %s", res.Signal)
		case res.ExitCode != nil:
			return shell.ExitStatus(*res.ExitCode)
		}
		return nil
	}
}

// hostOutputLimit is the most output, in bytes, an editor's terminal keeps
// of a command, as Crush keeps for its own.
const hostOutputLimit = 4 * MaxOutputLength

// formatOutput joins stdout, stderr, and how the command ended.
func formatOutput(ctx context.Context, stdout, stderr string, execErr error, spillDir string) string {
	stdout = truncateOutput(ctx, stdout, spillDir)
	stderr = truncateOutput(ctx, stderr, spillDir)

	errorMessage := stderr
	if status := shell.Describe(execErr); status != "" {
		if errorMessage != "" {
			errorMessage += "\n"
		}
		errorMessage += status
	}

	hasBothOutputs := stdout != "" && stderr != ""

	if hasBothOutputs {
		stdout += "\n"
	}

	if errorMessage != "" {
		stdout += "\n" + errorMessage
	}

	return stdout
}

// TruncateOutput keeps the head and tail of oversized tool output. The
// dropped middle is written in full to a file under spillDir so the agent
// can read it back rather than losing it for good.
func TruncateOutput(ctx context.Context, content, spillDir string) string {
	// No cluster is wider than it is long in bytes, so content that fits
	// in bytes fits in cells and needs no measuring.
	if len(content) <= MaxOutputLength {
		return content
	}
	width := stringWidth(content)
	if width <= MaxOutputLength {
		return content
	}
	// Hide secrets in what is kept before cutting, which could leave pieces
	// of one too short to recognize.
	if hidden := redact.Window(ctx, content, MaxOutputLength); hidden != content {
		content = hidden
		width = stringWidth(content)
	}
	// Valid UTF-8 without escape sequences is what ansi.Strip returns
	// unchanged, and leaves nothing past the head's cut for ansi.Truncate
	// to keep.
	plain := strings.IndexByte(content, ansi.ESC) < 0 && utf8.ValidString(content)

	halfLength := MaxOutputLength / 2
	start := content
	if width > halfLength {
		start = truncateHead(content, halfLength, plain)
	}
	end := ansi.TruncateLeft(content, width-halfLength, "")

	truncatedLinesCount := max(strings.Count(content, "\n")-strings.Count(start, "\n")-strings.Count(end, "\n"), 0)
	marker := fmt.Sprintf("... [%d lines truncated] ...", truncatedLinesCount)
	stripped := content
	if !plain {
		stripped = ansi.Strip(content)
	}
	if path, err := shell.SpillOutput(stripped, spillDir); err == nil {
		marker = fmt.Sprintf("... [%d lines truncated, full output: %s] ...", truncatedLinesCount, path)
	} else {
		slog.Debug("Could not spill tool output", "dir", spillDir, "error", err)
	}
	return fmt.Sprintf("%s\n\n%s\n\n%s", start, marker, end)
}

func truncateOutput(ctx context.Context, content, spillDir string) string {
	return TruncateOutput(ctx, content, spillDir)
}

// bashOutput is the result content for a finished command's output, which
// BashDisplayOutput reads back.
func bashOutput(output, workingDir string) string {
	if output == "" {
		return BashNoOutput
	}
	return output + fmt.Sprintf("\n\n<cwd>%s</cwd>", normalizeWorkingDir(workingDir))
}

// BashDisplayOutput returns the command output a bash result shows the
// user. Older sessions kept a copy in the metadata; newer ones keep it only
// in the content bashOutput writes, behind any redaction note and ahead of
// whatever hooks appended after it.
func BashDisplayOutput(content string, meta BashResponseMetadata) string {
	if meta.Output != "" {
		return meta.Output
	}
	if content == BashNoOutput {
		return ""
	}
	content = redact.StripNote(content)
	if i := strings.LastIndex(content, "\n\n<cwd>"); i >= 0 && strings.Contains(content[i:], "</cwd>") {
		return content[:i]
	}
	return content
}

func normalizeWorkingDir(path string) string {
	if runtime.GOOS == "windows" {
		path = strings.ReplaceAll(path, fsext.WindowsWorkingDirDrive(), "")
	}
	return filepath.ToSlash(path)
}
