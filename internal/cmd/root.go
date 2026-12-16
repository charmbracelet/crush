package cmd

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	fang "charm.land/fang/v2"
	"charm.land/lipgloss/v2"
	"charm.land/tone"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/lock"
	crushlog "github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/projects"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/exitbanner"
	ui "github.com/charmbracelet/crush/internal/ui/model"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	xstrings "github.com/charmbracelet/x/exp/strings"
	"github.com/charmbracelet/x/term"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var clientHost string

// resumeToken is the terminal's Program Resume Protocol (OSC 7577) token. See
// [takeResumeToken].
var resumeToken string

// spawnedServerEnv marks a server that a client process started on its
// behalf. Such a server shuts itself down once idle so it cannot outlive
// the client; a server started explicitly with `crush server` has no such
// marker and keeps running. The variable is set on the child environment by
// [detachedServerCmd] and read by the server command.
const spawnedServerEnv = "CRUSH_SPAWNED_SERVER"

func init() {
	rootCmd.PersistentFlags().StringP("cwd", "c", "", "Current working directory")
	rootCmd.PersistentFlags().StringP("data-dir", "D", "", "Custom crush data directory")
	rootCmd.PersistentFlags().BoolP("debug", "d", false, "Debug")
	rootCmd.PersistentFlags().StringVarP(&clientHost, "host", "H", server.DefaultHost(), "Connect to a specific crush server host (for advanced users)")
	rootCmd.Flags().BoolP("help", "h", false, "Help")
	rootCmd.PersistentFlags().CountP("yolo", "y", "Skip permission prompts: -y to stop being asked and block dangerous commands, -yy or --sysadmin to allow them too")
	rootCmd.PersistentFlags().Bool("sysadmin", false, "Skip permission prompts and allow dangerous commands, same as -yy")
	rootCmd.PersistentFlags().Bool("normal", false, "Ask before running commands that need permission, overriding a yolo or sysadmin default_mode")
	rootCmd.MarkFlagsMutuallyExclusive("yolo", "sysadmin", "normal")
	rootCmd.PersistentFlags().Bool("clean", false, "Start without reading any config, plugins, skills, context files, custom commands, or saved sessions")
	rootCmd.PersistentFlags().StringSlice("channels", nil, "MCP servers to enable as channels (repeatable), e.g. --channels server:webhook")
	_ = rootCmd.PersistentFlags().MarkHidden("channels")
	addPromptFlag(rootCmd.PersistentFlags())
	rootCmd.Flags().StringP("session", "s", "", "Continue a previous session by ID")
	rootCmd.Flags().BoolP("continue", "C", false, "Continue the most recent session")
	rootCmd.MarkFlagsMutuallyExclusive("session", "continue")
	// A clean start has no data of its own to point elsewhere, no server to
	// share, and no saved sessions to continue.
	rootCmd.MarkFlagsMutuallyExclusive("clean", "data-dir")
	rootCmd.MarkFlagsMutuallyExclusive("clean", "host")
	rootCmd.MarkFlagsMutuallyExclusive("clean", "session")
	rootCmd.MarkFlagsMutuallyExclusive("clean", "continue")

	rootCmd.AddCommand(
		runCmd,
		dirsCmd,
		projectsCmd,
		updateProvidersCmd,
		logsCmd,
		logoutCmd,
		schemaCmd,
		loginCmd,
		statsCmd,
		sessionCmd,
	)
}

var rootCmd = &cobra.Command{
	Use:   "crush",
	Short: "A terminal-first AI assistant for software development",
	Long:  "A glamorous, terminal-first AI assistant for software development and adjacent tasks",
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		if clean, _ := cmd.Flags().GetBool("clean"); clean {
			if err := startClean(); err != nil {
				return err
			}
		}
		return resolveFlagPaths(cmd)
	},
	Example: `
# Run in interactive mode
crush

# Run non-interactively
crush run "Guess my 5 favorite Pokémon"

# Run a non-interactively with pipes and redirection
cat README.md | crush run "make this more glamorous" > GLAMOROUS_README.md

# Run with debug logging in a specific directory
crush --debug --cwd /path/to/project

# Run in yolo mode (skip permission prompts, block dangerous commands)
crush -y

# Run in sysadmin mode (skip prompts and allow dangerous commands too)
crush -yy
crush --sysadmin

# Ask for permission again, even when default_mode is yolo or sysadmin
crush --normal

# Run with custom data directory
crush --data-dir /path/to/custom/.crush

# Start fresh, without reading any config, plugins, skills, or sessions
crush --clean

# Continue a previous session
crush --session {session-id}

# Continue the most recent session
crush --continue
  `,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Bail out before loading config or reporting anything when there is
		// no terminal to draw on, e.g. package manager validators that run
		// the binary with redirected streams and no console.
		if !hasTerminal(term.IsTerminal, os.Stdin.Fd(), os.Stdout.Fd()) {
			fmt.Fprintln(cmd.ErrOrStderr(), "Crush needs an interactive terminal. Use `crush run` for non-interactive use.")
			return nil
		}

		sessionID, _ := cmd.Flags().GetString("session")
		continueLast, _ := cmd.Flags().GetBool("continue")

		ws, cleanup, err := setupWorkspaceWithProgressBar(cmd)
		if err != nil {
			return err
		}
		defer cleanup()

		if sessionID != "" {
			sess, err := resolveWorkspaceSessionID(cmd.Context(), ws, sessionID)
			if err != nil {
				return err
			}
			sessionID = sess.ID
		}

		event.AppInitialized()

		com := common.DefaultCommon(ws)
		model := ui.New(com, sessionID, continueLast)
		model.SetResumeCommand(resumeCommand(cmd))

		inputFilter := ui.NewFilter()
		var env uv.Environ = os.Environ()
		if resumeToken != "" {
			env = append(env, ansi.ProgramResumeTokenEnv+"="+resumeToken)
		}
		// Don't leak the errors to the TUI
		browser.Stderr = nil
		browser.Stdout = nil
		program := tea.NewProgram(
			model,
			tea.WithEnvironment(env),
			tea.WithContext(cmd.Context()),
			tea.WithFilter(inputFilter.Filter),
		)
		model.SetProgram(program)
		go ws.Subscribe(program)

		restoreStderr, err := detachStderr()
		if err != nil {
			slog.Warn("Failed to detach stderr from the terminal", "error", err)
		}
		_, err = program.Run()
		restoreStderr()
		if err != nil {
			event.Error(err)
			slog.Error("TUI run error", "error", err)
			return errors.New("Crush crashed. If metrics are enabled, we were notified about it. If you'd like to report it, please copy the stacktrace above and open an issue at https://github.com/charmbracelet/crush/issues/new?template=bug.yml") //nolint:staticcheck
		}
		var banner config.ExitBanner
		if cfg := com.Config(); cfg != nil {
			banner = cfg.Options.TUI.ExitBanner
		}
		printSessionResume(model, com.Styles, banner)
		return nil
	},
}

var heartbit = lipgloss.NewStyle().Foreground(tone.Dolly).SetString(`
    ▄▄▄▄▄▄▄▄    ▄▄▄▄▄▄▄▄
  ███████████  ███████████
████████████████████████████
████████████████████████████
██████████▀██████▀██████████
██████████ ██████ ██████████
▀▀██████▄████▄▄████▄██████▀▀
  ████████████████████████
    ████████████████████
       ▀▀██████████▀▀
           ▀▀▀▀▀▀
`)

// printSessionResume prints the exit banner after the TUI exits, including the
// session title and the hint to resume it with `crush -s <id>`. The banner
// style decides how much of that is shown; see config.ExitBanner.
func printSessionResume(model *ui.UI, theme *styles.Styles, banner config.ExitBanner) {
	tw, _, _ := term.GetSize(os.Stdout.Fd())
	body := exitbanner.Render(theme, banner, model.CurrentSession(), tw)
	if body == "" {
		return
	}
	fmt.Fprintln(colorprofile.NewWriter(os.Stderr, os.Environ()), body)
}

// takeResumeToken returns the terminal's Program Resume Protocol token and
// removes it from the environment. The terminal gave it to Crush alone: the
// tools, hooks, MCP servers, and server Crush starts must not inherit it, or
// they could be resumed in Crush's place.
func takeResumeToken() string {
	token := os.Getenv(ansi.ProgramResumeTokenEnv)
	_ = os.Unsetenv(ansi.ProgramResumeTokenEnv)
	return token
}

// resumeCommand returns the command a terminal runs to bring Crush back after
// it restarts, without the session, which the UI adds. It keeps the flags
// that say where sessions live, so the session is found again, and the
// prompt overrides, so the agent behaves the same. It drops --yolo,
// --sysadmin, and --channels on purpose: a terminal resumes without asking
// the user, so a resumed Crush must not skip permission prompts or act on
// outside events unless the user opts in again.
func resumeCommand(cmd *cobra.Command) []string {
	exe := os.Args[0]
	if !filepath.IsAbs(exe) && filepath.Base(exe) != exe {
		// A relative path breaks once the terminal starts somewhere else.
		// os.Executable is only the fallback: it resolves links, and the
		// versioned file behind a Homebrew or Nix link is often gone after
		// an upgrade, which is when people restart their terminal.
		if abs, err := os.Executable(); err == nil {
			exe = abs
		}
	}
	args := []string{exe}
	if clientHost != server.DefaultHost() {
		args = append(args, "--host", clientHost)
	}
	if dataDir, _ := cmd.Flags().GetString("data-dir"); dataDir != "" {
		if abs, err := filepath.Abs(dataDir); err == nil {
			dataDir = abs
		}
		args = append(args, "--data-dir", dataDir)
	}
	// resolveFlagPaths already made these paths absolute.
	prompts, _ := cmd.Flags().GetStringArray("prompt")
	for _, p := range prompts {
		args = append(args, "--prompt", p)
	}
	return args
}

// copied from cobra:
const defaultVersionTemplate = `{{with .DisplayName}}{{printf "%s " .}}{{end}}{{printf "version %s" .Version}}
`

// hasTerminal reports whether the TUI has a terminal to attach to. Either
// stdin or stdout being a terminal is enough: when only stdout is (as in
// `echo foo | crush`), Bubble Tea reopens the controlling TTY for input.
func hasTerminal(isTerminal func(uintptr) bool, stdin, stdout uintptr) bool {
	return isTerminal(stdin) || isTerminal(stdout)
}

func Execute() {
	// FIXME: config.Load uses slog internally during provider resolution,
	// but the file-based logger isn't set up until after config is loaded
	// (because the log path depends on the data directory from config).
	// This creates a window where slog calls in config.Load leak to
	// stderr. We discard early logs here as a workaround. The proper
	// fix is to remove slog calls from config.Load and have it return
	// warnings/diagnostics instead of logging them as a side effect.
	slog.SetDefault(slog.New(slog.DiscardHandler))

	resumeToken = takeResumeToken()

	// NOTE: very hacky: we create a colorprofile writer with STDOUT, then make
	// it forward to a bytes.Buffer, write the colored heartbit to it, and then
	// finally prepend it in the version template.
	// Unfortunately cobra doesn't give us a way to set a function to handle
	// printing the version, and PreRunE runs after the version is already
	// handled, so that doesn't work either.
	// This is the only way I could find that works relatively well.
	if term.IsTerminal(os.Stdout.Fd()) {
		var b bytes.Buffer
		w := colorprofile.NewWriter(os.Stdout, os.Environ())
		w.Forward = &b
		_, _ = w.WriteString(heartbit.String())
		rootCmd.SetVersionTemplate(b.String() + "\n" + defaultVersionTemplate)
	}
	ctx, stop := notifyContext(context.Background(), terminationSignals()...)
	err := fang.Execute(
		ctx,
		rootCmd,
		fang.WithVersion(version.Version),
		fang.WithErrorHandler(func(w io.Writer, styles fang.Styles, err error) {
			if ctx.Err() == nil {
				fang.DefaultErrorHandler(w, styles, err)
			}
		}),
	)
	code := signalExitCode(ctx)
	stop()
	if cleanDir != "" {
		_ = os.RemoveAll(cleanDir)
	}
	switch {
	case code != 0:
		// A signal is not a failure worth printing; exit like a shell would.
		os.Exit(code)
	case err != nil:
		os.Exit(1)
	}
}

// supportsProgressBar tries to determine whether the current terminal supports
// progress bars by looking into environment variables.
func supportsProgressBar() bool {
	if !term.IsTerminal(os.Stderr.Fd()) {
		return false
	}
	termProg := os.Getenv("TERM_PROGRAM")
	_, isWindowsTerminal := os.LookupEnv("WT_SESSION")

	return isWindowsTerminal || xstrings.ContainsAnyOf(strings.ToLower(termProg), "ghostty", "iterm2", "rio")
}

// useClientServer reports whether to use the client/server architecture
// without reading the config: when the CRUSH_CLIENT_SERVER environment
// variable enables it, or when --host names a server to connect to.
func useClientServer(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("host") || clientServerEnabled(nil)
}

// clientServerEnabled reports whether the client/server architecture is
// on. The CRUSH_CLIENT_SERVER environment variable decides when set;
// otherwise options.experimental.client_server does.
func clientServerEnabled(opts *config.ExperimentalOptions) bool {
	if v := os.Getenv("CRUSH_CLIENT_SERVER"); v != "" {
		on, _ := strconv.ParseBool(v)
		return on
	}
	return opts.GetClientServer()
}

// clientServerMode decides between local and client/server mode. When the
// environment does not decide, it fully loads the config, which local mode
// needs anyway, and returns the store for reuse (nil otherwise). --host
// always picks client/server mode. When client/server mode wins, the
// experimental options are exported so the server timeouts apply here and
// in any server this process spawns; only then, and only if the
// environment or --host chose the mode, is the config read a second,
// lighter way.
func clientServerMode(cmd *cobra.Command) (bool, *config.ConfigStore, error) {
	if cmd.Flags().Changed("host") || os.Getenv("CRUSH_CLIENT_SERVER") != "" {
		if !useClientServer(cmd) {
			return false, nil, nil
		}
		cwd, err := resolveClientCwd(cmd)
		if err != nil {
			return false, nil, err
		}
		opts, err := config.LoadExperimental(cmd.Context(), cwd)
		if err != nil {
			slog.Warn("Failed to read experimental options", "error", err)
		}
		opts.ExportEnv()
		return true, nil, nil
	}

	store, err := loadLocalConfig(cmd)
	if err != nil {
		return false, nil, err
	}
	opts := store.Config().Options.Experimental
	if !opts.GetClientServer() {
		return false, store, nil
	}
	opts.ExportEnv()
	return true, nil, nil
}

// loadLocalConfig loads the full config for the command's working
// directory.
func loadLocalConfig(cmd *cobra.Command) (*config.ConfigStore, error) {
	debug, _ := cmd.Flags().GetBool("debug")
	dataDir, _ := cmd.Flags().GetString("data-dir")
	cwd, err := ResolveCwd(cmd)
	if err != nil {
		return nil, err
	}
	return config.Init(cmd.Context(), cwd, dataDir, debug)
}

// setupWorkspaceWithProgressBar wraps setupWorkspace with an optional
// terminal progress bar shown during initialization.
func setupWorkspaceWithProgressBar(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	showProgress := supportsProgressBar()
	if showProgress {
		_, _ = fmt.Fprintf(os.Stderr, ansi.SetIndeterminateProgressBar)
	}

	ws, cleanup, err := setupWorkspace(cmd)

	if showProgress {
		_, _ = fmt.Fprintf(os.Stderr, ansi.ResetProgressBar)
	}

	return ws, cleanup, err
}

// setupWorkspace returns a Workspace and cleanup function. In client/server
// mode (see [clientServerMode]) it connects to a server process and returns
// a ClientWorkspace. Otherwise it creates an in-process app.App and
// returns an AppWorkspace.
func setupWorkspace(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	clientServer, store, err := clientServerMode(cmd)
	if err != nil {
		return nil, nil, err
	}
	if clientServer {
		return setupClientServerWorkspace(cmd)
	}
	ws, cleanup, err := setupLocalWorkspace(cmd, store)
	if err != nil {
		return nil, nil, err
	}
	if ws.Config().IsConfigured() {
		if err := ws.InitCoderAgent(cmd.Context()); err != nil {
			slog.Error("Failed to initialize coder agent", "error", err)
		}
	}
	return ws, cleanup, nil
}

// sysadminModeWarning is printed to stderr whenever -yy puts a session in
// sysadmin mode. Both the local and client paths print it, so it lives here
// rather than being spelled out twice.
const sysadminModeWarning = "Warning: sysadmin mode is active. Every command is auto-approved, and the block list that catches dangerous commands at run time is switched off."

// requestedPermissionMode returns the permission mode the command line asks
// for, or "" when it leaves the choice to options.default_mode. `crush run`
// never takes yolo or sysadmin from default_mode, just as it never starts in
// plan mode: default_mode only shapes interactive sessions, so a headless run
// skips prompts and the dangerous command block list only when -y, -yy, or
// --sysadmin says so.
func requestedPermissionMode(cmd *cobra.Command) proto.WorkspacePermissionMode {
	yoloCount, _ := cmd.Flags().GetCount("yolo")
	sysadmin, _ := cmd.Flags().GetBool("sysadmin")
	normal, _ := cmd.Flags().GetBool("normal")
	switch {
	case sysadmin || yoloCount > 1:
		return proto.WorkspacePermissionModeSysadmin
	case yoloCount == 1:
		return proto.WorkspacePermissionModeYolo
	case normal || cmd.Name() == "run":
		return proto.WorkspacePermissionModeNormal
	}
	return ""
}

// setupLocalWorkspace creates an in-process app.App and wraps it in an
// AppWorkspace. A nil store is loaded here.
func setupLocalWorkspace(cmd *cobra.Command, store *config.ConfigStore) (workspace.Workspace, func(), error) {
	debug, _ := cmd.Flags().GetBool("debug")
	channels, _ := cmd.Flags().GetStringSlice("channels")
	ctx := cmd.Context()

	prompts, err := promptOverrides(cmd)
	if err != nil {
		return nil, nil, err
	}

	if store == nil {
		if store, err = loadLocalConfig(cmd); err != nil {
			return nil, nil, err
		}
	}
	cwd := store.WorkingDir()

	cfg := store.Config()
	store.UpdateOverrides(func(o *config.RuntimeOverrides) {
		o.EnabledChannels = channels
		o.Prompts = prompts
		o.PermissionMode = cfg.Options.DefaultPermissionMode()
		if mode := requestedPermissionMode(cmd); mode != "" {
			o.PermissionMode = proto.ProtoModeToPermission(mode)
		}
	})
	if store.Overrides().PermissionMode == permission.PermissionModeSysadmin {
		fmt.Fprintln(os.Stderr, sysadminModeWarning)
	}

	if err := os.MkdirAll(cfg.Options.DataDirectory, 0o700); err != nil {
		return nil, nil, fmt.Errorf("failed to create data directory: %q %w", cfg.Options.DataDirectory, err)
	}

	gitIgnorePath := filepath.Join(cfg.Options.DataDirectory, ".gitignore")
	if _, err := os.Stat(gitIgnorePath); os.IsNotExist(err) {
		if err := os.WriteFile(gitIgnorePath, []byte("*\n"), 0o644); err != nil {
			return nil, nil, fmt.Errorf("failed to create .gitignore file: %q %w", gitIgnorePath, err)
		}
	}

	if err := projects.Register(cwd, cfg.Options.DataDirectory); err != nil {
		slog.Warn("Failed to register project", "error", err)
	}

	conn, err := db.Connect(ctx, cfg.Options.DataDirectory)
	if err != nil {
		return nil, nil, err
	}

	logFile := filepath.Join(cfg.Options.DataDirectory, "logs", "crush.log")
	crushlog.Setup(logFile, debug)

	// Discover skills once before app.New. Local mode hosts a single
	// workspace per process, so WithGlobalMirror keeps the package
	// globals (which the TUI reads via skills.GetLatestStates) in sync
	// with the manager.
	skillsMgr := skills.NewManagerFromConfig(localSkillsDiscoveryConfig(ctx, store, conn), config.ProjectBoundary(store.WorkingDir()), skills.WithGlobalMirror())

	appInstance := app.New(ctx, conn, store, skillsMgr)

	if shouldEnableMetrics(cfg) {
		event.Init()
	}

	ws := workspace.NewAppWorkspace(appInstance, store)
	cleanup := func() { appInstance.Shutdown() }
	return ws, cleanup, nil
}

// localSkillsDiscoveryConfig adapts a *config.ConfigStore to the inputs
// skills.DiscoverFromConfig expects, including the repository-scoped
// skill toggle overrides read from the database. Read failures fail
// open: the overrides are ignored and discovery proceeds on the config
// alone.
func localSkillsDiscoveryConfig(ctx context.Context, store *config.ConfigStore, conn *sql.DB) skills.DiscoveryConfig {
	opts := store.Config().Options
	var paths, disabled []string
	if opts != nil {
		paths = opts.SkillsPaths
		disabled = opts.DisabledSkills
	}
	var resolver func(string) (string, error)
	if r := store.Resolver(); r != nil {
		resolver = r.ResolveValue
	}
	repoDisabled, repoEnabled := skillOverrides(ctx, conn)
	return skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		RepoDisabled:   repoDisabled,
		RepoEnabled:    repoEnabled,
		WorkingDir:     store.WorkingDir(),
		Resolver:       resolver,
	}
}

// skillOverrides reads the repository-scoped skill toggle overrides;
// read failures are logged and yield no overrides.
func skillOverrides(ctx context.Context, conn *sql.DB) (repoDisabled, repoEnabled []string) {
	repoDisabled, repoEnabled, err := session.ListSkillOverrides(ctx, conn)
	if err != nil {
		slog.Warn("Failed to read repository-scoped skill overrides; ignoring overrides", "error", err)
		return nil, nil
	}
	return repoDisabled, repoEnabled
}

// setupClientServerWorkspace connects to a server process and wraps the
// result in a ClientWorkspace.
func setupClientServerWorkspace(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	c, protoWs, _, err := connectToServer(cmd)
	if err != nil {
		return nil, nil, err
	}

	// A server that dies under the TUI is brought back the way startup
	// brings one up. It runs to completion under the command's context, as
	// at startup: abandoning it halfway would not stop a server it spawned.
	clientWs := workspace.NewClientWorkspace(c, *protoWs, workspace.WithServerRespawn(
		func(context.Context) error {
			hostURL, err := server.ParseHostURL(clientHost)
			if err != nil {
				return fmt.Errorf("invalid host URL: %v", err)
			}
			return ensureServer(cmd, hostURL)
		},
	))

	if protoWs.Config.IsConfigured() {
		if err := clientWs.InitCoderAgent(cmd.Context()); err != nil {
			slog.Error("Failed to initialize coder agent", "error", err)
		}
	}

	// Clean up via Shutdown rather than connectToServer's closure: it stops
	// the subscription's reconnect/recovery loop first, so our own exit
	// cannot be mistaken for a lost workspace and re-created mid-quit.
	return clientWs, clientWs.Shutdown, nil
}

// connectToServer ensures the server is running, creates a client and
// workspace, and returns a cleanup function that deletes the workspace.
func connectToServer(cmd *cobra.Command) (*client.Client, *proto.Workspace, func(), error) {
	hostURL, err := server.ParseHostURL(clientHost)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid host URL: %v", err)
	}

	prompts, err := promptOverrides(cmd)
	if err != nil {
		return nil, nil, nil, err
	}

	if err := ensureServer(cmd, hostURL); err != nil {
		return nil, nil, nil, err
	}

	debug, _ := cmd.Flags().GetBool("debug")
	channels, _ := cmd.Flags().GetStringSlice("channels")
	dataDir, _ := cmd.Flags().GetString("data-dir")

	cwd, err := resolveClientCwd(cmd)
	if err != nil {
		return nil, nil, nil, err
	}

	c, err := client.NewClient(cwd, hostURL.Scheme, hostURL.Host)
	if err != nil {
		return nil, nil, nil, err
	}

	// When the command line names no mode it is left unset, so the server
	// starts the project in the default mode its configuration names.
	wsPermMode := requestedPermissionMode(cmd)

	wsReq := proto.Workspace{
		Path:           cwd,
		DataDir:        dataDir,
		Debug:          debug,
		PermissionMode: wsPermMode,
		Channels:       channels,
		Prompts:        prompts,
		Version:        version.Version,
		Env:            os.Environ(),
	}

	ws, err := createWorkspaceOnLiveServer(cmd.Context(), c, wsReq, func() error {
		return replaceExitingServer(cmd, hostURL)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	warnPermissionMode(os.Stderr, wsPermMode, ws.PermissionMode)

	if shouldEnableMetrics(ws.Config) {
		event.Init()
	}

	if ws.Config != nil {
		logFile := filepath.Join(ws.Config.Options.DataDirectory, "logs", "crush.log")
		if err := crushlog.SetFile(logFile); err != nil {
			slog.Warn("Failed to close the client startup log", "error", err)
		}
	}

	// Retiring the client releases every claim it holds, so it covers
	// workspaces this process created but never learned the ID of.
	cleanup := func() { sayGoodbye(c, ws.ID) }
	return c, ws, cleanup, nil
}

// goodbyeTimeout bounds the goodbye a command sends the server on exit. The
// client sets no request timeout of its own, and by then the root signal
// handler swallows Ctrl+C, so a server that accepts the request and never
// answers would hang the exit forever. Giving up is safe: the server
// releases a client that left without a goodbye once its grace runs out. A
// var, not a const, so tests can shrink it.
var goodbyeTimeout = 5 * time.Second

// sayGoodbye releases every claim this process holds on the server,
// falling back to releasing workspaceID on a server that cannot retire
// clients.
func sayGoodbye(c *client.Client, workspaceID string) {
	ctx, cancel := context.WithTimeout(context.Background(), goodbyeTimeout)
	defer cancel()
	if err := c.RetireClient(ctx); err != nil {
		_ = c.DeleteWorkspace(ctx, workspaceID)
	}
}

// warnPermissionMode tells the user which permission mode the project runs
// in on the server. A project the server already has open keeps its mode,
// whatever -y or -yy asked for, and an earlier client may have left it more
// permissive than this one asked for. An empty requested mode asks for the
// configured default, so only the sysadmin warning applies to it.
func warnPermissionMode(w io.Writer, requested, actual proto.WorkspacePermissionMode) {
	if actual == "" {
		// The server predates reporting the mode.
		actual = cmp.Or(requested, proto.WorkspacePermissionModeNormal)
	}
	if requested != "" && actual != requested {
		fmt.Fprintf(w, "Warning: this project is already open on the server in %s mode, and it stays in that mode.\n", actual)
	}
	if actual == proto.WorkspacePermissionModeSysadmin {
		fmt.Fprintln(w, sysadminModeWarning)
	}
}

// maxStaleServerRetries bounds how many times workspace creation may be
// retried against a replacement server. Only one client can lose the race
// against a given server's shutdown, so a single retry is normally enough;
// the bound just keeps a pathological loop finite.
const maxStaleServerRetries = 3

// createWorkspaceOnLiveServer creates the workspace, retrying against a
// replacement when the server it reached has already committed to shutting
// itself down for being idle.
//
// That race is unavoidable: the server decides to exit while no client is
// talking to it, and a client can arrive between that decision and the
// socket going away. The decision is final on the server's side, so the
// only correct response is to bring up a fresh server and ask again
// instead of failing the command.
func createWorkspaceOnLiveServer(
	ctx context.Context, c *client.Client, req proto.Workspace, replace func() error,
) (*proto.Workspace, error) {
	for attempt := range maxStaleServerRetries {
		ws, err := c.CreateWorkspace(ctx, req)
		if err == nil {
			return ws, nil
		}
		if !errors.Is(err, client.ErrServerShuttingDown) || attempt == maxStaleServerRetries-1 {
			return nil, err
		}
		slog.Warn("Server is shutting down; retrying against a replacement",
			"attempt", attempt+1, "error", err)
		if err := replace(); err != nil {
			return nil, err
		}
		// The refused create left a kept-alive connection to the exiting
		// server, which can outlive the handover and would refuse the
		// retry as well. Drop it so the retry dials the replacement.
		c.CloseIdleConnections()
	}
	return nil, fmt.Errorf("failed to create workspace: server kept shutting down")
}

// replaceExitingServer waits out the address of a server that has
// committed to exiting, then brings up a fresh one.
func replaceExitingServer(cmd *cobra.Command, hostURL *url.URL) error {
	if hostURL.Scheme == "unix" {
		if err := awaitSocketGone(cmd.Context(), hostURL); err != nil {
			return err
		}
	} else if err := awaitExitingServerGone(cmd.Context(), hostURL); err != nil {
		return err
	}
	if err := spawnAndWaitReady(cmd, hostURL); err != nil {
		return fmt.Errorf("failed to initialize crush server: %v", err)
	}
	return nil
}

// exitingServerTimeout bounds how long a client waits for a server that
// has committed to exiting to release a named pipe or tcp address. A
// stopping server gives its workspaces 15s to shut down before it lets go.
const exitingServerTimeout = 20 * time.Second

// awaitExitingServerGone waits until a server that has committed to
// exiting no longer holds its named pipe or tcp address. Unlike a unix
// socket file, neither can be taken over from a live process, so a
// replacement spawned any earlier would fail to bind.
//
// The wait ends once nothing listens at the address (the pipe is gone or
// the connection is refused), or once a server that is not shutting down
// answers there because another client already replaced it.
func awaitExitingServerGone(ctx context.Context, hostURL *url.URL) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}

	deadline := time.Now().Add(exitingServerTimeout)
	for {
		attemptCtx, cancel := context.WithDeadline(ctx, deadline)
		err := probeHealth(attemptCtx, httpClient, reqURL, hostURL)
		cancel()
		if err == nil || errors.Is(err, fs.ErrNotExist) || isConnRefused(err) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("server is shutting down but did not release %s: %v", hostURL.Host, err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ensureServer auto-starts a detached server if the socket file does not
// exist. When the socket exists, it verifies that the running server
// version matches the client; on mismatch it shuts down the old server
// and starts a fresh one.
func ensureServer(cmd *cobra.Command, hostURL *url.URL) error {
	// Initialize the persistent log here so stale-socket diagnostics
	// emitted before connectToServer runs are captured on disk. They go to
	// the clients' own file rather than the server's log, which only the
	// server may write (see serverLogFile). connectToServer moves the log
	// to the workspace once it is known.
	debug, _ := cmd.Flags().GetBool("debug")
	crushlog.Setup(clientLogFile(hostURL), debug)

	switch hostURL.Scheme {
	case "unix", "npipe":
		needsStart := false
		statErr := statServerEndpoint(cmd.Context(), hostURL)
		switch {
		case statErr == nil:
			// Probe the socket explicitly before the version-check
			// path. A stale unix socket file (the previous server
			// exited without cleaning up) would otherwise make
			// restartIfStale spin on a non-responsive endpoint; here
			// we detect it with a short DialTimeout and remove the
			// orphaned file so the normal spawn path can run.
			if hostURL.Scheme == "unix" {
				conn, dialErr := net.DialTimeout( //nolint:noctx
					hostURL.Scheme, hostURL.Host, 200*time.Millisecond,
				)
				if dialErr == nil {
					conn.Close()
				} else if server.IsStaleSocketErr(dialErr) {
					slog.Warn("Stale socket detected, removing",
						"path", hostURL.Host, "error", dialErr)
					if err := os.Remove(hostURL.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return fmt.Errorf("failed to remove stale server socket %q: %v", hostURL.Host, err)
					}
					needsStart = true
					break
				}
			}
			restarted, err := restartIfStale(cmd, hostURL)
			if err != nil {
				slog.Warn("Failed to check server version", "error", err)
			}
			needsStart = restarted || err != nil
		case errors.Is(statErr, fs.ErrNotExist):
			needsStart = true
		default:
			slog.Warn("Unexpected error stat'ing server socket, attempting cleanup",
				"path", hostURL.Host, "error", statErr)
			if err := os.Remove(hostURL.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("failed to remove stale server socket %q: %v", hostURL.Host, err)
			}
			needsStart = true
		}

		if needsStart {
			if err := spawnAndWaitReady(cmd, hostURL); err != nil {
				return fmt.Errorf("failed to initialize crush server: %v", err)
			}
			return nil
		}

		if err := waitForServerReady(cmd.Context(), hostURL, nil); err != nil {
			// The server found here has committed to exiting and will
			// never serve this client, so replace it.
			if errors.Is(err, client.ErrServerShuttingDown) {
				slog.Warn("Server is shutting down; replacing it", "error", err)
				return replaceExitingServer(cmd, hostURL)
			}
			return fmt.Errorf("failed to initialize crush server: %v", err)
		}
	}

	return nil
}

// spawnAndWaitReady serializes the spawn-and-wait-for-readiness sequence
// across concurrent clients via an exclusive flock on
// $XDG_CACHE_HOME/crush/server-<safeHost>/start.lock.
//
// After acquiring the lock it re-probes readiness so that a client that
// blocked while another client was spawning can skip its own spawn and
// just use the now-running server. The lock is held only for the
// duration of "spawn + readiness probe" and released before the caller
// resumes its normal lifetime.
//
// A healthy holder therefore releases the lock within about one readiness
// budget for a server it spawned, so the wait for it is bounded by twice
// that: a holder that keeps it longer is stuck (e.g. suspended with
// Ctrl+Z) and must not hang every other client too.
func spawnAndWaitReady(cmd *cobra.Command, hostURL *url.URL) error {
	chDir, err := perHostServerDir(hostURL)
	if err != nil {
		return err
	}
	waitCtx, cancelWait := context.WithTimeout(cmd.Context(), 2*serverReadyTimeout(true))
	release, err := lock.File(waitCtx, filepath.Join(chDir, "start.lock"))
	cancelWait()
	if err != nil {
		// The user gave up (e.g. Ctrl+C) while we waited: spawning now
		// would leave behind a server they aborted, racing the lock
		// holder's own spawn.
		if ctxErr := cmd.Context().Err(); ctxErr != nil {
			return ctxErr
		}
		// If the lock itself is unavailable or its holder is stuck, fall
		// back to the unsynchronized path rather than blocking the user.
		slog.Warn("Failed to acquire spawn lock, proceeding without single-flight", "error", err)
		child, err := startDetachedServer(cmd, hostURL)
		if err != nil {
			return err
		}
		return waitForServerReady(cmd.Context(), hostURL, child)
	}
	defer release()

	// Another client may have just finished spawning while we were
	// waiting on the lock; if the server is already responsive, skip
	// the spawn entirely.
	probeCtx, cancel := context.WithTimeout(cmd.Context(), 200*time.Millisecond)
	probeErr := quickHealthProbe(probeCtx, hostURL)
	cancel()
	if probeErr == nil {
		return nil
	}

	child, err := startDetachedServer(cmd, hostURL)
	if err != nil {
		return err
	}
	return waitForServerReady(cmd.Context(), hostURL, child)
}

// quickHealthProbe issues a single readiness request with the caller's
// context and returns nil iff the server is responsive right now.
func quickHealthProbe(ctx context.Context, hostURL *url.URL) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}
	return probeHealth(ctx, httpClient, reqURL, hostURL)
}

// perHostServerDir returns (and creates) the cache directory used for
// per-host server state (logs, start.lock, etc.). The path is derived
// from the parsed host URL rather than the global flag so the same key
// is computed regardless of where the host came from.
func perHostServerDir(hostURL *url.URL) (string, error) {
	chDir := filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL))
	if err := os.MkdirAll(chDir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create server working directory: %v", err)
	}
	return chDir, nil
}

// serverLogFile returns the log file of the server at hostURL. Only the
// server may write it: it rotates the file by renaming it, and Windows
// refuses to rename a file another process holds open, which stops the
// server's logging.
func serverLogFile(hostURL *url.URL) string {
	return filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL), "crush.log")
}

// clientLogFile returns the log file clients of the server at hostURL write
// to until they know their workspace.
func clientLogFile(hostURL *url.URL) string {
	return filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL), "client.log")
}

// safeHostName returns a filesystem-safe identifier for hostURL,
// suitable for use as a directory name. It mirrors the input shape of
// the --host flag so client and server compute the same key.
func safeHostName(hostURL *url.URL) string {
	return safeNameRegexp.ReplaceAllString(
		hostURL.Scheme+"://"+hostURL.Host+hostURL.Path, "_",
	)
}

// serverReadyTimeout returns the total budget for the readiness probe.
// Overridable via CRUSH_SERVER_READY_TIMEOUT (parsed as a Go duration).
//
// Without an override, a server this client has just spawned gets far
// longer than one it found running: it binds only after loading its config,
// which can spend tens of seconds fetching the provider catalog on a slow
// network, and waitForServerReady stops early if it exits.
func serverReadyTimeout(spawned bool) time.Duration {
	def := 10 * time.Second
	if spawned {
		def = 2 * time.Minute
	}
	v := os.Getenv("CRUSH_SERVER_READY_TIMEOUT")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

// waitForServerReady polls GET /v1/health until the server responds with
// any 2xx status or the total timeout elapses. Each attempt uses a short
// per-attempt timeout so a hung listener doesn't burn the whole budget.
// A server that answers it is shutting down will never become ready, so
// that ends the wait at once with an error wrapping
// [client.ErrServerShuttingDown].
//
// child is the server this client just spawned, if any: the wait then gets
// the longer budget for such a server, and fails as soon as that process
// exits instead of running out the clock.
//
// The HTTP transport is built to mirror how *client.Client dials so the
// same unix socket / npipe / tcp setups all work uniformly here.
func waitForServerReady(ctx context.Context, hostURL *url.URL, child *spawnedServer) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}

	const perAttempt = 100 * time.Millisecond
	deadline := time.Now().Add(serverReadyTimeout(child != nil))

	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("timed out waiting for server readiness")
		}

		// Check for an exit before probing, so that a server which beat
		// the child to the address, and so made it exit, is still found.
		exited := child != nil && child.exited()
		attemptCtx, cancel := context.WithTimeout(ctx, perAttempt)
		err := probeHealth(attemptCtx, httpClient, reqURL, hostURL)
		cancel()
		if err == nil {
			return nil
		}
		if errors.Is(err, client.ErrServerShuttingDown) {
			return err
		}
		if exited {
			return child.exitError()
		}
		lastErr = err

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(perAttempt):
		}
	}
}

// serverRunning reports whether a server is already answering on the
// configured host, without spawning one.
func serverRunning(ctx context.Context) bool {
	hostURL, err := server.ParseHostURL(clientHost)
	if err != nil {
		return false
	}
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	return probeHealth(ctx, httpClient, reqURL, hostURL) == nil
}

// readinessHTTPClient builds an *http.Client whose transport dials the
// server using the same scheme-aware logic as *client.Client (unix
// socket, named pipe, or tcp).
func readinessHTTPClient(hostURL *url.URL) (*http.Client, string, error) {
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return nil, "", err
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return c.Dial(ctx, network, addr)
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		tr.DisableCompression = true
	}

	httpClient := &http.Client{Transport: tr}

	// For unix sockets / named pipes we still need a syntactically valid
	// HTTP URL; the actual address is resolved by the dialer.
	host := hostURL.Host
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		host = client.DummyHost
	}
	reqURL := (&url.URL{Scheme: "http", Host: host, Path: "/v1/health"}).String()
	return httpClient, reqURL, nil
}

// probeHealth issues a single GET to the readiness endpoint and treats
// any 2xx response as success. A server that is shutting down answers
// 503, reported as an error wrapping [client.ErrServerShuttingDown].
func probeHealth(ctx context.Context, h *http.Client, reqURL string, hostURL *url.URL) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		req.Host = client.DummyHost
	}
	rsp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	_, _ = io.Copy(io.Discard, rsp.Body)
	if rsp.StatusCode == http.StatusServiceUnavailable {
		return fmt.Errorf("%w: %s", client.ErrServerShuttingDown, rsp.Status)
	}
	if rsp.StatusCode < 200 || rsp.StatusCode >= 300 {
		return fmt.Errorf("server health check failed: %s", rsp.Status)
	}
	return nil
}

// versionCheckTimeout bounds the requests restartIfStale sends to a running
// server. Connecting to a stopped or wedged server still succeeds, because
// the kernel accepts on its behalf, so without a deadline the client would
// wait for a reply forever. A var, not a const, so tests can shrink it.
var versionCheckTimeout = 5 * time.Second

// restartIfStale checks whether the running server matches the current
// client version. When they differ it asks the server to stand down and,
// if it agrees, removes the stale socket so the caller can start a fresh
// server.
//
// The request is conditional and the server has the last word: it refuses
// while it is hosting anything, because BuildID derives from the
// executable's mtime, so any rebuild (including every `go run`) makes a
// second session look like an upgrade and would otherwise kill the first
// session's workspaces. Servers too old to understand the conditional
// command are left running for the same reason — the request they do
// understand is unconditional. They shut themselves down when they go
// idle, and the next client then finds no socket and spawns a current one.
//
// It returns restarted=true only when the server accepted the shutdown and
// the caller must spawn a replacement.
func restartIfStale(cmd *cobra.Command, hostURL *url.URL) (restarted bool, err error) {
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), versionCheckTimeout)
	defer cancel()
	vi, err := c.VersionInfo(ctx)
	if err != nil {
		return false, err
	}
	if vi.Version == version.Version && vi.BuildID == version.BuildID {
		return false, nil
	}
	versionFields := []any{
		"server_version", vi.Version,
		"client_version", version.Version,
		"server_build_id", vi.BuildID,
		"client_build_id", version.BuildID,
	}
	// Every refusal — in use, too old to be asked, or unreachable — leads to
	// the same safe outcome: keep using the running server. The wrapped
	// error says which it was.
	if err := c.ShutdownServerIfIdle(ctx); err != nil {
		if !errors.Is(err, client.ErrUnsupported) {
			slog.Warn("Server version differs but it will not stand down; reusing it",
				append(versionFields, "error", err)...)
			return false, nil
		}
		// The server predates shutdown_if_idle. Fall back to the
		// unconditional command, but only after verifying it is idle.
		if !shutdownLegacyStaleServer(ctx, c, versionFields) {
			return false, nil
		}
	}
	slog.Info("Stale server accepted shutdown, restarting", versionFields...)
	if err := awaitSocketGone(cmd.Context(), hostURL); err != nil {
		return true, err
	}
	return true, nil
}

// shutdownLegacyStaleServer handles a stale server too old to understand the
// idle-checked shutdown. That server's only "shutdown" command is
// unconditional and would take live sessions down, so it is used only after
// listing workspaces confirms the server is idle. It reports whether the
// server accepted the shutdown; every other outcome (unreachable, busy, or a
// refused shutdown) is logged and reported as false so the caller reuses the
// running server.
func shutdownLegacyStaleServer(ctx context.Context, c *client.Client, versionFields []any) bool {
	workspaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		slog.Warn("Server version differs but it will not stand down; reusing it",
			append(versionFields, "list_error", err)...)
		return false
	}
	if len(workspaces) > 0 {
		slog.Warn("Server version differs and has active workspaces; reusing it",
			append(versionFields, "workspaces", len(workspaces))...)
		return false
	}
	if err := c.ShutdownServer(ctx); err != nil {
		slog.Warn("Server version differs but it will not stand down; reusing it",
			append(versionFields, "error", err)...)
		return false
	}
	return true
}

// awaitSocketGone gives a server that has committed to exiting a moment to
// release its socket, then force-removes a socket file that is left over:
// the old process has latched its decision and will not serve requests
// again. A named pipe is never removed; it goes away with the old server.
func awaitSocketGone(ctx context.Context, hostURL *url.URL) error {
	for range 20 {
		if err := statServerEndpoint(ctx, hostURL); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if hostURL.Scheme != "npipe" {
		_ = os.Remove(hostURL.Host)
	}
	return nil
}

// pipeProbeTimeout bounds the dial that decides whether a named pipe
// exists. The dial retries while every instance is busy, and a serving
// server offers a new instance right after each accept, so it only runs
// out once the server has stopped accepting, e.g. while it drains its last
// connections on the way out.
const pipeProbeTimeout = 200 * time.Millisecond

// probePipe connects to the named pipe at addr and hangs up again, giving
// up after pipeProbeTimeout. It is a variable so tests can simulate the
// states of a pipe on any platform.
var probePipe = func(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, pipeProbeTimeout)
	defer cancel()
	c, err := client.NewClient("", "npipe", addr)
	if err != nil {
		return err
	}
	conn, err := c.Dial(ctx, "npipe", addr)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}

// statServerEndpoint reports whether the server's endpoint exists the way
// os.Stat does: nil if it does, an error matching fs.ErrNotExist if it does
// not, and any other error if that cannot be told.
//
// A named pipe is not a file. Stat'ing or removing one opens it as a
// client, which fails with ERROR_PIPE_BUSY whenever no instance is
// listening, e.g. between two accepts or while an exiting server drains
// its connections. So a pipe is dialed instead, and anything but "not
// found" means a server still holds the name.
func statServerEndpoint(ctx context.Context, hostURL *url.URL) error {
	if hostURL.Scheme != "npipe" {
		_, err := os.Stat(hostURL.Host)
		return err
	}
	if err := probePipe(ctx, hostURL.Host); errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

var safeNameRegexp = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

// spawnedServer is a server process this client started and waits on, so
// that waitForServerReady can tell a server that is slow to start from one
// that has died.
type spawnedServer struct {
	// stderrPath is the log the server's stderr goes to.
	stderrPath string
	// done is closed once the process has exited.
	done chan struct{}
	// err is the process's exit status, set before done is closed.
	err error
}

// exited reports whether the server process has exited.
func (s *spawnedServer) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// exitError reports that the server exited before it was ready, along with
// the last lines it wrote to stderr, which say why.
func (s *spawnedServer) exitError() error {
	err := errors.New("crush server exited before it was ready")
	if s.err != nil {
		err = fmt.Errorf("crush server exited before it was ready: %v", s.err)
	}
	data, _ := os.ReadFile(s.stderrPath)
	var lines []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return err
	}
	const maxLines = 10
	lines = lines[max(0, len(lines)-maxLines):]
	return fmt.Errorf("%w; last lines of %s:\n%s", err, s.stderrPath, strings.Join(lines, "\n"))
}

// startDetachedServer launches `crush server` detached from this process.
// It is a variable so tests can observe spawns without starting a server.
var startDetachedServer = func(cmd *cobra.Command, hostURL *url.URL) (*spawnedServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to get executable path: %v", err)
	}

	chDir, err := perHostServerDir(hostURL)
	if err != nil {
		return nil, err
	}

	// Pass the parsed host rather than the flag as typed, so a relative
	// socket path reaches the server already resolved against the directory
	// crush was started in, not against --cwd.
	cmdArgs := []string{"server"}
	if clientHost != server.DefaultHost() {
		cmdArgs = append(cmdArgs, "--host", hostURL.Scheme+"://"+hostURL.Host+hostURL.Path)
	}

	stdoutPath := filepath.Join(chDir, "stdout.log")
	stderrPath := filepath.Join(chDir, "stderr.log")

	// Append rather than truncate: stderr.log is the only record of a
	// previous server's panic or other runtime crash, and spawning its
	// replacement must not erase that before anyone has read it.
	stdout, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to create stdout log file: %v", err)
	}
	defer stdout.Close()

	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to create stderr log file: %v", err)
	}
	defer stderr.Close()

	c, err := startDetached(func() *exec.Cmd {
		c := detachedServerCmd(exe, chDir, cmdArgs...)
		c.Stdout = stdout
		c.Stderr = stderr
		return c
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start crush server: %v", err)
	}

	// Wait on the process rather than releasing it, so the readiness wait
	// can see it exit. Waiting does not tie the server to this client: it
	// stays detached and outlives the client as before.
	child := &spawnedServer{stderrPath: stderrPath, done: make(chan struct{})}
	go func() {
		child.err = c.Wait()
		close(child.done)
	}()
	return child, nil
}

// detachedServerCmd returns the command that runs a detached server from
// dir. The server outlives the client that spawns it, so inheriting that
// client's working directory would keep it in use for as long as the
// server runs: on Windows it could not be deleted or renamed, and
// elsewhere its volume could not be unmounted. Panic logs, which are
// written relative to the working directory, would also land there.
func detachedServerCmd(exe, dir string, args ...string) *exec.Cmd {
	// Use context.Background() so the parent's context cancellation does not
	// kill the spawned server. startDetached (Setsid on !windows; on
	// windows a new process group with a hidden console of its own, outside
	// this process's job) is what truly detaches the child from this
	// process's lifetime.
	c := exec.CommandContext(context.Background(), exe, args...)
	c.Dir = dir
	// Tell the server a client spawned it, so it keeps the idle shutdown
	// that stops it from outliving that client.
	c.Env = append(os.Environ(), spawnedServerEnv+"=1")
	return c
}

func shouldEnableMetrics(cfg *config.Config) bool {
	if v, _ := strconv.ParseBool(os.Getenv("CRUSH_DISABLE_METRICS")); v {
		return false
	}
	if v, _ := strconv.ParseBool(os.Getenv("DO_NOT_TRACK")); v {
		return false
	}
	if cfg.Options.DisableMetrics {
		return false
	}
	return true
}

// MaybePrependStdin prepends piped or redirected stdin to prompt. Reading
// stops when ctx is done, so a signal still ends a run whose stdin is a pipe
// that never closes.
func MaybePrependStdin(ctx context.Context, prompt string) (string, error) {
	return maybePrependStdin(ctx, prompt, os.Stdin)
}

// maybePrependStdin prepends piped or redirected stdin to prompt. When stdin
// is a terminal or neither a pipe nor a regular file, prompt is returned
// unchanged. It respects ctx cancellation so termination signals abort a
// blocked pipe read instead of hanging until EOF.
func maybePrependStdin(ctx context.Context, prompt string, stdin *os.File) (string, error) {
	if term.IsTerminal(stdin.Fd()) {
		return prompt, nil
	}
	fi, err := stdin.Stat()
	if err != nil {
		return prompt, err
	}
	// Check if stdin is a named pipe ( | ) or regular file ( < ).
	if fi.Mode()&os.ModeNamedPipe == 0 && !fi.Mode().IsRegular() {
		return prompt, nil
	}
	bts, err := readAllContext(ctx, stdin)
	if err != nil {
		return prompt, err
	}
	return string(bts) + "\n\n" + prompt, nil
}

// readAllContext is io.ReadAll that gives up when ctx is done. A blocked Read
// on a pipe cannot be interrupted, so it is left behind in its goroutine;
// callers are expected to exit soon after.
func readAllContext(ctx context.Context, r io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		bts []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		bts, err := io.ReadAll(r)
		ch <- result{bts, err}
	}()
	hint := time.NewTimer(3 * time.Second)
	defer hint.Stop()
	for {
		select {
		case res := <-ch:
			return res.bts, res.err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-hint.C:
			fmt.Fprintln(os.Stderr, "Waiting for stdin to close. Use < /dev/null to run without stdin.")
		}
	}
}

// resolveWorkspaceSessionID resolves a session ID that may be a full
// UUID, full hash, or hash prefix. Works against the Workspace
// interface so both local and client/server paths get hash prefix
// support.
func resolveWorkspaceSessionID(ctx context.Context, ws workspace.Workspace, id string) (session.Session, error) {
	if sess, err := ws.GetSession(ctx, id); err == nil {
		return sess, nil
	}

	sessions, err := ws.ListSessions(ctx)
	if err != nil {
		return session.Session{}, err
	}

	var matches []session.Session
	for _, s := range sessions {
		hash := session.HashID(s.ID)
		if hash == id || strings.HasPrefix(hash, id) {
			matches = append(matches, s)
		}
	}

	switch len(matches) {
	case 0:
		return session.Session{}, fmt.Errorf("session not found: %s", id)
	case 1:
		return matches[0], nil
	default:
		return session.Session{}, fmt.Errorf("session ID %q is ambiguous (%d matches)", id, len(matches))
	}
}

// ResolveCwd changes into the --cwd directory, if one is given, and returns
// the absolute working directory. It must be absolute because client/server
// mode sends it to the server, which would resolve a relative path against
// its own working directory.
func ResolveCwd(cmd *cobra.Command) (string, error) {
	cwd, _ := cmd.Flags().GetString("cwd")
	if cwd != "" {
		// Resolve the flag before changing into it, while a relative
		// value still means what it did in the user's shell.
		abs, err := filepath.Abs(cwd)
		if err != nil {
			return "", fmt.Errorf("failed to resolve directory: %v", err)
		}
		err = os.Chdir(abs)
		if err != nil {
			return "", fmt.Errorf("failed to change directory: %v", err)
		}
		// Store the absolute path so a later call does not resolve a
		// relative flag against the directory just changed into.
		_ = cmd.Flags().Set("cwd", abs)
		return abs, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get current working directory: %v", err)
	}
	return cwd, nil
}

// resolveFlagPaths makes the relative paths in --host and --prompt
// absolute against the directory crush was started in, which is what they
// mean on the command line. It runs before anything changes into --cwd.
func resolveFlagPaths(cmd *cobra.Command) error {
	if strings.HasPrefix(clientHost, "unix://") {
		if hostURL, err := server.ParseHostURL(clientHost); err == nil {
			clientHost = "unix://" + hostURL.Host
		}
	}
	prompts, err := promptOverrides(cmd)
	if err != nil || len(prompts) == 0 {
		return err
	}
	values := make([]string, 0, len(prompts))
	for name, path := range prompts {
		values = append(values, name+"="+path)
	}
	slices.Sort(values)
	if f, ok := cmd.Flags().Lookup("prompt").Value.(pflag.SliceValue); ok {
		return f.Replace(values)
	}
	return nil
}

// resolveClientCwd resolves --cwd for client/server mode. With the local
// unix or npipe server it behaves like [ResolveCwd]: the directory must
// exist and the client changes into it, since the TUI reads files relative
// to its own working directory. A remote --host owns the path, so it is only
// made absolute against the client's directory and never checked or entered.
func resolveClientCwd(cmd *cobra.Command) (string, error) {
	host, _ := cmd.Flags().GetString("host")
	if hostURL, err := server.ParseHostURL(host); err == nil && (hostURL.Scheme == "unix" || hostURL.Scheme == "npipe") {
		return ResolveCwd(cmd)
	}
	cwd, _ := cmd.Flags().GetString("cwd")
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return "", fmt.Errorf("failed to get current working directory: %v", err)
		}
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", fmt.Errorf("failed to resolve working directory: %v", err)
	}
	return abs, nil
}

func createDotCrushDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create data directory: %q %w", dir, err)
	}

	gitIgnorePath := filepath.Join(dir, ".gitignore")
	content, err := os.ReadFile(gitIgnorePath)

	// create or update if an earlier generated version
	if os.IsNotExist(err) || string(content) == oldGitIgnore || string(content) == prevGitIgnore {
		if err := os.WriteFile(gitIgnorePath, []byte(defaultGitIgnore), 0o644); err != nil {
			return fmt.Errorf("failed to create .gitignore file: %q %w", gitIgnorePath, err)
		}
	}

	return nil
}

//go:embed gitignore/old
var oldGitIgnore string

const prevGitIgnore = "# This file is automatically generated by Crush.\n*\n!skills/\n!skills/**\n"

//go:embed gitignore/default
var defaultGitIgnore string
