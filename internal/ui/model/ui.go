package model

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	agenttools "github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/plan"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	fimage "github.com/charmbracelet/crush/internal/ui/image"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/logo"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/layout"
	"github.com/charmbracelet/ultraviolet/screen"
	"github.com/charmbracelet/x/editor"
	xstrings "github.com/charmbracelet/x/exp/strings"
)

// Compact mode breakpoints.
const (
	compactModeWidthBreakpoint  = 120
	compactModeHeightBreakpoint = 30
)

// If pasted text has more than 10 newlines, treat it as a file attachment.
const pasteLinesThreshold = 10

// If pasted text has more than 1000 columns, treat it as a file attachment.
const pasteColsThreshold = 1000

// Session details panel max height.
const sessionDetailsMaxHeight = 20

// hyperCreditsPollInterval is how often the Hyper credits balance is
// refreshed while no session is running.
const hyperCreditsPollInterval = 60 * time.Second

// gitBranchPollInterval is how often the workspace's checked-out branch is
// re-read. A checkout emits no event Crush can subscribe to, so the branch
// has to be polled to stay current.
const gitBranchPollInterval = 5 * time.Second

// gitBranchBlurredPollInterval replaces gitBranchPollInterval while the
// terminal window is known to be unfocused. Each poll also wakes the TTL
// backstop, which re-probes every workspace state and redraws, so an idle,
// unfocused Crush polls rarely. The branch is read again on focus.
const gitBranchBlurredPollInterval = 30 * time.Second

// gitBranchFetchTimeout bounds one branch read. Locally this is a file
// read; in client/server mode it is a request to the server.
const gitBranchFetchTimeout = 10 * time.Second

// TextareaMaxHeight is the maximum height of the prompt textarea.
const TextareaMaxHeight = 15

// editorHeightMargin is the vertical margin added to the textarea height to
// account for the attachments row (top) and bottom margin.
const editorHeightMargin = 2

// TextareaMinHeight is the minimum height of the prompt textarea.
const TextareaMinHeight = 3

// uiFocusState represents the current focus state of the UI.
type uiFocusState uint8

// Possible uiFocusState values.
const (
	uiFocusNone uiFocusState = iota
	uiFocusEditor
	uiFocusMain
	uiFocusSidebar
	// uiFocusTerminal is the docked interactive terminal's slot in the
	// focus ring. While it holds focus, keys go to the child process.
	uiFocusTerminal
)

type uiState uint8

// Possible uiState values.
const (
	uiOnboarding uiState = iota
	uiInitialize
	uiLanding
	uiChat
)

type uiInputMode uint8

const (
	uiInputModeCode uiInputMode = iota
	uiInputModePlan
)

type openEditorMsg struct {
	Text string
}

type shellResultMsg struct {
	PendingID string // ID of the pending ShellItem to update.
	Command   string
	Output    string
	ExitCode  int
}

// bangRun identifies a bang-mode shell command by the session it ran in.
type bangRun struct{ sessionID, command string }

// shellStreamMsg carries incremental output from a streaming shell command.
type shellStreamMsg struct {
	PendingID string
	Chunk     string
	streamCh  <-chan string // unexported; used to continue draining
}

type (
	// terminalSessionMsg delivers a freshly spawned interactive terminal
	// session for the user's own shell ("!!").
	terminalSessionMsg struct {
		Session     *shell.InteractiveSession
		UserCommand string
	}

	// terminalSpawnErrorMsg reports a failure to start an interactive
	// terminal session.
	terminalSpawnErrorMsg struct {
		Err error
	}
)

// errTerminalRunning reports that the single interactive terminal slot is
// taken, and where the user can find the terminal that holds it.
var errTerminalRunning = errors.New("an interactive terminal is already running; switch to it or close it from /terminals")

// activeTerminalSession tracks the embedded interactive terminal currently
// on screen. Only one exists at a time.
type activeTerminalSession struct {
	session *shell.InteractiveSession
	// agentStarted marks sessions whose output returns through the
	// terminal tools rather than being persisted: the ones a tool started
	// and the ones the agent took over.
	agentStarted bool
	// agentDriven reports that the agent holds the keyboard. The panel is
	// then read-only: user keys and mouse events never reach the command,
	// so the user cannot interfere with the agent's work.
	agentDriven bool
	userCommand string
	// chatSessionID is the chat session the terminal was opened in. It
	// decides when the panel is hidden and restored.
	chatSessionID string
	// fullscreen is true while the terminal covers the whole window
	// instead of docking in the chat column.
	fullscreen bool
	// view paints the session and turns input into terminal actions. It
	// is a layer under the dialogs, not one of them.
	view *dialog.TerminalPanel
}

type (
	// cancelTimerExpiredMsg is sent when the cancel timer expires.
	cancelTimerExpiredMsg struct{}
	// userCommandsLoadedMsg is sent when user commands are loaded.
	userCommandsLoadedMsg struct {
		Commands []commands.CustomCommand
	}
	// mcpPromptsLoadedMsg is sent when mcp prompts are loaded.
	mcpPromptsLoadedMsg struct {
		Prompts []commands.MCPPrompt
	}
	// sessionsLoadedMsg carries the sessions listed for picker.
	sessionsLoadedMsg struct {
		picker   *dialog.Session
		sessions []session.Session
		err      error
	}
	// mcpStateChangedMsg is sent when there is a change in MCP client states.
	mcpStateChangedMsg struct {
		states map[string]mcp.ClientInfo
	}
	// skillsOverridesLoadedMsg carries the repository-scoped skill toggle
	// sets after a workspace fetch so the sidebar and the toggles dialog
	// can filter without blocking on workspace calls during render.
	skillsOverridesLoadedMsg struct {
		disabled map[string]bool
		enabled  map[string]bool
	}
	// sendMessageMsg is sent to send a message.
	// currently only used for mcp prompts.
	sendMessageMsg struct {
		Content     string
		Attachments []message.Attachment
	}

	// closeDialogMsg is sent to close the current dialog.
	closeDialogMsg struct{}

	// hyperRefreshDoneMsg is sent after a silent Hyper OAuth refresh
	// finishes. It carries the original model-selection action so the
	// selection can be resumed.
	hyperRefreshDoneMsg struct {
		action dialog.ActionSelectModel
	}

	// copyChatHighlightMsg is sent to copy the current chat highlight to clipboard.
	copyChatHighlightMsg struct{}

	// sessionFilesUpdatesMsg is sent when the files for this session have been updated
	sessionFilesUpdatesMsg struct {
		sessionFiles []SessionFile
	}

	// creditsUpdatedMsg is sent when the workspace has fetched the remaining Hyper credits.
	creditsUpdatedMsg struct{}

	// hyperCreditsPollMsg is sent by the Hyper credits poll timer.
	hyperCreditsPollMsg struct{}

	// gitBranchUpdatedMsg carries the workspace's checked-out branch. branch
	// is empty when the workspace is not a Git repository or HEAD is
	// detached.
	gitBranchUpdatedMsg struct {
		branch string
	}

	// gitBranchPollMsg is sent by the git branch poll timer. gen is the
	// poll generation the timer was armed for.
	gitBranchPollMsg struct{ gen uint64 }
)

// UI represents the main user interface model.
type UI struct {
	com          *common.Common
	session      *session.Session
	sessionFiles []SessionFile

	// wheelRemainder carries the fractional part of scaled wheel deltas so
	// scroll speeds below 1 still accumulate into whole lines over time.
	wheelRemainder float64

	// keeps track of read files while we don't have a session id
	sessionFileReads []string

	// initialSessionID is set when loading a specific session on startup.
	initialSessionID string
	// continueLastSession is set to continue the most recent session on startup.
	continueLastSession bool

	lastUserMessageTime int64

	// The width and height of the terminal in cells.
	width  int
	height int
	layout uiLayout

	isTransparent bool

	// mouseEnabled controls whether Bubble Tea mouse reporting is active.
	// When false, the terminal emulator (or tmux) handles text selection,
	// copy/paste, right-click, and scrolling instead of Crush.
	mouseEnabled bool

	// imagesEnabled shows pictures the agent views.
	imagesEnabled bool

	// themeKey identifies the currently applied theme so applyTheme can
	// skip the expensive style rebuild when switching to a provider that
	// resolves to the same theme.
	themeKey string

	// userThemeSelected records that the user explicitly chose a theme
	// during this session. It guards against provider-driven theme swaps
	// discarding that choice, even in client/server mode where the
	// config round-trip may not reflect the selection immediately.
	userThemeSelected bool

	// hostTheme tracks the theme a host application pushes through the
	// server (see hosttheme.go).
	hostTheme hostThemeState

	focus uiFocusState
	state uiState
	mode  uiInputMode

	// Frame memoization (see framecache.go). scrollOnlyUpdate is set by
	// handlers that change nothing but the chat scroll position; frameDirty
	// overrides it when a layout change happens in the same update.
	frames           *frameCache
	scrollOnlyUpdate bool
	frameDirty       bool
	frameSkipPut     bool
	frameGCArmed     bool
	// dialogMotionOnly marks an update that only moved the pointer over
	// the dialogs, so View redraws just them over the kept backdrop.
	dialogMotionOnly bool
	// pointerStill marks an update that only moved the pointer, over
	// nothing that reacts to it, so View serves the frame it served last.
	pointerStill bool
	served       servedFrame

	// backdropCursor is the cursor the backdrop last drew, shown while a
	// docked terminal is open but does not hold the focus.
	backdropCursor *tea.Cursor
	renderer       frameRenderer
	// planReadySessionID holds the session whose plan run emitted the
	// plan-ready marker but has not been confirmed for execution yet. It
	// lets the user reopen the handoff prompt after dismissing it.
	planReadySessionID string
	// modeSwitching is true while the async agent-model update kicked off
	// by setInputMode is still in flight; sending is blocked meanwhile.
	modeSwitching bool
	// modeAdopted is set when mode follows a switch of the shared main
	// agent that another client made (see followMainAgent), and cleared
	// when this client switches.
	modeAdopted bool

	keyMap KeyMap
	keyenh tea.KeyboardEnhancementsMsg

	dialog *dialog.Overlay
	status *Status

	// isCanceling tracks whether the user has pressed escape once to cancel.
	isCanceling bool
	// summarizingNote is the in-flight status of a compaction, surfaced
	// through the editor placeholder, and summarizingNoteSession is the
	// session it belongs to. The pair rather than a bare string because a
	// compaction keeps running when the user switches away, and its status
	// must not follow them to the next session.
	summarizingNote string
	// pendingPreview is a checkpoint the user has been shown but has not yet
	// accepted. The session still has its full history while it is set.
	pendingPreview         *compaction.Preview
	summarizingNoteSession string

	// bangMode tracks whether the editor is in bang (!) shell mode.
	bangMode     bool
	bangWasEmpty bool // true when bang prompt became empty on last keystroke

	// sessionLoad tracks the latest session load, so a superseded one is
	// never applied and the nested transcripts it reads after the apply
	// do not lose the events that arrive meanwhile.
	sessionLoad sessionLoad

	// freeOSMemory returns freed memory to the OS after the chat items are
	// replaced (debug.FreeOSMemory outside tests). memReleaseSeq numbers
	// the scheduled releases so only the latest one runs.
	freeOSMemory  func()
	memReleaseSeq uint64

	// pendingBangCommand holds a shell command that was issued before
	// the session finished loading. The loadSessionMsg handler creates
	// the pending UI item and starts execution once the chat list is
	// stable, eliminating races between session load and shell output.
	pendingBangCommand string

	// bangCancel cancels a running bang-mode shell command. Nil when no
	// bang command is in progress. Set by runShellCommand, cleared by
	// shellResultMsg. Checked by isAgentBusy and cancelAgent so that
	// Escape works for bang commands the same way it does for agent runs.
	bangCancel context.CancelFunc

	// interactiveBang tracks whether the bang-mode prompt is set up to run
	// the command in the embedded interactive terminal (typed with a
	// second leading "!", or bang mode with an empty command).
	interactiveBang bool
	// privateBang marks an interactive terminal typed with a third "!":
	// the agent can neither see it nor get its transcript.
	privateBang bool

	// activeTerminal is the embedded interactive terminal on screen, drawn
	// under the dialogs. Nil when no session is open.
	activeTerminal *activeTerminalSession

	// detachedTerminal holds a terminal whose panel was hidden because the
	// user switched to another chat session. The process keeps running; the
	// panel comes back when that session is opened again.
	detachedTerminal *activeTerminalSession

	// lastTerminalBell is the last child bell the status bar surfaced.
	lastTerminalBell time.Time

	// liveBangRuns counts the bang commands and user terminals this UI ran,
	// and so shows live, whose stored copy has not arrived yet. That copy is
	// skipped so the command shows once; any other stored one, such as a
	// command another client ran in the session, is shown.
	liveBangRuns map[bangRun]int

	header *header

	// sendProgressBar instructs the TUI to send progress bar updates to the
	// terminal.
	sendProgressBar    bool
	progressBarEnabled bool

	// turnOutcome is the result of the last agent turn (done or error),
	// reported to the terminal until the user has seen it. See
	// trackTurnOutcome.
	turnOutcome tea.ProgramState

	// caps hold different terminal capabilities that we query for.
	caps common.Capabilities

	// Editor components
	prompt promptEditor

	// textareaMouseSelecting tracks whether a mouse selection gesture is
	// currently in progress within the textarea (left button held after a
	// click inside the textarea region).
	textareaMouseSelecting bool

	// Active inline editor replaces the textarea when non-nil.
	activeInline dialog.InlineEditor
	// inlineCursor stores the cursor from the last inline editor
	// Draw call, used by the cursor positioning logic below.
	inlineCursor *tea.Cursor

	// Attachment list
	attachments *attachments.Attachments

	readyPlaceholder   string
	workingPlaceholder string

	// Completions state
	completions              *completions.Completions
	completionsOpen          bool
	completionsStartIndex    int
	completionsQuery         string
	completionsPositionStart image.Point // x,y where user typed '@'

	// Chat components
	chat *Chat

	// onboarding state
	onboarding struct {
		yesInitializeSelected bool
		// buttons is where the last frame drew the initialize prompt's
		// buttons; hovered is 1 + the index of the one under the pointer,
		// or 0; pressed is the one a held press began on.
		buttons *lipgloss.Compositor
		hovered int
		pressed common.ButtonPress
	}

	// chromePress is the details hint or the pill a held press began on.
	// See chromeButtonAt.
	chromePress common.ButtonPress

	// lspStates / lspDiagnostics memoize the workspace LSP state and
	// per-server severity counts (each probe behind them is a synchronous
	// HTTP round-trip in client/server mode, and the sidebar, landing view,
	// and compact header render them every frame). LSP events refresh them
	// off-thread with a TTL backstop; see lsp.go.
	lspStates        map[string]workspace.LSPClientInfo
	lspDiagnostics   map[string]lsp.DiagnosticCounts
	lspFetchInFlight bool
	// lspRefreshQueued records that an LSP event arrived while a fetch was
	// already in flight; applyLSPStates re-dispatches so the freshest state
	// still lands.
	lspRefreshQueued bool
	lspCheckedAt     time.Time

	// mcpStates memoizes the workspace MCP state (a synchronous probe in
	// client/server mode) and its off-thread refresh bookkeeping. MCP
	// state_changed events refresh it off-thread with a TTL backstop and a
	// retry loop while servers are starting; see mcp.go.
	mcpStates        map[string]mcp.ClientInfo
	mcpFetchInFlight bool
	// mcpRefreshQueued records that a refresh was requested while a fetch
	// was already in flight; applyMCPStates re-dispatches so the freshest
	// state still lands.
	mcpRefreshQueued bool
	mcpCheckedAt     time.Time
	// mcpStartingRetries counts the consecutive starting-state re-probes
	// driving the retry loop's exponential backoff. Event-driven refreshes
	// renew the budget; settled states reset it.
	mcpStartingRetries int

	// skills
	skillStates []*skills.SkillState
	// skillsDisabledOverrides mirrors the repository-scoped disabled set
	// so the sidebar can filter without blocking on workspace calls.
	skillsDisabledOverrides map[string]bool
	// skillsEnabledOverrides mirrors the repository-scoped enabled set
	// (config-disabled skills re-enabled for this repository).
	skillsEnabledOverrides map[string]bool
	// skillItems caches the sidebar's skill list; see skillStatusItems.
	skillItems    []skillStatusItem
	skillItemsCfg *config.Config
	// skillsSection caches the sidebar's skills section rendered at
	// skillsSectionWidth; see sidebarSkillsSection.
	skillsSection      string
	skillsSectionWidth int

	// sidebarLogo keeps a cached version of the sidebar sidebarLogo.
	sidebarLogo string
	// sidebarFiles memoizes the sidebar's modified files section, which
	// renders every changed file; see sidebarFilesSection.
	sidebarFiles sidebarFilesCache
	// sidebarMemo memoizes the joined and clipped sidebar; see sidebarMemo.
	sidebarMemo sidebarMemo

	// Sidebar scroll state for virtual scrolling.
	sidebarOffset           int  // current scroll offset in lines
	sidebarScrollable       bool // true when sidebar content exceeds available height
	sidebarScrollbarVisible bool
	sidebarScrollbarNear    bool // the pointer is near enough the bar to keep it shown
	sidebarScrollbarSeq     int  // sequence number for auto-hide timer
	sidebarScrollbarArmed   int  // the sequence number whose timer is running
	sidebarBar              common.ScrollBar
	sidebarMaxOffsetVal     int    // max scroll offset, computed in updateSidebarScrollState
	sidebarContent          string // cached rendered sidebar content
	sidebarTotalLines       int    // total lines in sidebarContent
	sidebarContentHeight    int    // available height for sidebar content
	sidebarContentWidth     int    // available width for sidebar content
	sidebarDrawLogo         string // logo to render (may differ from sidebarLogo for short heights)

	// Notification state
	notifyBackend       notification.Backend
	notifyWindowFocused bool
	// custom commands & mcp commands
	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt

	// forceCompactMode tracks whether compact mode is forced by user toggle
	forceCompactMode bool

	// isCompact tracks whether we're currently in compact layout mode (either
	// by user toggle or auto-switch based on window size)
	isCompact bool

	// detailsOpen tracks whether the details panel is open (in compact mode)
	detailsOpen bool
	// detailsHintLit lights the header hint that opens and closes the
	// details panel, which is under the pointer.
	detailsHintLit bool
	// detailsPanel is where the last frame drew the open details panel.
	detailsPanel image.Rectangle

	// pills state
	pillsExpanded     bool
	pillsAutoExpanded bool
	// todoPillArea is where the last render put the to-do pill and its key
	// hint, which open and close the to-do list.
	todoPillArea image.Rectangle
	// queuedSeq numbers the items of queued prompts, so each gets its own
	// id in the transcript.
	queuedSeq uint64
	// promptQueue is what the queued messages at the end of the transcript
	// show. Its server side is event-driven with a TTL backstop, fetched
	// off-thread by dispatchPromptQueueRefresh (see workspace_cache.go).
	promptQueue          promptQueue
	promptQueueCheckedAt time.Time
	promptQueueInFlight  bool
	// promptQueueGen is bumped by every queue state transition; an
	// in-flight fetch captures it at dispatch and its result is discarded
	// if the generation has moved on (see workspace_cache.go).
	promptQueueGen uint64
	// agentBusyCache / permModeCache memoize the workspace busy and
	// permission-mode probes (synchronous HTTP round-trips in client/server
	// mode). Reads never probe; refreshes happen off-thread (see
	// workspace_cache.go).
	agentBusyCache    ttlCache
	permModeCache     modeTTLCache
	busyFetchInFlight bool
	// agentReady / agentModel memoize the coordinator readiness and
	// selected model (AgentIsReady/AgentModel are synchronous HTTP GETs in
	// client/server mode, and modelInfo renders them every frame). Seeded
	// once at construction and refreshed by the same off-thread probe as
	// agentBusyCache.
	agentReady bool
	agentModel workspace.AgentModel
	// lastAssistantModel is the model that answered the latest assistant
	// message in the current session; shown as the routed model when a
	// router is active.
	lastAssistantModel config.SelectedModel
	// busyFetchGen is bumped by every busy/permission state transition;
	// like promptQueueGen it lets a stale in-flight probe result be
	// discarded and re-fetched instead of clobbering newer state.
	busyFetchGen uint64
	// probedSessionBusy is the last busy probe of probedSession, covering
	// runs this client did not start.
	probedSession     string
	probedSessionBusy bool
	// backgroundJobs is how many background shells the agent had running
	// for probedSession as of the last busy probe.
	backgroundJobs int
	pillsView      string
	// pillAreas is where the last renderPills put each pill and the ctrl+t
	// hint, within the pills area; pillHover is the one under the pointer.
	pillAreas [pillTargets]image.Rectangle
	pillHover pillTarget

	// todoIsSpinning animates the in-progress todo icon in the pills. Its
	// frame is derived from the shared animation clock; lastTodoSpinnerFrame
	// is the frame the pills were last rendered with.
	todoIsSpinning       bool
	lastTodoSpinnerFrame int

	// pending is the turn this client sent; the placeholder items in the
	// chat are derived from it by syncPendingItem.
	pending pendingTurn

	// preThemeStyles stores the styles before a theme preview so we can revert.
	preThemeStyles *styles.Styles

	// program is the running Bubble Tea program, set via SetProgram. It is
	// needed to release and restore the terminal when a terminal-based GPG
	// pinentry dialog takes over the screen.
	program *tea.Program

	// resumeCommand brings Crush back after the terminal restarts, and
	// quitting is set once the user quits so the terminal forgets it. See
	// programResume.
	resumeCommand []string
	quitting      bool

	// pinentryActive tracks whether the terminal is currently handed over
	// to a pinentry dialog; pinentryTouchPending tracks the last
	// touch state gpg reported, so repeated events do not re-show the hint.
	pinentryActive       bool
	pinentryTouchPending bool
	// pinentryCtrlL tracks whether the active pinentry dialog is an
	// ncurses flavor that repaints its UI on Ctrl-L.
	pinentryCtrlL bool
	// pinentryTermMu serializes terminal release/restore commands, which
	// Bubble Tea runs on separate goroutines.
	pinentryTermMu sync.Mutex

	// mouse highlighting related state
	lastClickTime time.Time
	// lastActivation is where and when a click last activated a control.
	// See the tea.MouseClickMsg case in Update.
	lastActivation clickActivation
	hoverX         int
	hoverY         int
	// coveredPress is the button of a press that nothing beneath the
	// dialogs saw, until its release, and pressDropped is set when the
	// dialogs didn't see it either. See coveredGesture.
	coveredPress tea.MouseButton
	pressDropped bool
	// windowFocus ignores the clicks that focus the terminal's window, and
	// focusReports counts the times it got its focus back.
	windowFocus  windowFocus
	focusReports int

	// subAgentsRunning is how many subagents were still working as of the
	// last update. Counting them walks the whole transcript, and the header
	// needs the number on every frame, so it is counted once per update
	// rather than once per frame.
	subAgentsRunning int

	// animClock drives every spinner, in the transcript and the chrome.
	animClock animClock

	// plugins holds what the TUI keeps for plugins: widget frames and
	// text, and the timer that runs their jobs.
	plugins pluginState

	// hyperCredits is the remaining Hyper credits as last fetched from
	// the /v1/credits endpoint. It is nil when no fetch has reported a
	// balance yet, or when the team has hypercredit display disabled, and
	// no balance is rendered in either case.
	hyperCredits *int

	// usageMeters is the quota the provider behind the current model last
	// reported, unfiltered: which meters apply to the model in use is decided
	// when drawing, so switching models narrows the display without a
	// refetch. Empty until a fetch lands, and empty for providers that
	// declare no report.
	usageMeters []usage.Meter
	// usageProvider is the provider usageMeters was fetched for. The pair is
	// replaced together, so switching to a model on another provider never
	// shows limits that do not apply to it.
	usageProvider string

	// gitBranch is the workspace's checked-out branch as of the last poll,
	// empty when there is none to show. Reading it costs a file read
	// locally and a request in client/server mode, so renders take it from
	// here rather than asking the workspace per frame.
	gitBranch string
	// gitBranchPollGen is the generation of the live branch poll timer. A
	// tick from an older generation belongs to a superseded timer and is
	// dropped, so restarting the poll never runs two timers at once.
	gitBranchPollGen uint64

	// nerdFonts reports whether the terminal renders Nerd Font glyphs.
	nerdFonts bool

	// Prompt history for up/down navigation through previous messages.
	promptHistory struct {
		messages []string
		index    int
		draft    string
	}
}

// New creates a new instance of the [UI] model.
func New(com *common.Common, initialSessionID string, continueLast bool) *UI {
	// Key hints pick up their labels through a package-level setting rather
	// than state on the model, so the option has to be applied before
	// anything draws.
	keyhint.Configure(com.Config())

	// Read the live config on every lookup so a reload that changes a
	// plugin's tool is picked up by the next render.
	chat.CustomToolLookup = func(name string) (config.CustomToolConfig, bool) {
		cfg := com.Config()
		if cfg == nil {
			return config.CustomToolConfig{}, false
		}
		t, ok := cfg.CustomTools[name]
		return t, ok
	}

	// Editor components
	ta := newPromptEditor()
	ta.SetStyles(com.Styles.Editor.Textarea)
	ta.SetMode(com.Config().Options.TUI.EditorMode)
	ta.Focus()

	ch := NewChat(com, com.Config().Options.TUI.Scrollbar)
	ch.SetVerbosity(com.Config().Options.TUI.Verbosity)

	keyMap := DefaultKeyMap()

	// Completions component
	comp := completions.New(
		com.Styles.Completions.Normal,
		com.Styles.Completions.Focused,
		com.Styles.Completions.Match,
	)

	// Attachments component
	attachments := attachments.New(
		attachments.NewRenderer(com.Styles.Attachments),
		attachmentsKeymap(keyMap),
	)

	header := newHeader(com)

	ui := &UI{
		com:                 com,
		dialog:              dialog.NewOverlay(),
		keyMap:              keyMap,
		prompt:              ta,
		chat:                ch,
		header:              header,
		completions:         comp,
		attachments:         attachments,
		frames:              newFrameCache(frameCacheTTL, frameCacheMaxEntries),
		lspStates:           make(map[string]workspace.LSPClientInfo),
		mcpStates:           make(map[string]mcp.ClientInfo),
		notifyBackend:       notification.NoopBackend{},
		notifyWindowFocused: true,
		initialSessionID:    initialSessionID,
		freeOSMemory:        debug.FreeOSMemory,
		continueLastSession: continueLast,
		skillStates:         skills.GetLatestStates(),
	}

	status := NewStatus(com, ui)

	// Seed the active theme key from the large model provider so the
	// first model selection can correctly skip a redundant theme swap.
	if cfg := com.Config(); cfg != nil {
		ui.themeKey = styles.ThemeKeyForProvider(cfg.Models[config.SelectedModelTypeLarge].Provider)
		ui.userThemeSelected = common.ThemeNameFromConfig(cfg) != ""
	}

	// Seed the permission-mode cache once at construction; afterwards it is
	// kept fresh by write-through toggles and off-thread refreshes so Update
	// and View never probe the workspace synchronously.
	permMode := com.Workspace.PermissionMode()
	ui.permModeCache.set(permMode)

	// Seed the memoized agent ready/model state the same way so the first
	// frame renders the model info; the busy probe keeps it fresh
	// afterwards.
	if com.Workspace.AgentIsReady() {
		ui.agentReady = true
		ui.agentModel = com.Workspace.AgentModel()
	}
	ui.mode = uiInputModeCode
	if ui.agentModel.Agent == config.AgentPlan {
		// The workspace opened in plan mode (options.default_mode), or
		// another client of a server workspace is planning.
		ui.mode = uiInputModePlan
	}
	ui.setEditorPrompt(permMode)
	ui.randomizePlaceholders()
	ui.prompt.SetPlaceholder(ui.readyPlaceholder)
	// Not browsing the history until it loads: Esc must reach the prompt,
	// where it leaves vim's and Helix's insert mode.
	ui.promptHistory.index = -1
	ui.status = status

	// Initialize compact mode from config
	ui.forceCompactMode = com.Config().Options.TUI.CompactMode

	// set onboarding state defaults
	ui.onboarding.yesInitializeSelected = true

	desiredState := uiLanding
	desiredFocus := uiFocusEditor
	// Onboard while nothing can serve a request: that includes the case
	// where every configured provider is waiting on a sign-in, so the
	// picker still lists their models and selecting one opens the sign-in.
	if com.Workspace.ShouldOnboard() || !com.Config().HasUsableSelection() {
		desiredState = uiOnboarding
	} else if n, _ := com.Workspace.ProjectNeedsInitialization(); n {
		desiredState = uiInitialize
	}

	// set initial state
	ui.setState(desiredState, desiredFocus)

	opts := com.Config().Options

	// disable indeterminate progress bar
	ui.progressBarEnabled = opts.Progress == nil || *opts.Progress
	// enable transparent mode
	ui.isTransparent = opts.TUI.IsTransparent()
	// enable mouse support (default on)
	ui.mouseEnabled = opts.TUI.Mouse == nil || *opts.TUI.Mouse
	// show pictures (default on)
	ui.imagesEnabled = opts.TUI.ImagesEnabled()
	ui.chat.showImages = ui.imagesEnabled

	return ui
}

// SetProgram gives the model a handle to the running Bubble Tea program.
// It is used to release and restore the terminal when a terminal-based GPG
// pinentry dialog takes over the screen. Must be called before the program
// starts processing pinentry events.
func (m *UI) SetProgram(program *tea.Program) {
	m.program = program
}

// Init initializes the UI model.
func (m *UI) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.state == uiOnboarding {
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// load the user commands async
	cmds = append(cmds, m.loadCustomCommands())
	// Prime the memoized LSP state off-thread.
	if cmd := m.requestLSPRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// load initial session if specified
	initialSession := m.loadInitialSession()
	if initialSession != nil {
		cmds = append(cmds, initialSession)
	}
	// loadSessionMsg reloads history for whichever session arrives, so
	// doing it here too would be discarded — and with no session set yet
	// it reads every user message in the database, which the pending
	// session load then queues behind on the single connection.
	if initialSession == nil {
		cmds = append(cmds, m.loadPromptHistory())
	}
	// Prime the ChatGPT model catalog: a signed-in OpenAI provider
	// whose catalog is missing (the fetch at login failed, or the
	// credentials predate it) refills lazily, so the models dialog shows
	// the subscription section as soon as it is opened.
	cmds = append(cmds, m.updateAgentModelCmd(func() tea.Msg {
		_ = m.com.Workspace.UpdateAgentModel(context.TODO())
		return nil
	}))
	// Prime the memoized busy/permission state off-thread.
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// The credits balance is shown from the first frame on, so fetch it
	// right away and keep polling it while Crush sits idle. The poll runs
	// for every provider: it is a no-op unless Hyper is selected.
	if m.com.IsHyper() {
		cmds = append(cmds, m.fetchHyperCredits())
	}
	// Same for a plan that reports its remaining quota: show it from the
	// first frame and keep it fresh. The fetch is a no-op unless the current
	// model's provider declares where to read it.
	cmds = append(cmds, m.fetchUsage(), m.usageTicker())
	// The branch is shown from the first frame on, so read it now and keep
	// polling for checkouts made outside Crush.
	cmds = append(cmds, m.fetchGitBranch(), m.gitBranchTicker())
	cmds = append(cmds, detectNerdFonts(m.com.Config().Options.TUI))
	cmds = append(cmds, m.hyperCreditsTicker())
	// Prime the memoized MCP state off-thread. There is deliberately no
	// wait for server-side MCP initialization: the init gate is
	// process-local and only armed where mcp.Initialize runs (the server),
	// so waiting here is a no-op in client/server mode. The retry loop and
	// TTL backstop in mcp.go converge on the settled states instead.
	if cmd := m.requestMCPRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// loadInitialSession loads the initial session if one was specified on startup.
func (m *UI) loadInitialSession() tea.Cmd {
	switch {
	case m.state != uiLanding:
		// Only load if we're in landing state (i.e., fully configured)
		return nil
	case m.initialSessionID != "":
		return m.loadSession(m.initialSessionID)
	case m.continueLastSession:
		// The load is registered here, on the event loop; the command only
		// finds out which session it is for.
		ctx, seq := m.beginSessionLoad()
		return func() tea.Msg {
			sessions, err := m.com.Workspace.ListSessions(ctx)
			if err != nil || len(sessions) == 0 {
				return nil
			}
			return m.sessionLoadCmd(ctx, seq, sessions[0].ID)()
		}
	default:
		return nil
	}
}

// sendNotification returns a command that sends a notification if allowed by policy.
func (m *UI) sendNotification(n notification.Notification) tea.Cmd {
	if !m.shouldSendNotification() {
		return nil
	}

	return m.notifyBackend.Send(n)
}

// selectNotificationBackend chooses the appropriate notification backend based
// on terminal capabilities, environment, and user configuration. This is a pure
// function that should be called once during initialization or when capabilities
// change.
func selectNotificationBackend(caps common.Capabilities, cfg *config.Config) notification.Backend {
	// Check for explicit user preference first.
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications != "" {
		switch cfg.Options.Notifications {
		case "native":
			if !notification.NativeSupported {
				slog.Debug("Native notifications unavailable on this platform; using OSC backend")
				return notification.NewOSCBackend(notification.Icon)
			}
			slog.Debug("Using native backend (user preference)")
			return notification.NewNativeBackend(notification.Icon)
		case "osc":
			slog.Debug("Using OSC backend (user preference)")
			return notification.NewOSCBackend(notification.Icon)
		case "bell":
			slog.Debug("Using bell backend (user preference)")
			return notification.NewBellBackend()
		case "disabled":
			slog.Debug("Notifications disabled (user preference)")
			return notification.NoopBackend{}
		case "auto":
			// Fall through to auto-detection below.
		default:
			slog.Warn("Unknown notification style, using auto", "style", cfg.Options.Notifications)
		}
	}

	// Auto-detect based on environment and capabilities.
	_, isSSH := caps.Env.LookupEnv("SSH_TTY")

	// SSH sessions use terminal-based notifications.
	if isSSH {
		slog.Debug("Selected OSCBackend for SSH session")
		return notification.NewOSCBackend(notification.Icon)
	}

	// Local sessions: prefer OSC on macOS because the native backend (beeep)
	// uses terminal-notifier or AppleScript, which is slow and doesn't display
	// icons properly. Also prefer OSC where native notifications are unavailable
	// (illumos/solaris).
	if runtime.GOOS == "darwin" || !notification.NativeSupported {
		slog.Debug("Selected OSCBackend for local session", "native_supported", notification.NativeSupported)
		return notification.NewOSCBackend(notification.Icon)
	}

	// Non-macOS local sessions use native OS notifications if focus events are supported.
	// Without focus events, we can't suppress notifications when focused, so
	// we disable them entirely to avoid spamming the user.
	if caps.ReportFocusEvents {
		slog.Debug("Selected NativeBackend for local session")
		return notification.NewNativeBackend(notification.Icon)
	}

	slog.Debug("Selected NoopBackend (focus events not supported)")
	return notification.NoopBackend{}
}

func (m *UI) updateNotificationBackend() {
	cfg := m.com.Config()
	m.notifyBackend = selectNotificationBackend(m.caps, cfg)
}

// shouldSendNotification returns true if notifications should be sent based on
// current state. Focus reporting must be supported, window must not be
// focused, and notifications must not be disabled in config.
func (m *UI) shouldSendNotification() bool {
	cfg := m.com.Config()
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications == "disabled" {
		return false
	}
	return m.caps.ReportFocusEvents && !m.notifyWindowFocused
}

// setState changes the UI state and focus.
func (m *UI) setState(state uiState, focus uiFocusState) {
	if state == uiLanding {
		// Always turn off compact mode when going to landing
		m.isCompact = false
	}
	m.state = state
	m.focus = focus
	// Changing the state may change layout, so update it.
	m.updateLayoutAndSize()
}

// loadCustomCommands loads the custom commands asynchronously.
func (m *UI) loadCustomCommands() tea.Cmd {
	return func() tea.Msg {
		customCommands, err := commands.LoadCustomCommands(m.com.Config())
		if err != nil {
			slog.Error("Failed to load custom commands", "error", err)
		}
		// Append user-invocable skills as commands.
		skillEntries, err := m.com.Workspace.ListSkills(context.Background())
		if err != nil {
			slog.Error("Failed to load skill commands", "error", err)
		}
		customCommands = append(customCommands, commands.FromSkillCatalog(skillEntries)...)
		return userCommandsLoadedMsg{Commands: customCommands}
	}
}

// scaledWheelLines converts a coalesced wheel delta into whole scroll lines
// using the configured scroll speed multiplier. Fractional results below one
// line are accumulated so sub-1 speeds still scroll over successive events.
// A change of scroll direction drops the leftover fraction, matching the
// wheel filter restarting its count on a direction flip.
func (m *UI) scaledWheelLines(delta float64) int {
	speed := config.DefaultScrollSpeed
	if cfg := m.com.Config(); cfg != nil && cfg.Options != nil {
		speed = cfg.Options.TUI.ScrollSpeedValue()
	}
	if m.wheelRemainder != 0 && (delta > 0) != (m.wheelRemainder > 0) {
		m.wheelRemainder = 0
	}
	scaled := delta*speed + m.wheelRemainder
	lines := int(scaled)
	m.wheelRemainder = scaled - float64(lines)
	return lines
}

// applyChatScroll scrolls the chat by lines and, if the selection is then
// outside the viewport, moves it to the nearest visible edge. The selection
// is moved rather than scrolled to so a large coalesced delta is applied in
// full instead of being rewound to the selected item.
func (m *UI) applyChatScroll(lines int) {
	m.chat.ScrollBy(lines)
	if m.chat.SelectedItemInView() {
		return
	}
	if lines > 0 && m.chat.AtBottom() {
		m.chat.SelectLast()
		return
	}
	m.chat.SelectNearestInView(lines < 0)
}

// loadMCPrompts loads the MCP prompts asynchronously.
func (m *UI) loadMCPrompts() tea.Msg {
	prompts, err := m.com.Workspace.ListMCPPrompts(context.Background())
	if err != nil {
		slog.Error("Failed to load MCP prompts", "error", err)
	}
	if prompts == nil {
		// flag them as loaded even if there is none or an error
		prompts = []commands.MCPPrompt{}
	}
	return mcpPromptsLoadedMsg{Prompts: prompts}
}

// Update handles updates to the UI model.
func (m *UI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if held, ok := msg.(heldMotionMsg); ok {
		_, motionCmd := m.Update(held.motion)
		_, thenCmd := m.Update(held.then)
		return m, tea.Batch(motionCmd, thenCmd)
	}
	var cmds []tea.Cmd
	m.beginFrameUpdate()
	// Update terminal capabilities
	m.caps.Update(msg)
	m.trackTurnOutcome(msg)
	if paste, ok := msg.(tea.PasteMsg); ok {
		// A text input's sanitizer turns \r and \n into separate line
		// breaks, so every input gets the paste with LF line endings.
		paste.Content = strings.ReplaceAll(paste.Content, "\r\n", "\n")
		msg = paste
	}
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg:
		// Typing means the window has focus, even if the report of it went
		// astray, as while another program had the terminal.
		m.windowFocus = windowFocused
		m.putOutHover()
	}
	if click, ok := msg.(tea.MouseClickMsg); ok {
		// We only use the left button for now, and the right one in the
		// mode menu, where it sets the default mode.
		if click.Button != tea.MouseLeft && (click.Button != tea.MouseRight || m.frontModeMenu() == nil) {
			return m, nil
		}
		// A habitual double-click sends its second click right after the
		// first one opened, closed, or toggled something. Ignoring that
		// second press on the same cell stops it from acting on whatever is
		// now under the pointer, while a quick click elsewhere still acts.
		if m.lastActivation.repeatedBy(click) {
			m.dropPress(click.Button)
			return m, nil
		}
		// The click that focuses the window isn't meant for what it lands
		// on.
		if m.windowFocus != windowFocused {
			m.dropPress(click.Button)
			return m, nil
		}
	}
	if m.coveredGesture(msg) {
		m.pointerStill = true
		if motion, ok := msg.(tea.MouseMotionMsg); ok && motion.Button != tea.MouseNone {
			m.pointerStill = !m.putOutHover()
		}
		return m, nil
	}
	// An open dialog is modal: it takes pointer input and pastes, and
	// nothing it covers sees them.
	if m.dialog.HasDialogs() {
		switch msg := msg.(type) {
		case tea.MouseClickMsg:
			m.releasePointerBeneathDialog()
			action := m.dialog.Update(msg)
			if dialog.Activates(action) {
				m.lastActivation = activatedBy(msg)
			}
			return m, m.handleDialogAction(action)
		case tea.MouseMotionMsg:
			// Moving the pointer with no button down lights what is under it
			// in the front dialog; over nothing that reacts to it, the frame
			// stays as it was.
			if msg.Button == tea.MouseNone && !m.chat.mouseDown && !m.textareaMouseSelecting {
				beneath, _ := m.hover(-1, -1)
				m.dialogMotionOnly = m.dialog.Hover(msg.X, msg.Y) && !beneath
				m.pointerStill = !m.dialogMotionOnly && !beneath
				return m, nil
			}
			// Moving the pointer over the dialogs changes only the dialogs,
			// unless it ends a gesture begun beneath them.
			m.dialogMotionOnly = !m.releasePointerBeneathDialog()
			m.dialog.Update(msg)
			return m, nil
		case tea.MouseReleaseMsg:
			m.releasePointerBeneathDialog()
			// A release acts where it ends a press on the same button, or
			// a drag from the mode badge over a mode.
			action := m.dialog.Update(msg)
			if dialog.Activates(action) {
				m.lastActivation = activatedBy(msg)
			}
			return m, m.handleDialogAction(action)
		case common.CoalescedWheelMsg:
			// A wheel only scrolls, but what it scrolls to may need
			// loading, such as the preview of a file.
			if action, ok := m.dialog.Update(msg).(dialog.ActionCmd); ok {
				return m, action.Cmd
			}
			return m, nil
		case tea.PasteMsg:
			return m, m.handleDialogMsg(msg)
		}
	}
	switch msg := msg.(type) {
	case tea.EnvMsg:
		// Is this Windows Terminal?
		if !m.sendProgressBar {
			m.sendProgressBar = slices.Contains(msg, "WT_SESSION")
		}
		cmds = append(cmds, common.QueryCmd(uv.Environ(msg)))
	case tea.ModeReportMsg:
		m.updateNotificationBackend()
	case tea.FocusMsg:
		slowPoll := m.gitBranchPollDelay() == gitBranchBlurredPollInterval
		m.notifyWindowFocused = true
		if slowPoll {
			// The branch poll slowed down while unfocused: catch up on
			// checkouts made in the meantime and restart the poll at the
			// regular interval, superseding the slow timer.
			m.gitBranchPollGen++
			cmds = append(cmds, m.fetchGitBranch(), m.gitBranchTicker())
		}
		if m.windowFocus == windowBlurred {
			m.windowFocus = windowRefocused
			m.focusReports++
			report := m.focusReports
			cmds = append(cmds, tea.Tick(focusedDrawDelay, func(time.Time) tea.Msg {
				return focusedDrawMsg{report: report}
			}))
		}
	case focusedDrawMsg:
		// A frame drawn since an earlier focus report says nothing about
		// the click that focuses the window this time.
		if m.windowFocus == windowRefocused && msg.report == m.focusReports {
			m.windowFocus = windowFocused
		}
	case tea.BlurMsg:
		m.notifyWindowFocused = false
		m.windowFocus = windowBlurred
		// Terminals report no pointer leaving their window, but focus going
		// elsewhere mostly means it did: put out what it lit.
		m.putOutHover()
		m.letGo()
	case dialog.CollapseInlineMsg:
		m.focusActiveInline(uiFocusMain)
	case pubsub.Event[notify.Notification]:
		if cmd := m.handleAgentNotification(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[notify.RunComplete]:
		m.endPendingTurn(msg.Payload.SessionID)
		if cmd := m.handlePlanHandoff(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case busyStateMsg:
		cmds = append(cmds, m.applyBusyState(msg)...)
	case promptQueueMsg:
		cmds = append(cmds, m.applyPromptQueue(msg)...)
	case lspStatesMsg:
		if cmd := m.applyLSPStates(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case agentModelChangedMsg:
		// The coordinator model changed (selection, thinking, reasoning):
		// re-fetch the memoized ready/model state off-thread.
		m.invalidateBusyCaches()
		m.invalidateSkillItems()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case routersChangedMsg:
		cmds = append(cmds, m.applyRoutersChanged(msg))
	case agentRunSubmittedMsg:
		// The fetch below shows the prompt if it was queued.
		m.promptQueue.Settle(msg.pendingID)
		if msg.err != nil {
			// The run never started, so no terminal event is coming to
			// retire its spinner.
			m.endPendingTurn(msg.sessionID)
			cmds = append(cmds, util.ReportError(msg.err))
		}
		// A prompt was just accepted (run started or enqueued): fetch the
		// authoritative busy/queue state to confirm the optimistic values
		// sendMessage wrote.
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case sessionLoadFailedMsg:
		if msg.seq != m.sessionLoad.seq {
			// A newer load (or leaving the session) superseded this one.
			break
		}
		m.finishSessionLoad()
		cmds = append(cmds, util.ReportError(msg.err))
	case loadSessionMsg:
		if msg.seq != m.sessionLoad.seq {
			// A newer load (or leaving the session) superseded this one;
			// applying it would show a session the user has moved away from.
			break
		}
		if m.forceCompactMode {
			m.isCompact = true
		}
		// Plan mode is scoped to the session it was enabled in: switching
		// to another session falls back to code mode and drops any pending
		// plan handoff. (Loading the session that was just created for the
		// first plan-mode prompt is not a switch; the IDs match then.)
		if m.session == nil || m.session.ID != msg.session.ID {
			if cmd := m.resetPlanModeState(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			m.turnOutcome = ""
		}
		m.setState(uiChat, m.focus)
		m.session = msg.session
		m.sessionLoad.applied = true
		m.sidebarOffset = 0
		m.sessionFiles = msg.files

		// The interactive terminal belongs to the chat session it was opened
		// in: switching sessions hides it (the process keeps running), and
		// returning to that session brings the panel back.
		if m.activeTerminal != nil && m.activeTerminal.chatSessionID != msg.session.ID {
			if cmd := m.detachTerminal(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else if cmd := m.restoreDetachedTerminal(msg.session.ID); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Session switch: the memoized busy state and queued prompts
		// belong to the previous session. Drop them and re-fetch
		// off-thread so the queued messages and esc behavior track the new
		// session instead of a stale one.
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		m.promptQueue.Reset()
		m.promptQueueCheckedAt = time.Time{}
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.startLSPs(msg.lspFilePaths()))
		msgs := msg.messages
		if cmd := m.setSessionMessagesWithBusy(msgs, msg.dispatchBusy); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.scheduleMemRelease())
		// The nested agent transcripts are read now, after the transcript
		// is up, and attached when they land.
		if cmd := m.loadNestedTranscriptsCmd(msgs); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.recordLastAssistantModel(msgs)
		if cmd := m.autoExpandPillsIfReasonable(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// If a bang command was issued before the session finished
		// loading, start it now that the chat list is stable.
		if m.pendingBangCommand != "" {
			cmds = append(cmds, m.runShellCommandInternal(m.pendingBangCommand, true))
			m.pendingBangCommand = ""
		}
		if hasInProgressTodo(m.session.Todos) {
			// only start spinner if there is an in-progress todo
			if m.isAgentBusy() {
				m.todoIsSpinning = true
			}
			m.updateLayoutAndSize()
		}
		// Reload prompt history for the new session.
		m.historyReset()
		cmds = append(cmds, m.loadPromptHistory())
		m.updateLayoutAndSize()

	case memReleaseMsg:
		cmds = append(cmds, m.releaseMemory(msg))

	case nestedTranscriptsMsg:
		if cmd := m.applyNestedTranscripts(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case sessionFilesUpdatesMsg:
		cmds = append(cmds, m.startLSPs(newSessionFilePaths(m.sessionFiles, msg.sessionFiles)))
		m.sessionFiles = msg.sessionFiles

	case modeSwitchedMsg:
		m.modeSwitching = false
		cmds = append(cmds, m.applyModeSwitch(msg)...)

	case sendMessageMsg:
		cmds = append(cmds, m.sendMessage(msg.Content, msg.Attachments...))

	case userCommandsLoadedMsg:
		m.customCommands = msg.Commands
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetCustomCommands(m.paletteCustomCommands())
		}

	case mcpStateChangedMsg:
		if dia := m.dialog.Dialog(dialog.MCPTogglesID); dia != nil {
			if toggles, ok := dia.(*dialog.MCPToggles); ok {
				for name, info := range msg.states {
					toggles.SetItemStatus(name, mcpStatusText(info))
				}
			}
		}
		if channels, ok := m.dialog.Dialog(dialog.ChannelsID).(*dialog.Channels); ok {
			channels.SetStates(msg.states)
		}
		cmds = append(cmds, m.applyMCPStates(msg)...)
	case mcpStartingRetryMsg:
		// A server was still connecting when the last fetch landed; re-probe
		// so "starting..." converges without depending on state_changed
		// events (which can be missed in client/server mode).
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case skillsOverridesLoadedMsg:
		m.skillsDisabledOverrides = msg.disabled
		m.skillsEnabledOverrides = msg.enabled
		m.invalidateSkillItems()
		if dia := m.dialog.Dialog(dialog.SkillsTogglesID); dia != nil {
			if toggles, ok := dia.(*dialog.SkillToggles); ok {
				toggles.SetItems(m.skillsTogglesList())
			}
		}
	case mcpPromptsLoadedMsg:
		m.mcpPrompts = msg.Prompts
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetMCPPrompts(m.mcpPrompts)
		}

	case promptHistoryLoadedMsg:
		m.promptHistory.messages = msg.messages
		m.promptHistory.index = -1
		m.promptHistory.draft = ""

	case closeDialogMsg:
		m.dialog.CloseFrontDialog()

	case sessionsLoadedMsg:
		if open, ok := m.dialog.Dialog(dialog.SessionsID).(*dialog.Session); !ok || open != msg.picker {
			// A picker opened since the request waits for its own list.
			break
		}
		if msg.err != nil {
			m.dialog.CloseDialog(dialog.SessionsID)
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		msg.picker.Load(msg.sessions, m.currentSessionID())
	case pubsub.Event[session.Session]:
		if msg.Type == pubsub.DeletedEvent {
			if m.session != nil && m.session.ID == msg.Payload.ID {
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			break
		}
		if m.session != nil && msg.Payload.ID == m.session.ID {
			prevHasInProgress := hasInProgressTodo(m.session.Todos)
			prevPillsHeight := m.pillsAreaHeight()
			m.updateHyperCredits()
			m.session = &msg.Payload
			if !prevHasInProgress && hasInProgressTodo(m.session.Todos) {
				m.todoIsSpinning = true
			}
			// The pills panel reserves vertical space that the chat area
			// must yield. Recompute the layout whenever that footprint
			// changes (todos appearing, the list growing, etc.) so the
			// box renders on first paint rather than waiting for a toggle.
			// When the footprint is unchanged we still re-render the pill
			// content so status changes (e.g. the in-progress spinner)
			// show up.
			if m.pillsAreaHeight() != prevPillsHeight {
				m.updateLayoutAndSize()
			} else {
				m.renderPills()
			}
			m.autoExpandPillsIfReasonable()
		}
	case pubsub.Event[message.Message]:
		// Check if this is a child session message for an agent tool.
		if m.session == nil {
			break
		}
		if msg.Payload.SessionID != m.session.ID {
			// This might be a child session message from an agent tool.
			m.bufferChildSessionEvent(msg)
			if cmd := m.handleChildSessionMessage(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			break
		}
		switch msg.Type {
		case pubsub.CreatedEvent:
			cmds = append(cmds, m.appendSessionMessage(msg.Payload))
			// A new message is a run boundary — a user prompt starting
			// a turn or the agent replying/dequeueing. Drop the
			// memoized busy state and re-fetch it and the queue
			// off-thread. Per-chunk UpdatedEvents deliberately do NOT
			// trigger this: during streaming that would put workspace
			// probes on every token.
			m.invalidateBusyCaches()
			m.invalidatePromptQueue()
			if cmd := m.dispatchBusyRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		case pubsub.UpdatedEvent:
			cmds = append(cmds, m.updateSessionMessage(msg.Payload))
		case pubsub.DeletedEvent:
			m.chat.RemoveMessage(msg.Payload.ID)
			m.chat.RemoveMessage(chat.AssistantInfoID(msg.Payload.ID))
		}
		// start the spinner if there is a new message
		if hasInProgressTodo(m.session.Todos) && m.isAgentBusy() && !m.todoIsSpinning {
			m.todoIsSpinning = true
		}
		// stop the spinner if the agent is not busy anymore
		if m.todoIsSpinning && !m.isAgentBusy() {
			m.todoIsSpinning = false
		}
		// there is a number of things that could change the pills here so we want to re-render
		m.renderPills()
	case pubsub.Event[history.File]:
		cmds = append(cmds, m.handleFileEvent(msg.Payload))
	case pubsub.Event[lsp.Event]:
		// Refresh the memoized LSP state off-thread: LSPGetStates is a
		// synchronous HTTP round-trip in client/server mode and diagnostics
		// events can arrive per edited file.
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[workspace.LSPEvent]:
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[skills.Event]:
		m.skillStates = msg.Payload.States
		m.invalidateSkillItems()
	case pubsub.Event[agenttools.ToolProgress]:
		if m.session == nil {
			break
		}
		if msg.Payload.SessionID != "" && msg.Payload.SessionID != m.session.ID {
			break
		}
		if item := m.chat.MessageItem(msg.Payload.ToolCallID); item != nil && item.ID() == msg.Payload.ToolCallID {
			if live, ok := item.(chat.LiveOutputItem); ok && live.SetLiveOutput(msg.Payload.Output) {
				if m.chat.Follow() {
					m.chat.ScrollToBottom()
				}
			}
		}
	case pubsub.Event[mcp.Event]:
		switch msg.Payload.Type {
		case mcp.EventStateChanged:
			return m, tea.Batch(m.handleStateChanged()...)
		case mcp.EventPromptsListChanged:
			return m, refreshMCPCmd("prompts", m.com.Workspace.MCPRefreshPrompts, msg.Payload.Name)
		case mcp.EventToolsListChanged:
			return m, refreshMCPCmd("tools", m.com.Workspace.RefreshMCPTools, msg.Payload.Name)
		case mcp.EventResourcesListChanged:
			return m, refreshMCPCmd("resources", m.com.Workspace.MCPRefreshResources, msg.Payload.Name)
		case mcp.EventChannelMessage:
			return m, m.handleChannelMessage(msg.Payload)
		}
	case pubsub.Event[permission.PermissionRequest]:
		// The server re-sends a pending request whenever a client reports
		// its session; keep the dialog already showing it, so its scroll,
		// diff mode, and selected button survive, and don't notify again.
		if d, ok := m.dialog.Dialog(dialog.PermissionsID).(*dialog.Permissions); ok && d.RequestID() == msg.Payload.ID {
			break
		}
		if cmd := m.openPermissionsDialog(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("Permission required to execute \"%s\"", msg.Payload.ToolName),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[permission.PermissionNotification]:
		if cmd := m.handlePermissionNotification(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[pinentry.Event]:
		cmds = append(cmds, m.handlePinentryEvent(msg.Payload))
	case pubsub.Event[pinentry.PromptRequest]:
		cmds = append(cmds, m.openPinentryDialog(msg.Payload))
	case pubsub.Event[pinentry.Notification]:
		m.handlePinentryNotification(msg.Payload)
	case pubsub.Event[question.Request]:
		// CRUSH_QUESTIONS_PIPED=1: another client (an editor Crush runs in)
		// shows the questions and answers them, so this UI doesn't ask twice.
		// Skip the scroll and notification too: the server re-sends a pending
		// batch whenever a client reports its session, so both would repeat.
		if piped, _ := strconv.ParseBool(os.Getenv("CRUSH_QUESTIONS_PIPED")); piped {
			break
		}
		if !m.openBatchFormDialog(msg.Payload) {
			break // a replay of the batch the form already shows
		}
		m.chat.ScrollToBottom()
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("%d questions need your input", len(msg.Payload.Questions)),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[question.Notification]:
		m.handleQuestionNotification(msg.Payload)
	case pubsub.Event[sshaskpass.PromptRequest]:
		cmds = append(cmds, m.handleSSHPrompt(msg.Payload)...)
	case pubsub.Event[sshaskpass.Notification]:
		m.handleSSHNotification(msg.Payload)
	case pubsub.Event[terminal.Request]:
		// A request about a terminal that is already open moves its
		// keyboard between the agent and the user.
		if cmd, ok := m.updateTerminalControl(msg.Payload); ok {
			cmds = append(cmds, cmd)
			break
		}
		if m.activeTerminal != nil {
			// One terminal at a time: the session stays alive (the model
			// can still read it) but there is nothing to show.
			break
		}
		m.chat.ScrollToBottom()
		cmds = append(cmds, m.attachTerminalPanel(msg.Payload.Session, msg.Payload.Command, true, msg.Payload.AgentDriven, msg.Payload.SessionID))
		note := "The agent opened a terminal for you to act in"
		if msg.Payload.AgentDriven {
			note = "The agent is working in a terminal you can watch"
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Interactive terminal",
			Message: note,
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case terminalSessionMsg:
		if m.activeTerminal != nil {
			break
		}
		chatSessionID := ""
		if m.session != nil {
			chatSessionID = m.session.ID
		}
		cmds = append(cmds, m.attachTerminalPanel(msg.Session, msg.UserCommand, false, false, chatSessionID))
	case terminalSpawnErrorMsg:
		err := fmt.Errorf("interactive terminal: %w", msg.Err)
		if errors.Is(msg.Err, shell.ErrInteractiveActive) {
			// The running terminal may be hidden with another chat.
			err = errTerminalRunning
		}
		cmds = append(cmds, util.ReportError(err))
	case dialog.TerminalOutputMsg:
		if m.activeTerminal != nil {
			cmds = append(cmds, m.watchTerminalSession(m.activeTerminal.session))
			if cmd := m.flashTerminalBell(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case dialog.TerminalExitMsg:
		cmds = append(cmds, m.handleTerminalMsg(msg))
	case cancelTimerExpiredMsg:
		m.isCanceling = false
	case tea.TerminalVersionMsg:
		termVersion := strings.ToLower(msg.Name)
		// Only enable progress bar for the following terminals.
		if !m.sendProgressBar {
			m.sendProgressBar = xstrings.ContainsAnyOf(termVersion, "ghostty", "iterm2", "rio")
		}
		return m, nil
	case previewCheckpointMsg:
		// Hold the staged checkpoint and ask about it in the foreground. A
		// banner that expired left the decision to be remembered, and a staged
		// checkpoint rendered in the transcript looked exactly like an applied
		// one; the inline prompt waits for an answer instead.
		m.pendingPreview = &msg.preview
		cmds = append(cmds, util.ReportInfo(fmt.Sprintf(
			"Checkpoint previewed: %d messages would be replaced, %d kept verbatim.",
			msg.preview.Replaced, msg.preview.Kept,
		)))
		m.openCheckpointHandoff()
	case discardPreviewMsg:
		m.pendingPreview = nil
		// Every decision - keep, discard, whatever the path - lands here, so
		// the reload does too: the feed then reflects the session as it is,
		// not as it was while a staged checkpoint was still a row. Skipping
		// this left the viewport scrolled past content that had just been
		// deleted, which read as an empty page.
		if m.session != nil {
			cmds = append(cmds, m.loadSession(m.session.ID))
		}
	case tea.WindowSizeMsg:
		// Everything moves, so the pointer's cell no longer shows what it
		// lit: put that out until the pointer moves again.
		m.putOutHover()
		m.width, m.height = msg.Width, msg.Height
		// Suppress the chat's full-height scan during the resize so a drag
		// only reflows visible items; it settles (and recomputes) shortly
		// after the last resize event.
		if m.state == uiChat {
			cmds = append(cmds, m.chat.BeginResize())
		}
		m.updateLayoutAndSize()
		if m.state == uiChat && m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case tea.KeyboardEnhancementsMsg:
		m.keyenh = msg
		if menu, ok := m.dialog.Dialog(dialog.ModeMenuID).(*dialog.ModeMenu); ok {
			menu.SetKeyPositions(msg.SupportsKeyDisambiguation())
		}
		if msg.SupportsKeyDisambiguation() {
			m.keyMap.Models.SetHelp("ctrl+m", "models")
			m.keyMap.Editor.Newline.SetHelp("shift+enter", "newline")
		}
	case copyChatHighlightMsg:
		cmds = append(cmds, m.copyChatHighlight())
	case DelayedClickMsg:
		// Handle delayed single-click action (e.g., expansion) and run
		// any command the click produced (e.g. opening a hyperlink).
		if _, cmd := m.chat.HandleDelayedClick(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tea.MouseClickMsg:
		// Pass mouse events to the docked terminal when they land in its
		// panel, focusing it so typing follows the click; events outside
		// fall through to the view behind it.
		if m.terminalTakesMouse(image.Pt(msg.X, msg.Y), true) {
			if cmd := m.handleTerminalMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}
		// The completions popup takes the clicks on it: the left button
		// picks the item under it, as enter does, once released over it,
		// or grabs its scrollbar.
		if rect, ok := m.completionsRect(); ok && image.Pt(msg.X, msg.Y).In(rect) {
			if msg.Button == tea.MouseLeft {
				m.completions.Press(msg.X-rect.Min.X, msg.Y-rect.Min.Y)
			}
			return m, tea.Batch(cmds...)
		}
		// Clicks in the textarea move the cursor, which re-checks its @word.
		if m.completionsOpen && !image.Pt(msg.X, msg.Y).In(m.textareaArea()) {
			m.closeCompletions()
		}

		// The header hint opens and closes the details panel, which stands
		// over the chat, once released: a press on it goes no further, and
		// one anywhere else closes it and stops there, as one closing a
		// dialog does.
		if msg.Button == tea.MouseLeft && m.detailsHintAt(msg.X, msg.Y) {
			m.chromePress.Press(m.chromeButtonAt(msg.X, msg.Y))
			return m, tea.Batch(cmds...)
		}
		if m.detailsPanelAt(msg.X, msg.Y) {
			return m, tea.Batch(cmds...)
		}
		if m.state == uiChat && m.isCompact && m.detailsOpen {
			m.lastActivation = activatedBy(msg)
			m.coveredPress = msg.Button
			m.detailsOpen = false
			m.updateLayoutAndSize()
			return m, tea.Batch(cmds...)
		}

		// The mode badge opens the mode menu. The press is kept so that
		// dragging onto a mode and releasing picks it.
		if msg.Button == tea.MouseLeft && m.status.ModeBadgeContains(msg.X, msg.Y) {
			m.openModeMenu(true)
			return m, tea.Batch(cmds...)
		}
		// A pill acts once released.
		if msg.Button == tea.MouseLeft && m.pillAt(msg.X, msg.Y) != pillNone {
			m.chromePress.Press(m.chromeButtonAt(msg.X, msg.Y))
			return m, tea.Batch(cmds...)
		}

		// Route clicks to inline editors that support mouse interaction.
		// Only the left button selects text or grabs a scrollbar.
		if m.activeInline != nil {
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok &&
				msg.Button == tea.MouseLeft && selectable.HandleMouseDown(msg.X, msg.Y) {
				return m, tea.Batch(cmds...)
			}
			if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
				if pressed := clickable.HandleMouseClick(msg.X, msg.Y); pressed != dialog.PressMissed {
					// A press that only arms a button activates nothing
					// yet, so a quick press after sliding off still acts.
					if pressed == dialog.PressActed {
						m.lastActivation = activatedBy(msg)
					}
					if cmd := m.handleClickFocus(msg); cmd != nil {
						cmds = append(cmds, cmd)
					}
					return m, tea.Batch(cmds...)
				}
			}
		}

		// A queued message's cancel button takes it out of the queue. Focus
		// stays where it was, so the editor keeps what is being typed.
		if item := m.queuedCancelAt(msg.X, msg.Y); item != nil {
			if cmd := m.cancelQueued(item); cmd != nil {
				cmds = append(cmds, cmd)
			}
			m.lastActivation = activatedBy(msg)
			break
		}

		if cmd := m.handleClickFocus(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

		// Check if the click landed on an attachment's chip, which acts
		// once released. The attachment chips are rendered on the first
		// row of the editor layout area, above the textarea.
		if m.activeInline == nil && len(m.attachments.List()) > 0 && msg.Y == m.layout.editor.Min.Y &&
			msg.Button == tea.MouseLeft && m.attachments.Press(msg.X-m.layout.editor.Min.X) {
			return m, tea.Batch(cmds...)
		}
		if m.attachments.Focused() {
			m.attachments.Blur()
			cmds = append(cmds, m.syncAttachmentsFocus(true))
		}

		// Forward clicks within the textarea region to the textarea so it
		// can position the cursor and start a selection.
		if m.activeInline == nil {
			if handled, cmd := m.forwardMouseToTextarea(msg); handled {
				cmds = append(cmds, cmd)
				return m, tea.Batch(cmds...)
			}
		}

		switch m.state {
		case uiInitialize:
			// The prompt's buttons act on the release.
			m.onboarding.pressed.Press(m.initButtonAt(msg.X, msg.Y))
		case uiChat:
			left := msg.Button == tea.MouseLeft
			if left && m.pressSidebarScrollbar(msg.X, msg.Y) {
				break
			}
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			// The scrollbar's grip reaches into the blank column right of
			// the chat.
			if left && m.chat.PressScrollbar(x, y) {
				break
			}
			if image.Pt(msg.X, msg.Y).In(m.layout.main) {
				if handled, cmd := m.chat.HandleMouseDown(x, y); handled {
					m.lastClickTime = time.Now()
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
		}

	case tea.MouseMotionMsg:
		// A drag of a scrollbar scrolls its view wherever the pointer goes.
		if msg.Button != tea.MouseNone && m.chat.DragScrollbar(msg.Y-m.layout.main.Min.Y) {
			m.markScrollOnly()
			break
		}
		if msg.Button != tea.MouseNone && m.dragSidebarScrollbar(msg.Y) {
			break
		}
		if msg.Button != tea.MouseNone && m.dragCompletionsScrollbar(msg.Y) {
			// A press held on an item, unlike a dragged thumb, puts out
			// what the pointer lit, as any held button does.
			if m.completions.PressingItem() {
				m.putOutHover()
				if m.pointPresses(msg.X, msg.Y) {
					m.invalidateFrames()
				}
			}
			break
		}
		// Moving with no button down lights what is under the pointer; over
		// nothing that reacts to it, the frame stays as it was. Over the
		// docked terminal, the program in it hears of it if it asked to.
		if msg.Button == tea.MouseNone && !m.textareaMouseSelecting && !m.chat.mouseDown {
			if m.terminalTakesMouse(image.Pt(msg.X, msg.Y), false) {
				changed, _ := m.hover(-1, -1)
				m.pointerStill = !changed
				return m, tea.Batch(append(cmds, m.handleTerminalMsg(msg))...)
			}
			changed, chatOnly := m.hover(msg.X, msg.Y)
			if m.activeInline == nil {
				// The chat's frames are memoized by what it lights. Frames
				// of the pointer passing over messages are not stored, so
				// they never push out those of scrolling.
				if chatOnly {
					m.markScrollOnly()
					m.frameSkipPut = true
				}
				m.pointerStill = !changed
				break
			}
		}
		// Pass mouse events to the docked terminal when they land in its
		// panel; everything else goes to the view behind it.
		if m.terminalTakesMouse(image.Pt(msg.X, msg.Y), false) {
			return m, tea.Batch(append(cmds, m.handleTerminalMsg(msg))...)
		}

		// Track hover position for inline editors.
		if m.activeInline != nil {
			// Only a held button drags; moving without one goes on to the
			// hover, which ends a drag whose release was lost.
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok &&
				msg.Button != tea.MouseNone && selectable.HandleMouseDrag(msg.X, msg.Y) {
				return m, tea.Batch(cmds...)
			}
			// The details panel covers what is beneath it.
			x, y := msg.X, msg.Y
			if m.detailsPanelAt(x, y) {
				x, y = -1, -1
			}
			if msg.Button == tea.MouseNone && (m.hoverX != x || m.hoverY != y) {
				m.hoverX = x
				m.hoverY = y
				if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
					clickable.SetHover(x, y)
				}
			}
		}
		// Past the scrollbars, which keep the pointer while they drag, a
		// held button puts out what the pointer lit, and shows whether
		// letting go there acts.
		if msg.Button != tea.MouseNone {
			m.putOutHover()
			if m.pointPresses(msg.X, msg.Y) {
				m.invalidateFrames()
			}
		}

		// While a mouse selection is in progress in the textarea, forward
		// motion events to it and skip chat drag handling.
		if m.activeInline == nil && m.textareaMouseSelecting {
			if handled, cmd := m.forwardMouseToTextarea(msg); handled {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}

		switch m.state {
		case uiChat:
			// Edge-scroll only while dragging a selection begun on the
			// chat, never on hover or on a press held on a control, and
			// not when an inline editor is active, to prevent accidental
			// scrolling while hovering over question forms or other
			// inline components.
			if msg.Button != tea.MouseNone && m.chat.mouseDown && (m.activeInline == nil || m.focus != uiFocusEditor) {
				if msg.Y <= 0 {
					m.chat.ScrollBy(-1)
					if !m.chat.SelectedItemInView() {
						m.chat.SelectPrev()
						m.chat.ScrollToSelected()
					}
				} else if msg.Y >= m.chat.Height()-1 {
					m.chat.ScrollBy(1)
					if !m.chat.SelectedItemInView() {
						m.chat.SelectNext()
						m.chat.ScrollToSelected()
					}
				}
			}

			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			m.chat.HandleMouseDrag(x, y)
		}

	case tea.MouseReleaseMsg:
		if m.chat.ReleaseScrollbar(msg.Button, msg.X-m.layout.main.Min.X, msg.Y-m.layout.main.Min.Y) ||
			m.releaseSidebarScrollbar(msg.Button, msg.X, msg.Y) {
			break
		}
		if picked, held := m.releaseCompletions(msg.Button, msg.X, msg.Y); held {
			if picked != nil {
				m.lastActivation = activatedBy(msg)
				cmds = append(cmds, m.completionsDone(picked))
			}
			break
		}
		// Pass mouse events to the docked terminal when they land in its
		// panel; everything else goes to the view behind it.
		if m.terminalTakesMouse(image.Pt(msg.X, msg.Y), false) {
			return m, tea.Batch(append(cmds, m.handleTerminalMsg(msg))...)
		}

		// Only the left button presses what is beneath, so the release of
		// another ends no selection; older mouse encodings name no button
		// on any release.
		if msg.Button != tea.MouseLeft && msg.Button != tea.MouseNone {
			break
		}

		if m.activeInline != nil {
			if selectable, ok := m.activeInline.(dialog.MouseSelectableEditor); ok {
				if handled, cmd := selectable.HandleMouseRelease(msg.X, msg.Y); handled {
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
					return m, tea.Batch(cmds...)
				}
			}
			// Only a left press is held on a button, and older mouse
			// encodings name no button on any release.
			left := msg.Button == tea.MouseLeft || msg.Button == tea.MouseNone
			if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok && left {
				if done, handled := clickable.HandleButtonRelease(msg.X, msg.Y); handled {
					m.lastActivation = activatedBy(msg)
					if done {
						cmds = append(cmds, m.closeDoneInline())
					}
					return m, tea.Batch(cmds...)
				}
			}
		}

		switch b := m.chromePress.Release(msg.Button, m.chromeButtonAt(msg.X, msg.Y)); {
		case b == chromeDetailsHint:
			m.lastActivation = activatedBy(msg)
			m.detailsOpen = !m.detailsOpen
			m.updateLayoutAndSize()
			return m, tea.Batch(cmds...)
		case b > chromeDetailsHint:
			m.lastActivation = activatedBy(msg)
			m.clickPill(pillTarget(b - chromeDetailsHint))
			return m, tea.Batch(cmds...)
		}
		if m.activeInline == nil && len(m.attachments.List()) > 0 {
			wasFocused := m.attachments.Focused()
			var cmd tea.Cmd
			if m.changeAttachments(func() (acted bool) {
				acted, cmd = m.attachments.Release(msg.Button, msg.X-m.layout.editor.Min.X, msg.Y == m.layout.editor.Min.Y)
				return acted
			}) {
				m.lastActivation = activatedBy(msg)
				cmds = append(cmds, cmd, m.syncAttachmentsFocus(wasFocused))
				return m, tea.Batch(cmds...)
			}
		}

		// End any in-progress textarea mouse selection.
		if m.activeInline == nil && m.textareaMouseSelecting {
			m.textareaMouseSelecting = false
			if handled, cmd := m.forwardMouseToTextarea(msg); handled {
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}

		switch m.state {
		case uiInitialize:
			switch m.onboarding.pressed.Release(msg.Button, m.initButtonAt(msg.X, msg.Y)) {
			case 0:
				m.lastActivation = activatedBy(msg)
				cmds = append(cmds, m.initializeProject())
			case 1:
				m.lastActivation = activatedBy(msg)
				cmds = append(cmds, m.skipInitializeProject())
			}
		case uiChat:
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			if m.chat.HandleMouseUp(x, y) && m.chat.HasHighlight() {
				cmds = append(cmds, tea.Tick(doubleClickThreshold, func(t time.Time) tea.Msg {
					if time.Since(m.lastClickTime) >= doubleClickThreshold {
						return copyChatHighlightMsg{}
					}
					return nil
				}))
			}
		}
	case common.CoalescedWheelMsg:
		// Route wheel events to active inline editor only when the
		// mouse is over the editor area, so scrolling over the chat
		// still scrolls the chat. The details panel covers the editor's
		// top in a short window.
		if m.activeInline != nil && image.Pt(msg.Mouse.X, msg.Mouse.Y).In(m.layout.editor) &&
			!m.detailsPanelAt(msg.Mouse.X, msg.Mouse.Y) {
			if we, ok := m.activeInline.(common.WheelScrollable); ok {
				we.HandleWheel(msg)
				return m, tea.Batch(cmds...)
			}
		}

		// Pass wheel events to the docked terminal when they land in its
		// panel so full-screen programs scroll; elsewhere they scroll the
		// chat behind it.
		if m.terminalTakesMouse(image.Pt(msg.Mouse.X, msg.Mouse.Y), false) {
			return m, tea.Batch(append(cmds, m.handleTerminalMsg(msg))...)
		}

		if rect, ok := m.completionsRect(); ok && image.Pt(msg.Mouse.X, msg.Mouse.Y).In(rect) {
			m.completions.Scroll(m.scaledWheelLines(msg.DeltaY))
			return m, tea.Batch(cmds...)
		}

		// Otherwise handle mouse wheel for chat. The coalesced delta is
		// scaled by the configured scroll speed before being used as the line
		// count. Terminals like Ghostty send DeltaY=3 per physical wheel tick
		// (matching their native scrollback), while others send DeltaY=1.
		switch m.state {
		case uiChat:
			// The wheel scrolls what is under the pointer: the sidebar or
			// the prompt when they overflow, the chat otherwise.
			pt := image.Pt(msg.Mouse.X, msg.Mouse.Y)
			lines := m.scaledWheelLines(msg.DeltaY)
			if m.detailsPanelAt(pt.X, pt.Y) {
				break
			}
			if m.sidebarScrollable && pt.In(m.layout.sidebar) {
				if lines != 0 {
					m.sidebarOffset = max(0, min(m.sidebarOffset+lines, m.sidebarMaxOffsetVal))
					m.showSidebarScrollbar()
				}
				break
			}
			if m.activeInline == nil && pt.In(m.layout.editor) && m.scrollTextarea(lines) {
				break
			}
			if msg.DeltaX != 0 {
				m.chat.ScrollSelectedShellHorizontal(int(msg.DeltaX))
			}
			if lines == 0 {
				break
			}
			// An expanded summary under the pointer scrolls its own box
			// until it reaches an end.
			if m.chat.ScrollSummaryAt(msg.Mouse.X-m.layout.main.Min.X, msg.Mouse.Y-m.layout.main.Min.Y, lines) {
				break
			}
			m.markScrollOnly()
			m.applyChatScroll(lines)
		}
	case frameGCMsg:
		m.handleFrameGC()
	case animTickMsg:
		m.handleAnimTick(msg)
	case scrollbarHideMsg:
		if m.state == uiChat {
			m.chat.HideScrollbar(msg.seq)
		}
	case chatWarmMsg:
		// A resize has settled or a session loaded; warm the message cache
		// one batch at a time so the scrollbar recompute never blocks the
		// UI thread. This runs in any state: a step dropped while the chat
		// is hidden would leave the scrollbar suppressed for good.
		switch cmd, done := m.chat.WarmStep(msg.seq); {
		case done:
			// Heights are cached now, so the final layout pass (scrollbar
			// reservation) is cheap.
			m.updateLayoutAndSize()
		default:
			// Nothing on screen changed, so the frame need not be redrawn.
			// cmd takes the next step; a superseded warm has none.
			cmds = append(cmds, cmd)
			m.markScrollOnly()
		}
	case sidebarScrollbarHideMsg:
		if msg.seq == m.sidebarScrollbarSeq && m.focus != uiFocusSidebar && !m.sidebarBar.Hovered() && !m.sidebarScrollbarNear {
			m.sidebarScrollbarVisible = false
		}
	case spinner.TickMsg:
		if m.dialog.HasDialogs() {
			// route to dialog
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

	case tea.KeyPressMsg:
		if cmd := m.handleKeyPressMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tea.PasteMsg:
		if m.activeInline != nil && m.focus == uiFocusEditor {
			if p, ok := m.activeInline.(dialog.PasteableEditor); ok {
				if cmd := p.HandlePaste(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return m, tea.Batch(cmds...)
			}
		}
		if cmd := m.handlePasteMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case openEditorMsg:
		prevHeight := m.prompt.Height()
		m.prompt.SetValue(msg.Text)
		m.prompt.MoveToEnd()
		m.syncBangModeFromTextarea()
		cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
	case shellStreamMsg:
		if item := m.chat.MessageItem(msg.PendingID); item != nil {
			if shellItem, ok := item.(*chat.ShellItem); ok {
				shellItem.AppendOutput(msg.Chunk)
				m.chat.ScrollToBottom()
			}
		}
		// Continue draining the stream channel.
		if msg.streamCh != nil {
			ch := msg.streamCh
			pid := msg.PendingID
			cmds = append(cmds, func() tea.Msg {
				chunk, ok := <-ch
				if !ok {
					return nil
				}
				return shellStreamMsg{PendingID: pid, Chunk: chunk, streamCh: ch}
			})
		}
	case shellResultMsg:
		// Clear the bang cancel func — command is done.
		if m.bangCancel != nil {
			m.bangCancel()
			m.bangCancel = nil
		}
		// Complete the pending shell item if it exists, otherwise create a new one.
		completed := false
		if msg.PendingID != "" {
			if item := m.chat.MessageItem(msg.PendingID); item != nil {
				if shellItem, ok := item.(*chat.ShellItem); ok {
					shellItem.Complete(msg.Output, msg.ExitCode)
					m.chat.ScrollToBottom()
					completed = true
				}
			}
		}
		if !completed {
			item := chat.NewShellItem(m.com.Styles, msg.Command, msg.Output, msg.ExitCode)
			m.chat.AppendMessages(item)
			m.chat.ScrollToBottom()
		}
		cmds = append(cmds, m.loadPromptHistory())
	case hyperRefreshDoneMsg:
		if cmd := m.handleSelectModel(msg.action); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case creditsUpdatedMsg:
		m.updateHyperCredits()
	case hyperCreditsPollMsg:
		// While a session runs every response refreshes the balance, so
		// the poll only has to cover idle time. Re-arm it either way: the
		// next poll may well land after the agent went idle again.
		if m.com.IsHyper() && !m.isAgentBusy() {
			cmds = append(cmds, m.fetchHyperCredits())
		}
		cmds = append(cmds, m.hyperCreditsTicker())
	case usageUpdatedMsg:
		m.usageMeters = msg.meters
		m.usageProvider = msg.provider
	case usagePollMsg:
		// Quota moves as the plan is spent, which is during a session, so
		// this is not skipped while the agent is busy: one small read per
		// minute keeps the figures honest instead of stale until idle.
		cmds = append(cmds, m.fetchUsage())
		cmds = append(cmds, m.usageTicker())
	case gitBranchUpdatedMsg:
		m.gitBranch = msg.branch
	case nerdFontsMsg:
		m.nerdFonts = bool(msg)
	case chat.ImageDecodedMsg:
		if item, ok := m.chat.MessageItem(msg.ID).(chat.ImageShower); ok {
			item.SetImage(msg.Data, msg.Img)
		}
	case attachments.PreviewMsg:
		// The dialog takes the pointer, so nothing under it stays hovered.
		m.attachments.SetHover(0, false)
		if !msg.Attachment.IsImage() || !m.imagesEnabled {
			m.dialog.OpenDialog(dialog.NewAttachmentPreview(m.com, msg.Attachment, nil))
			break
		}
		// Decoding a big picture takes a moment, so it happens off the
		// update loop and the preview opens once it is done.
		att := msg.Attachment
		cmds = append(cmds, func() tea.Msg {
			return attachmentImageMsg{att: att, img: fimage.Preview(att.Content)}
		})
	case attachmentImageMsg:
		if !m.dialog.ContainsDialog(dialog.AttachmentPreviewID) {
			m.dialog.OpenDialog(dialog.NewAttachmentPreview(m.com, msg.att, msg.img))
		}
	case tea.ImageSupportMsg:
		// Picture boxes were measured with a guessed cell size; measure
		// them again with the terminal's.
		if fimage.SetImageSupport(msg) {
			m.chat.Restyle()
			m.invalidateFrames()
		}
	case gitBranchPollMsg:
		if cmd := m.handleGitBranchPoll(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pluginTickMsg:
		if cmd := m.handlePluginTick(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pluginJobDoneMsg:
		if cmd := m.handlePluginJobDone(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case util.InfoMsg:
		if msg.Type == util.InfoTypeError {
			slog.Error("Error reported", "error", msg.Msg)
		}
		cmds = append(cmds, m.status.Show(msg))
	case app.UpdateAvailableMsg:
		text := fmt.Sprintf("Crush update available: v%s → v%s.", msg.CurrentVersion, msg.LatestVersion)
		if msg.IsDevelopment {
			text = fmt.Sprintf("This is a development version of Crush. The latest version is v%s.", msg.LatestVersion)
		}
		cmds = append(cmds, m.status.Show(util.InfoMsg{
			Type: util.InfoTypeUpdate,
			Msg:  text,
			TTL:  10 * time.Second,
		}))
	case app.CatalogsRefreshedMsg:
		if models, ok := m.dialog.Dialog(dialog.ModelsID).(*dialog.Models); ok {
			if err := models.ReloadProviders(); err != nil {
				slog.Warn("Failed to show the refreshed models", "error", err)
			}
		}
	case workspace.ConnectionEvent:
		cmds = append(cmds, m.handleConnectionEvent(msg)...)
	case workspace.HostThemeEvent:
		if cmd := m.handleHostThemeEvent(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case hostThemeStylesMsg:
		if cmd := m.handleHostThemeStyles(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case transparencyToggledMsg:
		// The user's choice wins over a host theme's override.
		m.isTransparent = msg.transparent
		m.hostTheme.transparent = false
		status := "disabled"
		if msg.transparent {
			status = "enabled"
		}
		cmds = append(cmds, util.ReportInfo("Transparent background "+status))
	case util.ClearStatusMsg:
		m.status.ClearInfoMsg(msg.Seq)
	case ClassifierTick:
		if cmd := m.status.Tick(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case completions.CompletionItemsLoadedMsg:
		if m.completionsOpen {
			m.completions.SetItems(msg.Files, msg.Resources)
		}
	case uv.KittyGraphicsEvent:
		if !bytes.HasPrefix(msg.Payload, []byte("OK")) {
			slog.Warn("Unexpected Kitty graphics response",
				"response", string(msg.Payload),
				"options", msg.Options)
		}
	case dialog.ActionMCPAuthStarted:
		cmds = append(cmds, m.authenticateMCP(msg.Ctx, msg.Name))
	case dialog.ActionMCPAuthComplete, dialog.ActionMCPAuthErrored:
		// The OAuth flow finished server-side: refresh the memoized states
		// so the sidebar reflects the outcome even when the state_changed
		// event was missed.
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	default:
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	// This logic gets triggered on any message type, but should it?
	prevPlaceholder := m.prompt.Placeholder()
	switch m.focus {
	case uiFocusMain:
	case uiFocusEditor:
		// Textarea placeholder logic
		if m.bangMode && m.privateBang {
			m.prompt.SetPlaceholder("Run in a private terminal the agent can't see")
		} else if m.bangMode {
			m.prompt.SetPlaceholder("Run a shell command")
		} else if m.compactionVisible() {
			m.prompt.SetPlaceholder("Hang on...")
		} else if m.isAgentBusy() {
			m.prompt.SetPlaceholder(m.workingPlaceholder)
		} else if m.mode == uiInputModePlan {
			m.prompt.SetPlaceholder("Let's plan")
		} else {
			m.prompt.SetPlaceholder(m.readyPlaceholder)
		}
		if m.summarizingNote == "" && !m.bangMode && m.mode != uiInputModePlan {
			switch m.permModeCached() {
			case permission.PermissionModeYolo:
				m.prompt.SetPlaceholder("Go crazy")
			case permission.PermissionModeSysadmin:
				m.prompt.SetPlaceholder("Sysadmin mode!")
			}
		}
	}
	if m.prompt.Placeholder() != prevPlaceholder {
		m.invalidateFrames()
	}

	// Any path above may have changed the prompt queue or rebuilt the
	// transcript under it.
	m.syncQueuedItems()

	// TTL backstop: schedule an off-thread re-probe for any memoized
	// workspace state that has gone stale. Never does IO on this
	// goroutine.
	cmds = append(cmds, m.staleWorkspaceRefreshCmds()...)

	// Keys reached the attachments above; only new attachments are left.
	if att, isAttachment := msg.(message.Attachment); isAttachment {
		if m.attachmentsLimitReached() {
			max := m.currentModelMaxAttachments()
			cmds = append(cmds, util.ReportWarn(fmt.Sprintf("Maximum attachment reached for this session (%d)", max)))
		} else if m.changeAttachments(func() bool { return m.attachments.Update(att) }) {
			m.invalidateFrames()
		}
	}
	// Any update may have put a spinner on screen (new message, tool update,
	// scroll, session load); make sure the clock is running. This is the
	// sole place the clock is armed so a tick never sits inside a caller's
	// tea.Sequence.
	m.subAgentsRunning = m.runningSubAgents()
	if m.state == uiChat {
		if m.dialog.HasDialogs() {
			m.releasePointerBeneathDialog()
		}
		// Any update may also have moved the turn's tail, which decides
		// where the turn time shows.
		m.syncPendingItem()
		if cmd := m.ensureAnimating(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Same for the scrollbars' auto-hide: a scroll may be applied from
		// anywhere, so the deadline is armed here instead of being handed
		// back to each call site to forward.
		if cmd := m.chat.EnsureScrollbarHide(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.ensureSidebarScrollbarHide(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// Plugin widgets animate and plugin jobs run on the landing screen as
	// well as in chat, so their timer is armed outside the block above.
	if cmd := m.ensurePluginTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.endFrameUpdate(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

// ensureAnimating arms the shared clock while a visible transcript item is
// spinning, a subagent is running or the todo pill is spinning. The latter
// two spinners live in the chrome.
func (m *UI) ensureAnimating() tea.Cmd {
	return m.animClock.ensure(func() bool {
		return m.subAgentsRunning > 0 || m.chat.hasVisibleAnimation() || m.todoSpinnerVisible()
	})
}

// handleAnimTick advances every visible spinner by one frame. A tick that
// changed nothing visible is scroll-only so the frame cache survives; one
// that did keeps the view pinned to the bottom while following, since
// animated items can change height. The Update tail re-arms the clock.
func (m *UI) handleAnimTick(msg animTickMsg) {
	if !m.animClock.accept(msg) || m.state != uiChat {
		m.markScrollOnly()
		return
	}
	todoMoved := m.todoSpinnerVisible() && spinnerFrameIndex(m.animClock.clock()) != m.lastTodoSpinnerFrame
	if !m.chat.advanceVisible() && m.subAgentsRunning == 0 && !todoMoved {
		// Nothing moved on screen, so the frame can be reused. It cannot be
		// when the header or the todo pill is spinning: those spinners are
		// outside the list and reusing the frame would freeze them.
		m.markScrollOnly()
		return
	}
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

// setSessionMessages sets the messages for the current session in the chat,
// treating every dispatch as finished.
func (m *UI) setSessionMessages(msgs []message.Message) tea.Cmd {
	return m.setSessionMessagesWithBusy(msgs, nil)
}

// setSessionMessagesWithBusy sets the messages for the current session in
// the chat. dispatchBusy is what the session load probed off the event loop
// for the open dispatches (see probeOpenDispatches), so nothing here queries
// the workspace. The nested tools of agent tool calls are attached later,
// by applyNestedTranscripts.
func (m *UI) setSessionMessagesWithBusy(msgs []message.Message, dispatchBusy map[string]bool) tea.Cmd {
	var cmds []tea.Cmd
	// Build tool result map to link tool calls with their results
	msgPtrs := make([]*message.Message, len(msgs))
	for i := range msgs {
		msgPtrs[i] = &msgs[i]
	}
	toolResultMap := chat.BuildToolResultMap(msgPtrs)
	if len(msgPtrs) > 0 {
		m.lastUserMessageTime = msgPtrs[0].CreatedAt
	}

	// Add messages to chat with linked tool results
	items := make([]chat.MessageItem, 0, len(msgs)*2)
	for _, msg := range msgPtrs {
		switch msg.Role {
		case message.User:
			m.lastUserMessageTime = msg.CreatedAt
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
		case message.Assistant:
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
			if chat.ShouldShowAssistantInfo(msg) {
				infoItem := chat.NewAssistantInfoItem(m.com.Styles, msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
				items = append(items, infoItem)
			}
		default:
			items = append(items, chat.ExtractMessageItems(m.com.Styles, msg, toolResultMap, m.com.Workspace.WorkingDir())...)
		}
	}

	m.setMessagePlanFlags(items)
	replayDispatchReports(items, msgPtrs, func(messageID, toolCallID string) bool {
		return dispatchBusy[m.com.Workspace.CreateAgentToolSessionID(messageID, toolCallID)]
	})

	// If the user switches between sessions while the agent is working we
	// want to make sure the animations are shown. Gate on the agent actually
	// being busy: a session that was killed mid-generation can persist an
	// assistant message with no Finish part, which still reports Spinning()
	// even though nothing is running. Allowing the clock for it here would
	// leave a ghost "working" spinner (and a second one alongside any tool
	// spinner) after the session is reloaded. Messages arriving for the
	// session re-enable the clock.
	m.animClock.frozen = !m.isAgentBusy()

	if cmd := m.chat.SetMessages(items...); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// SetMessages rebuilds the items from stored messages, which cannot
	// include the placeholder. Put it back when this session is still
	// waiting on one, so switching away and back does not lose the
	// spinner for the rest of the turn.
	if m.syncPendingItem() {
		m.animClock.frozen = false
	}
	m.chat.SelectLast()
	return tea.Sequence(cmds...)
}

// replayDispatchReports settles dispatch items whose subagent is no longer
// working.
//
// A dispatched subagent outlives its own tool result, so the report landing
// later is the only sign it finished. On a live run that report arrives as
// an event, but a session read back from storage has to recover it from the
// transcript: without this every subagent that finished long ago would look
// like it is still working, in the transcript, the sidebar, the header count
// and the warning shown when quitting.
//
// Only the latest dispatch under a label can still be working, and only if
// it has not reported since. Even then it may have been cut off when Crush
// last exited, so busy asks the backend whether its session is live.
func replayDispatchReports(items []chat.MessageItem, msgs []*message.Message, busy func(messageID, toolCallID string) bool) {
	latest := agent.LatestDispatches(msgs)
	forEachToolItem(items, func(item chat.ToolMessageItem) {
		dispatch, ok := item.(*chat.AgentToolMessageItem)
		if !ok || dispatch.DispatchLabel() == "" {
			return
		}
		state, ok := latest[dispatch.DispatchLabel()]
		callID := dispatch.ToolCall().ID
		if ok && state.CallID == callID && state.Open && busy(dispatch.MessageID(), callID) {
			return
		}
		dispatch.MarkDispatchReported()
	})
}

// forEachToolItem visits every tool item in items, including those nested
// inside another tool.
func forEachToolItem(items []chat.MessageItem, visit func(chat.ToolMessageItem)) {
	for _, item := range items {
		tool, ok := item.(chat.ToolMessageItem)
		if !ok {
			continue
		}
		visit(tool)
		if container, ok := item.(chat.NestedToolContainer); ok {
			nested := make([]chat.MessageItem, 0, len(container.NestedTools()))
			for _, n := range container.NestedTools() {
				nested = append(nested, n)
			}
			forEachToolItem(nested, visit)
		}
	}
}

// handleConnectionEvent reports the health of the client-server link and,
// once it recovers, reloads the open session. A reload is always needed
// after a degraded episode: events published while the stream was down are
// gone, and if the workspace itself was re-created any run died with it.
func (m *UI) handleConnectionEvent(msg workspace.ConnectionEvent) []tea.Cmd {
	info := util.InfoMsg{
		Type: util.InfoTypeWarn,
		Msg:  "Lost connection to the Crush server — reconnecting…",
		TTL:  30 * time.Second,
	}
	switch msg.State {
	case workspace.ConnectionDegraded:
		slog.Warn("Server connection degraded", "error", msg.Err, "stuck", msg.Stuck)
		if msg.Stuck {
			info.Type = util.InfoTypeError
			info.Msg = "Can't restore the connection to the Crush server. Restart Crush to recover."
			info.TTL = time.Minute
		}
	case workspace.ConnectionRecovered:
		info = util.InfoMsg{
			Type: util.InfoTypeSuccess,
			Msg:  "Reconnected to the Crush server.",
			TTL:  DefaultStatusTTL,
		}
	}
	cmds := []tea.Cmd{m.status.Show(info)}
	if msg.State == workspace.ConnectionRecovered {
		// Events published while detached are gone: re-probe busy/permission state, MCP states and the session.
		m.invalidateBusyCaches()
		if cmd := m.requestMCPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if m.session != nil {
			cmds = append(cmds, m.loadSession(m.session.ID))
		}
	}
	return cmds
}

// loadNestedToolCalls recursively attaches nested tool calls to
// agent/agentic_fetch tools, building them from the nested transcripts the
// session load read off the event loop (see loadNestedTranscripts). A tool
// with no transcript keeps the nested tools it has.
//
// A dispatch nested inside another agent is never the latest dispatch of
// the session, so like replayDispatchReports it is settled here.
func (m *UI) loadNestedToolCalls(items []chat.MessageItem, transcripts map[string][]message.Message) {
	for _, item := range items {
		nestedContainer, ok := item.(chat.NestedToolContainer)
		if !ok {
			continue
		}
		toolItem, ok := item.(chat.ToolMessageItem)
		if !ok {
			continue
		}

		tc := toolItem.ToolCall()
		messageID := toolItem.MessageID()

		// Get the agent tool session ID.
		agentSessionID := m.com.Workspace.CreateAgentToolSessionID(messageID, tc.ID)

		nestedMsgs := transcripts[agentSessionID]
		if len(nestedMsgs) == 0 {
			continue
		}

		// Build tool result map for nested messages.
		nestedMsgPtrs := make([]*message.Message, len(nestedMsgs))
		for i := range nestedMsgs {
			nestedMsgPtrs[i] = &nestedMsgs[i]
		}
		nestedToolResultMap := chat.BuildToolResultMap(nestedMsgPtrs)

		// Extract nested tool items.
		var nestedTools []chat.ToolMessageItem
		for _, nestedMsg := range nestedMsgPtrs {
			nestedItems := chat.ExtractMessageItems(m.com.Styles, nestedMsg, nestedToolResultMap, m.com.Workspace.WorkingDir())
			for _, nestedItem := range nestedItems {
				if nestedToolItem, ok := nestedItem.(chat.ToolMessageItem); ok {
					// Mark nested tools as simple (compact) rendering.
					if simplifiable, ok := nestedToolItem.(chat.Compactable); ok {
						simplifiable.SetCompact(true)
					}
					if dispatch, ok := nestedToolItem.(*chat.AgentToolMessageItem); ok && dispatch.DispatchLabel() != "" {
						dispatch.MarkDispatchReported()
					}
					nestedTools = append(nestedTools, nestedToolItem)
				}
			}
		}

		// Recursively load nested tool calls for any agent tools within.
		nestedMessageItems := make([]chat.MessageItem, len(nestedTools))
		for i, nt := range nestedTools {
			nestedMessageItems[i] = nt
		}
		m.loadNestedToolCalls(nestedMessageItems, transcripts)

		// Set nested tools on the parent.
		nestedContainer.SetNestedTools(nestedTools)
	}
}

// setMessagePlanFlags marks assistant message items as plan-agent output
// while the UI is in plan mode, so their streaming content renders as the
// open plan card. Finished non-plan messages ignore the flag, so reloading
// an old session in plan mode never grows spurious cards.
func (m *UI) setMessagePlanFlags(items []chat.MessageItem) {
	if m.mode != uiInputModePlan {
		return
	}
	for _, item := range items {
		if a, ok := item.(*chat.AssistantMessageItem); ok {
			a.SetPlanAgent(true)
		}
	}
}

// appendSessionMessage appends a new message to the current session in the chat
// if the message is a tool result it will update the corresponding tool call message
func (m *UI) appendSessionMessage(msg message.Message) tea.Cmd {
	var cmds []tea.Cmd

	if msg.Role == message.Assistant && msg.Provider != "" && msg.Model != "" {
		m.lastAssistantModel = config.SelectedModel{Provider: msg.Provider, Model: msg.Model}
	}

	existing := m.chat.MessageItem(msg.ID)
	if existing != nil {
		// message already exists, skip
		return nil
	}

	switch msg.Role {
	case message.User:
		if m.takeLiveBangRun(msg) {
			return nil
		}
		// A subagent report arrives on a user-role message but is not
		// the user speaking, so it does not move the last-user mark. It
		// does end the dispatch item's spinner, since the report landing
		// is the only signal that the subagent finished.
		if msg.HasSubAgentReport() {
			for _, report := range msg.DispatchReports() {
				m.markDispatchReported(report.Label)
			}
		} else {
			m.lastUserMessageTime = msg.CreatedAt
		}
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.chat.AppendMessages(items...)
		// A subagent report leaves a scrolled-up reader where they are.
		if !msg.HasSubAgentReport() || m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case message.Assistant:
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.setMessagePlanFlags(items)
		m.chat.AppendMessages(items...)
		if m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
		if chat.ShouldShowAssistantInfo(&msg) {
			infoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.chat.AppendMessages(infoItem)
			if m.chat.Follow() {
				m.chat.ScrollToBottom()
			}
		}
	case message.Tool:
		for _, tr := range msg.ToolResults() {
			toolItem := m.chat.MessageItem(tr.ToolCallID)
			if toolItem == nil {
				// we should have an item!
				continue
			}
			if toolMsgItem, ok := toolItem.(chat.ToolMessageItem); ok {
				toolMsgItem.SetResult(&tr)
				if shower, ok := toolItem.(chat.ImageShower); ok {
					cmds = append(cmds, shower.DecodeImage())
				}
				// Reopening a finished subagent puts it back to work, so
				// its dispatch item has to start spinning again.
				if tr.Name == agent.AgentSendToolName && tr.Metadata != "" {
					var meta agent.AgentSendResponseMetadata
					if json.Unmarshal([]byte(tr.Metadata), &meta) == nil && meta.Reopened {
						m.markDispatchRunning(meta.Label)
					}
				}
				if m.chat.Follow() {
					m.chat.ScrollToBottom()
				}
			}
		}
	}
	return tea.Sequence(cmds...)
}

// takeLiveBangRun reports whether msg is the stored copy of a bang command
// this UI ran, and so already shows live, and if so stops waiting for it.
func (m *UI) takeLiveBangRun(msg message.Message) bool {
	cmds := msg.ShellCommands()
	if len(cmds) == 0 {
		return false
	}
	run := bangRun{msg.SessionID, cmds[0].Command}
	if m.liveBangRuns[run] == 0 {
		return false
	}
	m.liveBangRuns[run]--
	return true
}

// countLiveBangRun records that this UI shows command's result in sessionID
// live, so takeLiveBangRun skips its stored copy.
func (m *UI) countLiveBangRun(sessionID, command string) {
	if m.liveBangRuns == nil {
		m.liveBangRuns = make(map[bangRun]int)
	}
	m.liveBangRuns[bangRun{sessionID, command}]++
}

func (m *UI) handleClickFocus(msg tea.MouseClickMsg) (cmd tea.Cmd) {
	switch {
	case m.state != uiChat:
		return nil
	case m.focus != uiFocusSidebar && image.Pt(msg.X, msg.Y).In(m.layout.sidebar) && m.sidebarScrollable:
		m.focus = uiFocusSidebar
		m.prompt.Blur()
		m.chat.Blur()
		return nil
	case m.focus != uiFocusEditor && image.Pt(msg.X, msg.Y).In(m.layout.editor):
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusEditor)
		} else {
			m.focus = uiFocusEditor
			cmd = m.prompt.Focus()
			m.chat.Blur()
		}
		m.sidebarScrollbarVisible = false
	case m.focus != uiFocusMain && image.Pt(msg.X, msg.Y).In(m.layout.main):
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusMain)
		} else {
			m.focus = uiFocusMain
			m.prompt.Blur()
			m.chat.Focus()
		}
		m.sidebarScrollbarVisible = false
	}
	return cmd
}

// clickActivation is where and when a left click activated a control.
type clickActivation struct {
	at   time.Time
	cell image.Point
}

// activatedBy records that msg, a press or a release, activated a control.
func activatedBy(msg tea.MouseMsg) clickActivation {
	mouse := msg.Mouse()
	return clickActivation{at: time.Now(), cell: image.Pt(mouse.X, mouse.Y)}
}

// repeatedBy reports whether msg is the second press of a double click that
// began with this activation: a click on the same cell, soon after.
func (a clickActivation) repeatedBy(msg tea.MouseClickMsg) bool {
	return image.Pt(msg.X, msg.Y) == a.cell && time.Since(a.at) < doubleClickThreshold
}

// windowFocus is how clicks stand with the focus of the terminal's window.
type windowFocus uint8

const (
	// windowFocused takes clicks, as do terminals that never report focus.
	windowFocused windowFocus = iota
	// windowBlurred ignores them: the next one most likely focuses the
	// window.
	windowBlurred
	// windowRefocused still ignores them until a frame has been drawn with
	// focus, because the click that focused the window arrives right behind
	// the focus report.
	windowRefocused
)

// focusedDrawDelay is long enough for Bubble Tea, which draws up to 60
// frames a second, to have drawn a frame since the window got its focus
// back. View runs after every update, so it can't tell by itself.
const focusedDrawDelay = 2 * time.Second / 60

// focusedDrawMsg arrives once a frame has been drawn since focus report
// number report.
type focusedDrawMsg struct{ report int }

// dropPress drops a press of button that nothing is to see, and with it its
// gesture.
func (m *UI) dropPress(button tea.MouseButton) {
	m.coveredPress, m.pressDropped = button, true
}

// coveredGesture follows the gesture of a press that nothing beneath the
// dialogs saw, and reports whether msg belongs to it. A press the dialogs
// take owns its gesture even if it closed them: what they covered never
// sees its motion or release. So does a press that closes the details
// panel. Nothing at all sees the gesture of a press the UI dropped, so its
// release can't act on a button an earlier press left held. The gesture
// ends with its button's release, or with motion holding no button, which
// means the release went astray.
func (m *UI) coveredGesture(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		m.coveredPress, m.pressDropped = tea.MouseNone, false
		if m.dialog.HasDialogs() {
			m.coveredPress = msg.Button
		}
	case tea.MouseMotionMsg:
		if msg.Button == tea.MouseNone {
			m.coveredPress = tea.MouseNone
		}
		return m.coveredPress != tea.MouseNone && (m.pressDropped || !m.dialog.HasDialogs())
	case tea.MouseReleaseMsg:
		held := m.coveredPress
		// Some terminals don't say which button they released.
		if msg.Button == held || msg.Button == tea.MouseNone {
			m.coveredPress = tea.MouseNone
		}
		return held != tea.MouseNone && (m.pressDropped || !m.dialog.HasDialogs())
	}
	return false
}

// releasePointerBeneathDialog ends gestures begun beneath a dialog, and puts
// out what the pointer lit there, because the dialog now receives the
// pointer. It reports whether that changed what is drawn beneath.
func (m *UI) releasePointerBeneathDialog() bool {
	dragged := m.letGo()
	beneath, _ := m.hover(-1, -1)
	return dragged || beneath
}

// pointPresses follows the pointer moving to x, y over each press held
// beneath the dialogs, the ones letGo lets go of, and reports whether that
// changes one drawn pressed.
func (m *UI) pointPresses(x, y int) bool {
	changed := m.chromePress.Point(m.chromeButtonAt(x, y))
	changed = m.onboarding.pressed.Point(m.initButtonAt(x, y)) || changed
	if m.completionsOpen {
		changed = m.completions.Point(m.completionsPoint(x, y)) || changed
	}
	// An inline editor stands where the attachments are.
	onRow := m.activeInline == nil && y == m.layout.editor.Min.Y
	changed = m.attachments.Point(x-m.layout.editor.Min.X, onRow) || changed
	if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
		changed = clickable.PointPress(x, y) || changed
	}
	return changed
}

// letGo ends the selection drags and button presses held beneath the
// dialogs, as a release over none of them does. Their release may never
// come, as when it goes to another window or a dialog, and later motion
// must not extend a drag, nor a later release act on a press, that it
// didn't end. It reports whether it ended a drag, which changes what is
// drawn.
func (m *UI) letGo() bool {
	dragged := m.chat.mouseDown || m.textareaMouseSelecting
	if m.chat.mouseDown {
		m.chat.ClearMouse()
	}
	if m.textareaMouseSelecting {
		m.textareaMouseSelecting = false
		// Off-screen, so the release lands on none of joy's own controls.
		_, _ = m.prompt.Update(tea.MouseReleaseMsg{X: -1, Y: -1, Button: tea.MouseLeft})
	}
	m.chromePress.Release(tea.MouseLeft, -1)
	m.onboarding.pressed.Release(tea.MouseLeft, -1)
	m.releaseCompletions(tea.MouseLeft, -1, -1)
	m.attachments.Release(tea.MouseLeft, 0, false)
	if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
		clickable.HandleButtonRelease(-1, -1)
	}
	return dragged
}

// hover lights what is under the pointer moving to x, y with no button
// down, and puts out what it left. It reports whether the screen changed,
// and whether only the chat did.
func (m *UI) hover(x, y int) (changed, chatOnly bool) {
	// The details panel covers what is beneath it.
	if m.detailsPanelAt(x, y) {
		x, y = -1, -1
	}
	chatX, chatY := -1, -1
	if m.state == uiChat {
		chatX, chatY = x-m.layout.main.Min.X, y-m.layout.main.Min.Y
	}
	chat := m.chat.HoverScrollbar(chatX, chatY)
	// The completions popup covers the messages beneath it.
	if popup, ok := m.completionsRect(); ok && image.Pt(x, y).In(popup) {
		chatX, chatY = -1, -1
	}
	chat = m.chat.Hover(chatX, chatY) || chat
	changed = m.hoverSidebarScrollbar(x, y)
	if lit := m.detailsHintAt(x, y); lit != m.detailsHintLit {
		m.detailsHintLit = lit
		changed = true
	}
	changed = m.status.HoverModeBadge(x, y) || changed
	if hovered := m.initButtonAt(x, y) + 1; hovered != m.onboarding.hovered {
		m.onboarding.hovered = hovered
		changed = true
	}
	if pill := m.pillAt(x, y); pill != m.pillHover {
		m.pillHover = pill
		changed = true
	}
	// A queued message's cancel button is drawn in the chat, but not
	// among what keys its memoized frames.
	if m.hoverQueuedCancel(x, y) {
		m.invalidateFrames()
		changed = true
	}
	if m.completionsOpen {
		changed = m.completions.Hover(m.completionsPoint(x, y)) || changed
	}
	// An inline editor stands where the attachments are.
	onRow := m.activeInline == nil && y == m.layout.editor.Min.Y
	if m.attachments.SetHover(x-m.layout.editor.Min.X, onRow) {
		m.invalidateFrames()
		changed = true
	}
	return chat || changed, chat && !changed
}

// chromeDetailsHint is what chromeButtonAt returns for the details hint. A
// pill is chromeDetailsHint plus its pillTarget.
const chromeDetailsHint = 0

// chromeButtonAt returns the details hint or the pill at x, y, which act on
// the release of a press on them, or -1.
func (m *UI) chromeButtonAt(x, y int) int {
	if m.detailsHintAt(x, y) {
		return chromeDetailsHint
	}
	if pill := m.pillAt(x, y); pill != pillNone {
		return chromeDetailsHint + int(pill)
	}
	return -1
}

// closeDoneInline closes the inline editor a click finished, and returns the
// command it left to run, if any.
func (m *UI) closeDoneInline() tea.Cmd {
	prev := m.activeInline
	m.activeInline = nil
	m.prompt.Focus()
	m.updateLayoutAndSize()
	if cod, ok := prev.(dialog.CmdOnDone); ok {
		return cod.PendingCmd()
	}
	return nil
}

// putOutHover puts out what the pointer lit, beneath the dialogs and in
// them, as keys, pastes, blur, a resize and a held button do, until the
// pointer next moves with no button down. It reports whether that changed
// what is drawn.
func (m *UI) putOutHover() bool {
	changed, chatOnly := m.hover(-1, -1)
	// Memoized frames are keyed by what the chat lights, and by nothing
	// else the pointer lights.
	if changed && !chatOnly {
		m.invalidateFrames()
	}
	if m.dialog.Hover(-1, -1) {
		changed = true
	}
	if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok && (m.hoverX >= 0 || m.hoverY >= 0) {
		m.hoverX, m.hoverY = -1, -1
		clickable.SetHover(-1, -1)
		m.invalidateFrames()
		changed = true
	}
	return changed
}

// focusActiveInline moves focus between an inline editor and the chat while
// preserving the editor and reconciling any collapsed layout.
func (m *UI) focusActiveInline(focus uiFocusState) {
	if m.activeInline == nil {
		return
	}

	m.focus = focus
	m.prompt.Blur()
	switch focus {
	case uiFocusEditor:
		m.activeInline.SetFocused(true)
		if m.chat != nil {
			m.chat.Blur()
		}
	case uiFocusMain:
		m.activeInline.SetFocused(false)
		if m.chat != nil {
			m.chat.Focus()
			m.chat.SetSelected(m.chat.Len() - 1)
		}
	}

	if m.status != nil && m.chat != nil {
		m.updateLayoutAndSize()
	}
}

// updateSessionMessage updates an existing message in the current session in
// the chat when an assistant message is updated it may include updated tool
// calls as well that is why we need to handle creating/updating each tool call
// message too.
func (m *UI) updateSessionMessage(msg message.Message) tea.Cmd {
	// A message update means work is active; the animation clock may have
	// been frozen by a non-busy session reload (ghost-spinner guard).
	m.animClock.frozen = false
	var cmds []tea.Cmd
	existingItem := m.chat.MessageItem(msg.ID)

	if existingItem != nil {
		if assistantItem, ok := existingItem.(*chat.AssistantMessageItem); ok {
			assistantItem.SetMessage(&msg)
			assistantItem.SetPlanAgent(m.mode == uiInputModePlan)
		}
	}

	shouldRenderAssistant := chat.ShouldRenderAssistantMessage(&msg)
	// If the message of the assistant does not have any response just tool
	// calls we need to remove it, but keep the info item per finished turn
	// renders so the footer (model/provider/duration) remains visible.
	if !shouldRenderAssistant && len(msg.ToolCalls()) > 0 && existingItem != nil {
		m.chat.RemoveMessage(msg.ID)
	}

	// The info item shows for every turn with a Prism-routed model, and
	// for the final turn of the prompt. It is removed again when the
	// turn no longer qualifies (e.g. a retry reset the stream).
	if infoItem := m.chat.MessageItem(chat.AssistantInfoID(msg.ID)); chat.ShouldShowAssistantInfo(&msg) {
		if infoItem == nil {
			newInfoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.chat.AppendMessages(newInfoItem)
		}
	} else if infoItem != nil {
		m.chat.RemoveMessage(chat.AssistantInfoID(msg.ID))
	}

	m.chat.RemoveStaleToolCalls(msg.ID, msg.ToolCalls())

	var items []chat.MessageItem
	for _, tc := range msg.ToolCalls() {
		existingToolItem := m.chat.MessageItem(tc.ID)
		if toolItem, ok := existingToolItem.(chat.ToolMessageItem); ok {
			existingToolCall := toolItem.ToolCall()
			// Only update when finished state, input, or start time changed,
			// to avoid clearing the cache. The start time lands after the
			// input finishes, once the call actually begins running.
			if (tc.Finished && !existingToolCall.Finished) || tc.Input != existingToolCall.Input ||
				tc.StartedAtMs != existingToolCall.StartedAtMs {
				toolItem.SetToolCall(tc)
			}
		}
		if existingToolItem == nil {
			items = append(items, chat.NewToolMessageItem(m.com.Styles, msg.ID, tc, nil, false, m.com.Workspace.WorkingDir()))
		}
	}

	m.chat.AppendMessages(items...)
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}

	return tea.Sequence(cmds...)
}

// handleChildSessionMessage handles messages from child sessions (agent tools).
func (m *UI) handleChildSessionMessage(event pubsub.Event[message.Message]) tea.Cmd {
	var cmds []tea.Cmd

	// Only process messages with tool calls or results.
	if len(event.Payload.ToolCalls()) == 0 && len(event.Payload.ToolResults()) == 0 {
		return nil
	}

	// Check if this is an agent tool session and parse it.
	childSessionID := event.Payload.SessionID
	_, toolCallID, ok := m.com.Workspace.ParseAgentToolSessionID(childSessionID)
	if !ok {
		return nil
	}
	// Nested tool activity means the agent is running; the animation clock
	// may have been frozen by a non-busy session reload.
	m.animClock.frozen = false

	// Find the parent agent tool item. A nested tool's ID also maps to its
	// parent, so the ID check keeps this to the item that owns the session.
	item := m.chat.MessageItem(toolCallID)
	agentItem, ok := item.(chat.NestedToolContainer)
	if tool, isTool := item.(chat.ToolMessageItem); !ok || !isTool || tool.ToolCall().ID != toolCallID {
		return nil
	}

	// Get existing nested tools.
	nestedTools := agentItem.NestedTools()

	// Update or create nested tool calls.
	for _, tc := range event.Payload.ToolCalls() {
		found := false
		for _, existingTool := range nestedTools {
			if existingTool.ToolCall().ID == tc.ID {
				existingTool.SetToolCall(tc)
				found = true
				break
			}
		}
		if !found {
			// Create a new nested tool item.
			nestedItem := chat.NewToolMessageItem(m.com.Styles, event.Payload.ID, tc, nil, false, m.com.Workspace.WorkingDir())
			if simplifiable, ok := nestedItem.(chat.Compactable); ok {
				simplifiable.SetCompact(true)
			}
			nestedTools = append(nestedTools, nestedItem)
		}
	}

	// Update nested tool results.
	for _, tr := range event.Payload.ToolResults() {
		for _, nestedTool := range nestedTools {
			if nestedTool.ToolCall().ID == tr.ToolCallID {
				nestedTool.SetResult(&tr)
				break
			}
		}
	}

	// Update the agent item with the new nested tools.
	agentItem.SetNestedTools(nestedTools)

	// Update the chat so it updates the index map for animations to work as expected
	m.chat.UpdateNestedToolIDs(toolCallID)

	if m.chat.Follow() {
		m.chat.ScrollToBottom()
		m.chat.SelectLast()
	}

	return tea.Sequence(cmds...)
}

func (m *UI) handleDialogMsg(msg tea.Msg) tea.Cmd {
	return m.handleDialogAction(m.dialog.Update(msg))
}

// handleDialogAction applies an action the front dialog returned.
func (m *UI) handleDialogAction(action dialog.Action) tea.Cmd {
	var cmds []tea.Cmd
	if action == nil {
		return tea.Batch(cmds...)
	}

	isOnboarding := m.state == uiOnboarding

	if cmd, ok := m.handleRouterAction(action); ok {
		return cmd
	}

	switch msg := action.(type) {
	// Generic dialog messages
	case dialog.ActionClose:
		if isOnboarding && m.dialog.ContainsDialog(dialog.ModelsID) {
			break
		}

		if m.dialog.ContainsDialog(dialog.FilePickerID) {
			defer fimage.ResetCache()
		}

		m.dialog.CloseFrontDialog()

		if isOnboarding {
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		// The chips keep the keyboard after their preview closes.
		if m.focus == uiFocusEditor && !m.attachments.Focused() {
			cmds = append(cmds, m.prompt.Focus())
		}
	case dialog.ActionCloseOAuth:
		// Same as ActionClose, but with a cleanup command that cancels
		// the in-flight authorization before the dialog goes away.
		m.dialog.CloseFrontDialog()

		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}

		if isOnboarding {
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		if m.focus == uiFocusEditor {
			cmds = append(cmds, m.prompt.Focus())
		}
	case dialog.ActionSelectAuthMethod:
		m.dialog.CloseDialog(dialog.AuthMethodID)
		if cmd := m.openAuthenticationDialogWithMethod(msg.Provider, msg.Model, msg.ModelType, msg.UseOAuth); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionCmd:
		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}
	case dialog.ActionHighlight:
		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}

	// Terminals dialog messages.
	case dialog.ActionOpenTerminal:
		m.dialog.CloseDialog(dialog.TerminalsID)
		cmds = append(cmds, m.showTerminal(msg.Session))
	case dialog.ActionKillTerminal:
		cmds = append(cmds, m.killTerminal(msg.Session))

	// Session dialog messages.
	case dialog.ActionSelectSession:
		m.dialog.CloseDialog(dialog.SessionsID)
		if msg.Session.ID != m.currentSessionID() {
			if cmd := m.abandonPendingPreview(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if !m.showsSession(msg.Session.ID) {
			cmds = append(cmds, m.loadSession(msg.Session.ID))
		}

	// Open dialog message.
	case dialog.ActionOpenDialog:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openDialog(msg.DialogID); cmd != nil {
			cmds = append(cmds, cmd)
		}

	// Command dialog messages.
	case dialog.ActionToggleYoloMode:
		// The permission axis stands on its own: enabling YOLO while
		// planning changes how commands are approved, not who is planning.
		cmds = append(cmds, m.toggleModeAndReport(permission.PermissionModeYolo))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleAutoMode:
		cmds = append(cmds, m.toggleModeAndReport(permission.PermissionModeAuto))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleSysadminMode:
		cmds = append(cmds, m.toggleModeAndReport(permission.PermissionModeSysadmin))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSelectMode:
		m.dialog.CloseDialog(dialog.ModeMenuID)
		if cmd := m.selectMode(msg.Mode); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionSetDefaultMode:
		// The menu stays open so the default tag can be seen moving.
		cmds = append(cmds, m.setDefaultMode(msg.Mode))
	case dialog.ActionSelectNotificationStyle:
		cfg := m.com.Config()
		if cfg != nil && cfg.Options != nil {
			cfg.Options.Notifications = msg.Style
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.notifications", msg.Style); err != nil {
				cmds = append(cmds, util.ReportError(err))
			} else {
				cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Notifications set to: "+msg.Style)))
			}
			// Reinitialize notification backend with new style.
			m.notifyBackend = selectNotificationBackend(m.caps, cfg)
		}
		m.dialog.CloseDialog(dialog.NotificationsID)
	case dialog.ActionSelectVerbosity:
		m.chat.SetVerbosity(msg.Verbosity)
		cmds = append(cmds, m.saveVerbosity(msg.Verbosity))
		m.dialog.CloseDialog(dialog.VerbosityID)
	case dialog.ActionNewSession:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
			break
		}
		if cmd := m.newSession(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSummarize:
		// The palette entry collects emphasis first. The action handed back by
		// the arguments dialog carries Args, so it runs straight through.
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			m.dialog.OpenDialog(dialog.NewArguments(
				m.com,
				"Compact Session",
				m.com.Styles.Dialog.Arguments.InputLabelBlurred.Render("Optional")+" "+
					m.com.Styles.Dialog.Arguments.InputLabelFocused.Render("tell the checkpoint what to emphasize. Empty is fine, and means a general summary of the whole session."),
				msg.Arguments,
				msg,
			))
			break
		}
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before summarizing session..."))
			break
		}
		cmds = append(cmds, func() tea.Msg {
			err := m.com.Workspace.AgentSummarize(context.Background(), msg.SessionID, msg.Instructions)
			if err != nil {
				return util.ReportError(err)()
			}
			return nil
		})
		// Whatever is on top is what the user submitted: from the palette
		// that is the command list, from the arguments dialog it is that
		// dialog, and closing the wrong one leaves the box hanging over a
		// compaction that is already running.
		m.dialog.CloseFrontDialog()
	case dialog.ActionPreviewSummarize:
		// The palette collects emphasis first, exactly as compact does; the
		// action handed back carries Args and runs straight through.
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			m.dialog.OpenDialog(dialog.NewArguments(
				m.com,
				"Compact (Preview First)",
				m.com.Styles.Dialog.Arguments.InputLabelBlurred.Render("Optional")+" "+
					m.com.Styles.Dialog.Arguments.InputLabelFocused.Render("tell the checkpoint what to emphasize. The result is written for reading, and only applied if you keep it."),
				msg.Arguments,
				msg,
			))
			break
		}
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before previewing a checkpoint..."))
			break
		}
		cmds = append(cmds, func() tea.Msg {
			preview, err := m.com.Workspace.AgentSummarizePreview(context.Background(), msg.SessionID, msg.Instructions)
			if err != nil {
				return util.ReportError(err)()
			}
			return previewCheckpointMsg{preview: preview}
		})
		m.dialog.CloseFrontDialog()
	case dialog.ActionAcceptPreview:
		if cmd := m.acceptCheckpoint(msg.Preview); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionDiscardPreview:
		if cmd := m.discardCheckpoint(msg.CheckpointID); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionRestoreSummarize:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before restoring the checkpoint..."))
			break
		}
		cmds = append(cmds, tea.Sequence(
			func() tea.Msg {
				if err := m.com.Workspace.AgentRestoreSummarize(context.Background(), msg.SessionID); err != nil {
					return util.ReportError(err)()
				}
				return nil
			},
			m.loadSession(msg.SessionID),
		))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleHelp:
		m.status.ToggleHelp()
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionExternalEditor:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
			break
		}
		editorValue := m.prompt.Value()
		if m.bangMode {
			editorValue = "!" + editorValue
		}
		cmds = append(cmds, m.openEditor(editorValue))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleCompactMode:
		cmds = append(cmds, m.toggleCompactMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionTogglePills:
		if cmd := m.togglePillsExpanded(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleThinking:
		cmds = append(cmds, m.updateCoderModel(func(model *config.SelectedModel) string {
			model.Think = !model.Think
			if model.Think {
				return "Thinking mode enabled"
			}
			return "Thinking mode disabled"
		}))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleTransparentBackground:
		// Flip what is on screen, which a host theme may have overridden,
		// rather than the config value.
		newValue := !m.isTransparent
		ws := m.com.Workspace
		cmds = append(cmds, func() tea.Msg {
			if ws.Config() == nil {
				return util.ReportError(errors.New("configuration not found"))()
			}
			if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.transparent", newValue); err != nil {
				return util.ReportError(err)()
			}
			return transparencyToggledMsg{transparent: newValue}
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSwitchTheme:
		themeName := msg.Theme
		newStyles, err := styles.LoadTheme(themeName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", themeName); err != nil {
			if m.preThemeStyles != nil {
				m.applyTheme(*m.preThemeStyles)
				m.preThemeStyles = nil
			}
			cmds = append(cmds, util.ReportError(err))
			break
		}
		m.applyTheme(newStyles)
		m.preThemeStyles = nil
		m.userAppliedTheme()
		cmds = append(cmds, util.ReportInfo("Theme switched to "+themeName))
		m.userThemeSelected = true
		m.dialog.CloseDialog(dialog.ThemeID)
	case dialog.ActionPreviewTheme:
		if newStyles, err := styles.LoadTheme(msg.Theme); err == nil {
			m.previewTheme(newStyles)
		}
	case dialog.ActionRevertThemePreview:
		if m.preThemeStyles != nil {
			m.applyTheme(*m.preThemeStyles)
			m.preThemeStyles = nil
		}
		m.dialog.CloseDialog(dialog.ThemeID)
	case dialog.ActionPreviewThemePalette:
		if newStyles, err := styles.LoadPaletteTheme(msg.Base, msg.Palette); err == nil {
			m.previewTheme(newStyles)
		}
	case dialog.ActionSaveThemePalette:
		// The theme is stored under its own name; Base only identifies the
		// built-in palette its colors are derived from.
		themeName := msg.Name
		if themeName == "" {
			themeName = msg.Base
		}

		// Write the file before touching the UI so a failed save never
		// leaves colors applied that did not reach disk.
		savePath, err := styles.ThemePath(themeName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		tf := &styles.ThemeFile{Base: msg.Base, Palette: msg.Palette}
		if err := styles.SaveThemeFile(savePath, tf); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}

		// Only take over the whole UI when the saved theme is the active
		// one (or the implicit default). Otherwise the preview backup
		// stays intact so esc restores the user's real theme instead of
		// leaving the edited colors applied until restart.
		activeTheme := common.ThemeNameFromConfig(m.com.Config())
		isActive := strings.EqualFold(activeTheme, themeName)
		if activeTheme == "" {
			isActive = strings.EqualFold(themeName, "charmtone-panther")
		}
		if isActive {
			newStyles, err := styles.LoadTheme(themeName)
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			m.applyTheme(newStyles)
			m.preThemeStyles = nil
			m.userAppliedTheme()
		}
		cmds = append(cmds, util.ReportInfo("Theme saved"))
		m.dialog.CloseDialog(dialog.ThemeEditorID)
		if td, ok := m.dialog.Dialog(dialog.ThemeID).(*dialog.Theme); ok {
			td.RefreshThemes(themeName)
		}
	case dialog.ActionEditTheme:
		m.openThemeEditorDialog(msg.Name)
	case dialog.ActionRevertThemePalette:
		if m.preThemeStyles != nil {
			m.applyTheme(*m.preThemeStyles)
			m.preThemeStyles = nil
		}
		m.dialog.CloseDialog(dialog.ThemeEditorID)
	case dialog.ActionRevertOverriddenTheme:
		// Drop any user override layered on top of the built-in: the
		// shadowing theme file and the config palette entry.
		if path, err := styles.FindThemeFile(msg.Name); err == nil {
			if err := os.Remove(path); err != nil {
				cmds = append(cmds, util.ReportError(fmt.Errorf("revert theme: %w", err)))
				break
			}
		}
		// If the reverted theme is the active one, re-apply the pristine
		// built-in so the change is visible immediately.
		if strings.EqualFold(common.ThemeNameFromConfig(m.com.Config()), msg.Name) {
			if newStyles, err := styles.LoadTheme(msg.Name); err == nil {
				m.applyTheme(newStyles)
				// A preview snapshot holds the styles from before the
				// revert; esc must not bring them back.
				m.preThemeStyles = nil
				m.userAppliedTheme()
			}
		}
		cmds = append(cmds, util.ReportInfo("Reverted "+msg.Name+" to its built-in colors"))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionCreateTheme:
		base := msg.Base
		if base == "" {
			base = "charmtone-panther"
		}
		name := msg.Name
		exported, err := styles.ExportResolvedPalette(base)
		if err != nil {
			// Fall back to the default theme when the base theme is no
			// longer resolvable (e.g. a user theme that was since deleted).
			base = "charmtone-panther"
			exported, err = styles.ExportResolvedPalette(base)
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
		}
		savePath, err := styles.ThemePath(name)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		// ExportResolvedPalette already pins Base to the built-in root the
		// palette was resolved from. Keep it so the new theme stays
		// loadable even if a user theme used as the source is later
		// deleted or renamed.
		if err := styles.SaveThemeFile(savePath, exported); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", name); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		cmds = append(cmds, util.ReportInfo("Created new theme: "+name))
		m.dialog.CloseDialog(dialog.ThemeNewID)
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeEditorDialog(name)
	case dialog.ActionRenameTheme:
		oldName := msg.OldName
		newName := strings.ToLower(msg.NewName)
		oldPath, newPath, err := styles.RenameThemeFile(oldName, newName)
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		cfg := m.com.Config()
		if cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil && strings.EqualFold(cfg.Options.TUI.ActiveTheme, oldName) {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", newName); err != nil {
				if rollbackErr := os.Rename(newPath, oldPath); rollbackErr != nil {
					slog.Error("Failed to roll back theme rename", "error", rollbackErr)
				}
				cmds = append(cmds, util.ReportError(err))
				break
			}
		}
		cmds = append(cmds, util.ReportInfo("Renamed theme "+oldName+" to "+newName))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionDeleteTheme:
		if err := styles.DeleteThemeFile(msg.Name); err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		// If the deleted theme was active, reset to the default theme.
		if strings.EqualFold(common.ThemeNameFromConfig(m.com.Config()), msg.Name) {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.active_theme", "charmtone-panther"); err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			newStyles, err := styles.LoadTheme("charmtone-panther")
			if err != nil {
				cmds = append(cmds, util.ReportError(err))
				break
			}
			m.applyTheme(newStyles)
			m.preThemeStyles = nil
			m.userAppliedTheme()
		}
		cmds = append(cmds, util.ReportInfo("Deleted theme "+msg.Name))
		m.dialog.CloseDialog(dialog.ThemeID)
		m.openThemeDialog()
	case dialog.ActionToggleMouseSupport:
		cfg := m.com.Config()
		if cfg == nil {
			cmds = append(cmds, util.ReportError(errors.New("configuration not found")))
			break
		}
		// Flip the field on the main update path so it never races with
		// View() reading m.mouseEnabled from a background command's
		// goroutine; only the (possibly slow) config write is deferred.
		mouseEnabled := cfg.Options == nil || cfg.Options.TUI.Mouse == nil || *cfg.Options.TUI.Mouse
		newValue := !mouseEnabled
		m.mouseEnabled = newValue
		cmds = append(cmds, func() tea.Msg {
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.mouse", newValue); err != nil {
				return util.ReportError(err)()
			}

			status := "disabled"
			if newValue {
				status = "enabled"
			}
			return util.NewInfoMsg("Mouse support " + status)
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionQuit:
		m.quitting = true
		cmds = append(cmds, tea.Quit)
	case dialog.ActionEnableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.enableDockerMCP)
	case dialog.ActionDisableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.disableDockerMCP)
	case dialog.ActionToggleMCP:
		cmds = append(cmds, m.applyMCPToggle(msg))
	case dialog.ActionToggleSkill:
		// Sequence apply then refresh: the refresh must read the
		// overrides after the toggle commits, or the dialog shows stale
		// state.
		cmds = append(cmds, tea.Sequence(m.applySkillToggle(msg), m.refreshSkillOverrides()))
	case dialog.ActionInitializeProject:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before summarizing session..."))
			break
		}
		cmds = append(cmds, m.initializeProject())
		m.dialog.CloseDialog(dialog.CommandsID)

	case dialog.ActionSelectModel:
		if cmd := m.handleSelectModel(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionSelectReasoningEffort:
		cmds = append(cmds, m.updateCoderModel(func(model *config.SelectedModel) string {
			model.ReasoningEffort = msg.Effort
			return "Reasoning effort set to " + msg.Effort
		}))
		m.dialog.CloseDialog(dialog.ReasoningID)
	case dialog.ActionPermissionResponse:
		m.dialog.CloseDialog(dialog.PermissionsID)
		switch msg.Action {
		case dialog.PermissionAllow:
			m.com.Workspace.PermissionGrant(msg.Permission)
		case dialog.PermissionAllowForSession:
			m.com.Workspace.PermissionGrantPersistent(msg.Permission)
		case dialog.PermissionDeny:
			m.com.Workspace.PermissionDeny(msg.Permission)
		}

	case dialog.ActionPinentrySubmit:
		m.dialog.CloseDialog(dialog.PinentryID)
		m.com.Workspace.PinentryRespond(msg.RequestID, msg.Secret)
	case dialog.ActionPinentryCancel:
		m.dialog.CloseDialog(dialog.PinentryID)
		m.com.Workspace.PinentryCancel(msg.RequestID)
	case dialog.ActionSSHSubmit:
		m.dialog.CloseDialog(dialog.SSHID)
		m.com.Workspace.SSHRespond(msg.RequestID, msg.Secret)
	case dialog.ActionSSHCancel:
		m.dialog.CloseDialog(dialog.SSHID)
		m.com.Workspace.SSHCancel(msg.RequestID)

	case dialog.ActionFilePickerSelected:
		cmds = append(cmds, tea.Sequence(
			msg.Cmd(),
			func() tea.Msg {
				m.dialog.CloseDialog(dialog.FilePickerID)
				return nil
			},
			func() tea.Msg {
				fimage.ResetCache()
				return nil
			},
		))

	case dialog.ActionRunCustomCommand:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			argsDialog := dialog.NewArguments(
				m.com,
				"Custom Command Arguments",
				"",
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		content := msg.Content
		if msg.Args != nil {
			content = substituteArgs(content, msg.Args)
		}
		// If this is a skill command, format it using the skill's FormatInvocation method
		if msg.Skill != nil {
			content = msg.Skill.FormatInvocation()
		}
		cmds = append(cmds, m.sendMessage(content))
		m.dialog.CloseFrontDialog()
	case dialog.ActionAttachSkill:
		m.dialog.CloseFrontDialog()
		cmds = append(cmds, m.attachSkill(msg.ID, msg.Name))
	case dialog.ActionRunPluginCommand:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			m.dialog.OpenDialog(dialog.NewArguments(m.com, msg.Title, msg.Description, msg.Arguments, msg))
			break
		}
		cmds = append(cmds, m.runPaletteCommand(msg.Name, msg.Args))
		m.dialog.CloseFrontDialog()
	case dialog.ActionRunMCPPrompt:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			title := cmp.Or(msg.Title, "MCP Prompt Arguments")
			argsDialog := dialog.NewArguments(
				m.com,
				title,
				msg.Description,
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		cmds = append(cmds, m.runMCPPrompt(msg.ClientID, msg.PromptID, msg.Args))
	default:
		cmds = append(cmds, util.CmdHandler(msg))
	}

	return tea.Batch(cmds...)
}

// substituteArgs replaces $ARG_NAME placeholders in content with actual values.
func substituteArgs(content string, args map[string]string) string {
	for name, value := range args {
		placeholder := "$" + name
		content = strings.ReplaceAll(content, placeholder, value)
	}
	return content
}

// refreshHyperAndRetrySelect returns a command that silently refreshes
// the Hyper OAuth token and then re-runs the model selection. If the
// refresh fails, the selection resumes with ReAuthenticate set so the
// OAuth dialog opens.
func (m *UI) refreshHyperAndRetrySelect(msg dialog.ActionSelectModel) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := m.com.Workspace.RefreshOAuthToken(ctx, config.ScopeGlobal, "hyper"); err != nil {
			slog.Warn("Hyper OAuth refresh failed, requesting re-auth", "error", err)
			msg.ReAuthenticate = true
		}
		return hyperRefreshDoneMsg{action: msg}
	}
}

// updateHyperCredits shows the Hyper balance the workspace last fetched; it is the only writer of m.hyperCredits.
func (m *UI) updateHyperCredits() {
	if !m.com.IsHyper() {
		return
	}
	m.hyperCredits = m.com.Workspace.HyperBalance()
}

// fetchHyperCredits fetches the remaining Hyper credits through the workspace, which holds the credential.
func (m *UI) fetchHyperCredits() tea.Cmd {
	return func() tea.Msg {
		_, ok, err := m.com.Workspace.HyperCredits(context.Background())
		if err != nil {
			slog.Warn("Failed to fetch Hyper credits", "error", err)
			return nil
		}
		if !ok {
			return nil
		}
		return creditsUpdatedMsg{}
	}
}

// hyperCreditsTicker schedules the next Hyper credits poll.
func (m *UI) hyperCreditsTicker() tea.Cmd {
	return tea.Tick(hyperCreditsPollInterval, func(time.Time) tea.Msg {
		return hyperCreditsPollMsg{}
	})
}

// fetchGitBranch reads the workspace's checked-out branch off the render
// path. A failed read keeps whatever the last poll reported.
func (m *UI) fetchGitBranch() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitBranchFetchTimeout)
		defer cancel()
		branch, err := m.com.Workspace.GitBranch(ctx)
		if err != nil {
			slog.Warn("Failed to read the git branch", "error", err)
			return nil
		}
		return gitBranchUpdatedMsg{branch: branch}
	}
}

// gitBranchTicker schedules the next git branch poll.
func (m *UI) gitBranchTicker() tea.Cmd {
	gen := m.gitBranchPollGen
	return tea.Tick(m.gitBranchPollDelay(), func(time.Time) tea.Msg {
		return gitBranchPollMsg{gen: gen}
	})
}

// handleGitBranchPoll reads the branch and re-arms the poll timer, unless
// the tick belongs to a superseded timer.
func (m *UI) handleGitBranchPoll(msg gitBranchPollMsg) tea.Cmd {
	if msg.gen != m.gitBranchPollGen {
		return nil
	}
	return tea.Batch(m.fetchGitBranch(), m.gitBranchTicker())
}

// gitBranchPollDelay is the delay before the next git branch poll. It is
// longer while the window is known to be unfocused; terminals that do not
// report focus always poll at the regular interval.
func (m *UI) gitBranchPollDelay() time.Duration {
	if m.caps.ReportFocusEvents && !m.notifyWindowFocused {
		return gitBranchBlurredPollInterval
	}
	return gitBranchPollInterval
}

// recordLastAssistantModel notes which model answered the loaded session's
// latest assistant message, for the sidebar. Summaries do not count.
func (m *UI) recordLastAssistantModel(msgs []message.Message) {
	m.lastAssistantModel = config.SelectedModel{}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == message.Assistant && !msgs[i].IsSummaryMessage {
			m.lastAssistantModel = config.SelectedModel{Provider: msgs[i].Provider, Model: msgs[i].Model}
			return
		}
	}
}

// updateCoderModel applies change to the coder model's settings, saves them
// and rebuilds the agent's models. change returns the message to report.
func (m *UI) updateCoderModel(change func(*config.SelectedModel) string) tea.Cmd {
	current, ok := m.currentModel()
	if !ok {
		return util.ReportError(errors.New("agent configuration not found"))
	}

	model := current.ModelCfg
	info := change(&model)
	if err := saveModelPick(m.com.Workspace, m.currentSessionID(), config.SelectedModelTypeLarge, model); err != nil {
		return util.ReportError(err)
	}

	info += m.nextMessageNote()
	return m.updateAgentModelCmd(func() tea.Msg {
		if err := m.com.Workspace.UpdateAgentModel(context.TODO()); err != nil {
			return util.ReportError(err)()
		}
		return util.NewInfoMsg(info)
	})
}

// handleSelectModel performs the model selection after any provider
// pre-checks (such as a silent Hyper OAuth refresh) have completed.
func (m *UI) handleSelectModel(msg dialog.ActionSelectModel) tea.Cmd {
	var cmds []tea.Cmd

	cfg := m.com.Config()
	if cfg == nil {
		return util.ReportError(errors.New("configuration not found"))
	}

	var (
		providerID   = msg.Model.Provider
		isCopilot    = providerID == string(catwalk.InferenceProviderCopilot)
		isConfigured = func() bool { _, ok := cfg.Providers.Get(providerID); return ok }
		isOnboarding = m.state == uiOnboarding
	)

	// For Hyper, if the stored OAuth token is expired, try a silent
	// refresh before deciding whether the provider is configured. Keeps
	// users from hitting a 401 on their first message after the
	// short-lived access token ages out.
	if !msg.ReAuthenticate && providerID == "hyper" {
		if pc, ok := cfg.Providers.Get(providerID); ok && pc.OAuthToken != nil && pc.OAuthToken.IsExpired() {
			return m.refreshHyperAndRetrySelect(msg)
		}
	}

	// Attempt to import GitHub Copilot tokens from VSCode if available.
	if isCopilot && !isConfigured() && !msg.ReAuthenticate {
		m.com.Workspace.ImportCopilot()
	}

	// The OpenAI and xAI providers hold exactly one credential: an
	// account login or an API key. The empty model ID marks the OAuth
	// flow's hand-off message (sign-in completed, or the method choice
	// going to OAuth), and a catalog model needs one of the credentials
	// before it can serve.
	if providerID == string(catwalk.InferenceProviderOpenAI) ||
		providerID == string(catwalk.InferenceProviderXAI) {
		providerCfg, _ := cfg.Providers.Get(providerID)
		if msg.Model.Model == "" {
			m.dialog.CloseDialog(dialog.ModelsID)
			if providerCfg.OAuthToken != nil && !msg.ReAuthenticate {
				// A sign-in just completed: reopen the list so the user
				// can pick from the now-available catalog.
				m.dialog.CloseDialog(dialog.OAuthID)
				if cmd := m.openModelsDialog(); cmd != nil {
					return cmd
				}
				return nil
			}
			return m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType)
		}
		if providerCfg.OAuthToken == nil && !providerCfg.HasAPIKey(m.com.Workspace.Resolver()) {
			m.dialog.CloseDialog(dialog.ModelsID)
			return m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType)
		}
	}

	// A provider that declares an OAuth flow but has not signed in yet can
	// serve nothing: picking one of its models opens the sign-in rather than
	// trying to build a client with no credential.
	var needsSignIn bool
	if providerCfg, ok := cfg.Providers.Get(providerID); ok {
		needsSignIn = providerCfg.NeedsSignIn()
		// The placeholder picked from the list, not handed back by a
		// finished sign-in: the catalog is still locked, so sign in again.
		if msg.Model.Model == "" && !m.dialog.ContainsDialog(dialog.OAuthID) &&
			!slices.ContainsFunc(providerCfg.Models, func(model catwalk.Model) bool { return model.Name != "" }) {
			needsSignIn = true
		}
	}

	if !isConfigured() || needsSignIn || msg.ReAuthenticate {
		m.dialog.CloseDialog(dialog.ModelsID)
		if cmd := m.openAuthenticationDialog(msg.Provider, msg.Model, msg.ModelType); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...)
	}

	// The sign-in placeholder's hand-off: the login just completed, so
	// reopen the list to pick from the catalog it unlocked.
	if msg.Model.Model == "" {
		m.dialog.CloseDialog(dialog.ModelsID)
		m.dialog.CloseDialog(dialog.OAuthID)
		return m.openModelsDialog()
	}

	// A ChatGPT or Grok sign-in swaps the provider's catalog for the one
	// the account serves, so a model chosen before the flow may no longer
	// exist afterward. Apply the remembered choice only when the refreshed
	// catalog still offers it; otherwise reopen the list and say so rather
	// than silently falling back to a default.
	if providerID == string(catwalk.InferenceProviderOpenAI) ||
		providerID == string(catwalk.InferenceProviderXAI) {
		if !cfg.IsModelAvailable(providerID, msg.Model.Model) {
			m.dialog.CloseDialog(dialog.ModelsID)
			cmds = append(cmds, util.ReportError(fmt.Errorf(
				"%s isn't offered by your %s account; choose another model",
				msg.Model.Model, cmp.Or(msg.Provider.Name, providerID),
			)))
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tea.Batch(cmds...)
		}
	}

	// The auto-mode classifier grades permission requests rather than
	// serving the turn, so the pick is stored under auto_mode.classifier,
	// never pinned to a session, and never swaps the agent's model. It
	// sits after the credential checks above so a provider that still
	// needs a key or a sign-in asks for one before the choice is kept.
	if msg.ModelType == config.SelectedModelTypeAutoMode {
		m.dialog.CloseDialog(dialog.ModelsID)
		selected := config.SelectedModel{
			Provider: string(msg.Provider.ID),
			Model:    msg.Model.Model,
		}
		if err := m.com.Workspace.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeAutoMode, selected); err != nil {
			return util.ReportError(err)
		}
		m.dialog.CloseDialog(dialog.APIKeyInputID)
		m.dialog.CloseDialog(dialog.OAuthID)
		return util.ReportInfo(fmt.Sprintf("Auto mode classifier set to %s/%s", selected.Provider, selected.Model))
	}

	routersDisabled := false
	// A large pick also switches the session it was made in; other
	// sessions keep their models.
	sessionID := ""
	if msg.ModelType == config.SelectedModelTypeLarge && !isOnboarding {
		sessionID = m.currentSessionID()
	}
	if err := saveModelPick(m.com.Workspace, sessionID, msg.ModelType, msg.Model); err != nil {
		cmds = append(cmds, util.ReportError(err))
	} else {
		if msg.ModelType == config.SelectedModelTypeLarge && cfg.ActiveRouter != "" {
			// Picking a concrete large model turns routing off, even
			// when it is the router's fallback model.
			if err := m.com.Workspace.SetActiveRouter(config.ScopeGlobal, ""); err != nil {
				cmds = append(cmds, util.ReportError(err))
			} else {
				routersDisabled = true
			}
		}
		if msg.ModelType == config.SelectedModelTypeLarge {
			// The plan's limits belong to the model in use, so drop the
			// previous provider's figures at once and read the new
			// provider's rather than letting them sit until the next poll.
			// A sign-in ends here too, which is when the limits first
			// become readable at all.
			m.usageMeters, m.usageProvider = nil, ""
			cmds = append(cmds, m.fetchUsage())
			// Swap the theme live based on the newly selected large
			// model's provider. Skipped when the provider resolves to
			// the already-active theme, which avoids a full markdown
			// re-render of the transcript on every selection.
			m.applyThemeForProvider(providerID)
		}
		if _, ok := cfg.Models[config.SelectedModelTypeSmall]; !ok {
			// Ensure small model is set is unset.
			smallModel := m.com.Workspace.GetDefaultSmallModel(providerID)
			if err := m.com.Workspace.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeSmall, smallModel); err != nil {
				cmds = append(cmds, util.ReportError(err))
			}
		}
	}

	note := m.nextMessageNote()
	cmds = append(cmds, m.updateAgentModelCmd(func() tea.Msg {
		if err := m.com.Workspace.UpdateAgentModel(context.TODO()); err != nil {
			return util.ReportError(err)()
		}

		var (
			modelType = stringext.Capitalize(string(msg.ModelType))
			modelName = msg.Model.Model
		)
		if catwalkModel := cfg.GetModel(msg.Model.Provider, msg.Model.Model); catwalkModel != nil && catwalkModel.Name != "" {
			modelName = catwalkModel.Name
		}
		modelMsg := fmt.Sprintf("%s model changed to %s", modelType, modelName)
		if routersDisabled {
			modelMsg += " (router disabled)"
		}
		modelMsg += note

		return util.NewInfoMsg(modelMsg)
	}))

	m.dialog.CloseDialog(dialog.APIKeyInputID)
	m.dialog.CloseDialog(dialog.OAuthID)
	m.dialog.CloseDialog(dialog.ModelsID)

	if isOnboarding {
		m.setState(uiLanding, uiFocusEditor)
		m.com.Config().SetupAgents()
		if err := m.com.Workspace.InitCoderAgent(context.TODO()); err != nil {
			cmds = append(cmds, util.ReportError(err))
		}
		// The agent just came up: re-fetch the memoized ready/model state
		// so the landing view shows the selected model without waiting for
		// the TTL backstop.
		m.invalidateBusyCaches()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	} else if m.com.IsHyper() {
		cmds = append(cmds, m.fetchHyperCredits())
	}

	return tea.Batch(cmds...)
}

func (m *UI) openAuthenticationDialog(provider catwalk.Provider, model config.SelectedModel, modelType config.SelectedModelType) tea.Cmd {
	var (
		dlg dialog.Dialog
		cmd tea.Cmd

		isOnboarding = m.state == uiOnboarding
	)

	switch provider.ID {
	case "hyper":
		dlg, cmd = dialog.NewOAuthHyper(m.com, isOnboarding, provider, model, modelType)
	case catwalk.InferenceProviderCopilot:
		dlg, cmd = dialog.NewOAuthCopilot(m.com, isOnboarding, provider, model, modelType)
	case catwalk.InferenceProviderOpenAI:
		providerCfg, _ := m.com.Config().Providers.Get(string(provider.ID))
		hasAPIKey := providerCfg.HasAPIKey(m.com.Workspace.Resolver())
		switch {
		case model.Model == "" || providerCfg.OAuthToken != nil:
			// The sign-in placeholder, or a re-authentication while the
			// ChatGPT login is the credential in force.
			dlg, cmd = dialog.NewOAuthOpenAI(m.com, isOnboarding, provider, model, modelType)
		case !hasAPIKey:
			// No credential at all: let the user pick the method.
			dlg = dialog.NewAuthMethod(m.com, isOnboarding, provider, model, modelType)
		default:
			// An API key is the credential in force: edit it.
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	case catwalk.InferenceProviderXAI:
		providerCfg, _ := m.com.Config().Providers.Get(string(provider.ID))
		hasAPIKey := providerCfg.HasAPIKey(m.com.Workspace.Resolver())
		switch {
		case model.Model == "" || providerCfg.OAuthToken != nil:
			// The sign-in flow's hand-off, or a re-authentication while
			// the Grok login is the credential in force.
			dlg, cmd = dialog.NewOAuthGrok(m.com, isOnboarding, provider, model, modelType)
		case !hasAPIKey:
			// No credential at all: let the user pick the method.
			dlg = dialog.NewAuthMethod(m.com, isOnboarding, provider, model, modelType)
		default:
			// An API key is the credential in force: edit it.
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	default:
		// A provider that declares its own OAuth flow, which is how plugin
		// providers sign in, gets the generic dialog. One that is already
		// usable with an API key keeps the key editor.
		providerCfg, known := m.com.Config().Providers.Get(string(provider.ID))
		declaredOAuth := known && providerCfg.UsesOAuth()
		switch {
		case declaredOAuth && providerCfg.OAuthToken == nil &&
			providerCfg.HasAPIKey(m.com.Workspace.Resolver()):
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		case declaredOAuth:
			dlg, cmd = dialog.NewOAuthGeneric(m.com, isOnboarding, provider, model, modelType, providerCfg.Auth)
		default:
			dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
		}
	}

	if m.dialog.ContainsDialog(dlg.ID()) {
		m.dialog.BringToFront(dlg.ID())
		return nil
	}

	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

// openAuthenticationDialogWithMethod opens the authentication dialog for
// the method the user chose in the auth method picker. The model the
// user selected is carried through the OAuth flow so the choice persists;
// handleSelectModel applies it only when the signed-in catalog still
// offers it and errors otherwise.
func (m *UI) openAuthenticationDialogWithMethod(provider catwalk.Provider, model config.SelectedModel, modelType config.SelectedModelType, useOAuth bool) tea.Cmd {
	isOnboarding := m.state == uiOnboarding

	var (
		dlg dialog.Dialog
		cmd tea.Cmd
	)
	if useOAuth {
		switch provider.ID {
		case catwalk.InferenceProviderOpenAI:
			dlg, cmd = dialog.NewOAuthOpenAI(m.com, isOnboarding, provider, model, modelType)
		case catwalk.InferenceProviderXAI:
			dlg, cmd = dialog.NewOAuthGrok(m.com, isOnboarding, provider, model, modelType)
		default:
			if providerCfg, ok := m.com.Config().Providers.Get(string(provider.ID)); ok && providerCfg.UsesOAuth() {
				dlg, cmd = dialog.NewOAuthGeneric(m.com, isOnboarding, provider, model, modelType, providerCfg.Auth)
			}
		}
	} else {
		dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
	}
	if dlg == nil {
		// No flow is configured for this provider, so there is nothing to
		// open: fall back to the key prompt rather than a missing dialog.
		dlg, cmd = dialog.NewAPIKeyInput(m.com, isOnboarding, provider, model, modelType)
	}

	if m.dialog.ContainsDialog(dlg.ID()) {
		m.dialog.BringToFront(dlg.ID())
		return nil
	}

	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

func (m *UI) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	var cmds []tea.Cmd

	handleGlobalKeys := func(msg tea.KeyPressMsg) bool {
		switch {
		case key.Matches(msg, m.keyMap.Help):
			m.status.ToggleHelp()
			m.updateLayoutAndSize()
			return true
		case key.Matches(msg, m.keyMap.Commands):
			if cmd := m.openCommandsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Models):
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Sessions):
			if cmd := m.openSessionsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Chat.Details) && m.isCompact:
			m.detailsOpen = !m.detailsOpen
			m.updateLayoutAndSize()
			return true
		case key.Matches(msg, m.keyMap.Chat.ToggleSidebar):
			if m.canToggleSidebar() {
				cmds = append(cmds, m.toggleCompactMode())
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.EndFollow):
			if m.state == uiChat && m.hasSession() {
				m.chat.ScrollToBottomAndSelectLast()
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.TogglePills):
			if m.state == uiChat && m.hasSession() {
				if cmd := m.togglePillsExpanded(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Suspend):
			if m.isAgentBusy() {
				cmds = append(cmds, util.ReportWarn("Agent is busy, please wait..."))
				return true
			}
			cmds = append(cmds, tea.Suspend)
			return true
		case key.Matches(msg, m.keyMap.ToggleYolo):
			// Ctrl+Y walks the permission axis only. Which agent serves the
			// turn is Shift+Tab's business, so cycling never diverts out of
			// planning.
			cmds = append(cmds, permissionModeBanner(m.cyclePermissionMode()))
			return true
		case key.Matches(msg, m.keyMap.ModeMenu) && m.modeMenuAvailable():
			m.openModeMenu(false)
			return true
		}
		return false
	}

	// The interactive terminal joins the focus ring. While it holds focus
	// it takes every key (ctrl+c must reach the child process, so this runs
	// before the quit check); unfocused, it takes only tab, its quit key,
	// and fullscreen (away from the editor, where ctrl+f attaches files).
	if terminal := m.frontTerminal(); terminal != nil {
		quit, fullscreen := terminal.Keys()
		switch {
		case key.Matches(msg, m.keyMap.Tab):
			return m.cycleTerminalFocus()
		case key.Matches(msg, quit),
			key.Matches(msg, fullscreen) && m.focus != uiFocusEditor,
			m.focus == uiFocusTerminal:
			return m.handleTerminalMsg(msg)
		}
	}

	if key.Matches(msg, m.keyMap.Quit) && !m.dialog.ContainsDialog(dialog.QuitID) {
		// Always handle quit keys first
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}

		return tea.Batch(cmds...)
	}

	if m.handleModeMenuKey(msg) {
		return tea.Batch(cmds...)
	}

	// Route all messages to dialog if one is open.
	if m.dialog.HasDialogs() {
		return m.handleDialogMsg(msg)
	}

	// The prompt's which-key popup scrolls on its keys, and the keys the
	// prompt waits for stay pending.
	if m.scrollPromptKeyHints(msg) {
		return tea.Batch(cmds...)
	}

	// Tab always toggles focus between editor and chat, even when
	// an inline editor is active. This lets users collapse the
	// question form to view chat.
	if m.activeInline != nil && key.Matches(msg, m.keyMap.Tab) {
		if m.focus == uiFocusEditor {
			m.focusActiveInline(uiFocusMain)
		} else {
			m.focusActiveInline(uiFocusEditor)
		}
		return tea.Batch(cmds...)
	}

	// Route keys to active inline editor if one is showing.
	if m.activeInline != nil && m.focus == uiFocusEditor {
		if done, cmd := m.activeInline.HandleKey(msg); done {
			prev := m.activeInline
			m.activeInline = nil
			m.prompt.Focus()
			m.updateLayoutAndSize()
			if cmd != nil {
				cmds = append(cmds, cmd)
			} else if cod, ok := prev.(dialog.CmdOnDone); ok {
				if c := cod.PendingCmd(); c != nil {
					cmds = append(cmds, c)
				}
			}
		} else {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			if m.activeInline.HeightChanged() {
				m.updateLayoutAndSize()
			}
		}
		return tea.Batch(cmds...)
	}

	// Handle cancel key when agent is busy. In vim and Helix modes Esc is
	// the prompt's until it is back in normal mode: it leaves insert mode
	// first, and only then cancels. While the chips have the keyboard, esc
	// goes back to typing instead.
	if key.Matches(msg, m.keyMap.Chat.Cancel) && !m.promptOwnsEscape() && (m.focus != uiFocusEditor || !m.attachments.Focused()) {
		if m.isAgentBusy() {
			if cmd := m.cancelAgent(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tea.Batch(cmds...)
		}
	}

	switch m.state {
	case uiOnboarding:
		return tea.Batch(cmds...)
	case uiInitialize:
		cmds = append(cmds, m.updateInitializeView(msg)...)
		return tea.Batch(cmds...)
	case uiChat, uiLanding:
		if cmd, ok := m.focusPromptToInsert(msg); ok {
			return tea.Batch(append(cmds, cmd)...)
		}
		switch m.focus {
		case uiFocusEditor:
			// Keys reaching the prompt find it focused, whichever way
			// the focus got here: blurred, it would ignore them. The
			// attachment chips keep the keyboard while they have it.
			if !m.prompt.Focused() && !m.attachments.Focused() {
				cmds = append(cmds, m.prompt.Focus())
			}
			// Handle completions if open.
			if m.completionsOpen {
				if msg, ok := m.completions.Update(msg); ok {
					cmds = append(cmds, m.completionsDone(msg))
					return tea.Batch(cmds...)
				}
			}

			if m.attachments.Focused() && key.Matches(msg, m.keyMap.Editor.OpenAttachment) {
				if att, ok := m.attachments.Selected(); ok {
					return attachments.Preview(att)
				}
			}
			wasFocused := m.attachments.Focused()
			handled := m.changeAttachments(func() bool { return m.attachments.Update(msg) })
			cmds = append(cmds, m.syncAttachmentsFocus(wasFocused))
			if handled {
				return tea.Batch(cmds...)
			}

			switch {
			case key.Matches(msg, m.keyMap.ShiftTab):
				if cmd := m.toggleInputMode(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.AddImage):
				if !m.currentModelSupportsImages() {
					break
				}
				if cmd := m.openFilesDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}

			case key.Matches(msg, m.keyMap.Editor.PasteImage):
				if !m.currentModelSupportsImages() {
					break
				}
				cmds = append(cmds, m.pasteImageFromClipboard)
			case key.Matches(msg, m.keyMap.Editor.PasteText):
				cmds = append(cmds, m.pasteTextFromClipboard)

			case key.Matches(msg, m.keyMap.Editor.SendMessage) && m.prompt.Resting():
				if m.modeSwitching {
					cmds = append(cmds, util.ReportInfo("Switching input mode, one moment..."))
					break
				}
				prevHeight := m.prompt.Height()
				value := m.prompt.Value()
				if before, ok := strings.CutSuffix(value, "\\"); ok {
					// If the last character is a backslash, remove it and add a newline.
					m.prompt.SetValue(before)
					if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
						cmds = append(cmds, cmd)
					}
					break
				}

				// Otherwise, send the message
				m.prompt.Reset()
				if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
					cmds = append(cmds, cmd)
				}

				value = strings.TrimSpace(value)
				if value == "exit" || value == "quit" {
					return m.openQuitDialog()
				}

				if m.bangMode {
					interactive, private := m.interactiveBang, m.privateBang
					m.bangMode = false
					m.interactiveBang = false
					m.privateBang = false
					m.setEditorPrompt(m.permModeCached())
					m.randomizePlaceholders()
					m.historyReset()
					if interactive || value == "" {
						// "!!command" runs it in the embedded interactive
						// terminal; a bare "!" opens a shell there.
						return tea.Batch(m.openInteractiveShell(value, private))
					}
					return tea.Batch(m.runShellCommand(value))
				}

				attachments := m.attachments.List()
				m.changeAttachments(func() bool { m.attachments.Reset(); return true })
				if len(value) == 0 && !message.ContainsTextAttachment(attachments) {
					// Enter on an empty editor while a ready plan is pending
					// reopens the dismissed handoff prompt.
					if m.mode == uiInputModePlan && m.hasSession() && m.planReadySessionID == m.session.ID {
						m.openPlanHandoff()
					}
					return nil
				}

				m.randomizePlaceholders()
				m.historyReset()

				return tea.Batch(m.sendMessage(value, attachments...), m.loadPromptHistory())
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				if m.state != uiLanding {
					m.setState(m.state, uiFocusMain)
					m.prompt.Blur()
					m.chat.Focus()
					m.chat.SetSelected(m.chat.Len() - 1)
				}
			case key.Matches(msg, m.keyMap.Editor.OpenEditor):
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
					break
				}
				editorValue := m.prompt.Value()
				if m.bangMode {
					editorValue = "!" + editorValue
				}
				cmds = append(cmds, m.openEditor(editorValue))
			case key.Matches(msg, m.keyMap.Editor.Newline):
				prevHeight := m.prompt.Height()
				m.prompt.InsertRune('\n')
				m.closeCompletions()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
			case key.Matches(msg, m.keyMap.Editor.CopySelection):
				if m.prompt.HasSelection() {
					cmds = append(cmds, common.CopyToClipboardWithCallback(
						m.prompt.SelectedText(),
						"Selection copied to clipboard",
						nil,
					))
					m.prompt.ClearSelection()
				}
			case key.Matches(msg, m.keyMap.Editor.CutSelection):
				if m.prompt.HasSelection() {
					cmds = append(cmds, common.CopyToClipboardWithCallback(
						m.prompt.SelectedText(),
						"Selection cut to clipboard",
						nil,
					))
					m.prompt.DeleteSelection()
				}
			case key.Matches(msg, m.keyMap.Editor.HistoryPrev):
				cmd := m.handleHistoryUp(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.HistoryNext):
				cmd := m.handleHistoryDown(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Escape):
				cmd := m.handleHistoryEscape(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Commands) && m.prompt.Value() == "":
				if cmd := m.openCommandsDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			default:
				if handleGlobalKeys(msg) {
					// Handle global keys first before passing to textarea.
					break
				}

				// Bang mode: backspace on already-empty prompt exits.
				if m.bangMode && m.bangWasEmpty && msg.Code == tea.KeyBackspace {
					m.bangMode = false
					m.interactiveBang = false
					m.privateBang = false
					m.bangWasEmpty = false
					m.setEditorPrompt(m.permModeCached())
					break
				}

				// Check for @ trigger before passing to textarea.
				curValue := m.prompt.Value()
				curIdx := m.textareaCursorOffset()

				// Trigger completions on @.
				if msg.String() == "@" && !m.completionsOpen && m.prompt.Inserting() {
					// Only show if beginning of prompt or after whitespace.
					if curIdx == 0 || (curIdx > 0 && isWhitespace(curValue[curIdx-1])) {
						m.completionsOpen = true
						m.completionsQuery = ""
						m.completionsStartIndex = curIdx
						m.completionsPositionStart = m.completionsPosition()
						depth, limit := m.com.Config().Options.TUI.Completions.Limits()
						cmds = append(cmds, m.completions.Open(depth, limit, hostOpenFiles(m.com.Workspace), m.com.Workspace.MCPResources))
					}
				}

				// remove the details if they are open when user starts typing
				if m.detailsOpen {
					m.detailsOpen = false
					m.updateLayoutAndSize()
				}

				prevHeight := m.prompt.Height()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))

				// Bang mode: enter when "!" is typed at the start of the
				// prompt, optionally preceded by whitespace (either on an
				// empty/whitespace-only prompt or prepended to existing text).
				// Exit on backspace clearing the last character.
				newVal := m.prompt.Value()
				trimmedNew := strings.TrimLeftFunc(newVal, unicode.IsSpace)
				trimmedCur := strings.TrimLeftFunc(curValue, unicode.IsSpace)
				if !m.bangMode && strings.HasPrefix(trimmedNew, "!") && !strings.HasPrefix(trimmedCur, "!") {
					m.bangMode = true
					m.bangWasEmpty = len(strings.TrimSpace(curValue)) == 0
					// Strip leading whitespace and the "!" from the textarea
					// while preserving the cursor position relative to the
					// command text.
					col := m.prompt.Column()
					line := m.prompt.Line()
					stripped := trimmedNew[1:]
					m.prompt.SetValue(stripped)
					m.prompt.SetCursorColumn(max(0, col-(len(newVal)-len(stripped))))
					_ = line // cursor line doesn't change; prefix removed
					m.setEditorPrompt(m.permModeCached())
				} else if m.bangMode && !m.privateBang && strings.HasPrefix(trimmedNew, "!") && !strings.HasPrefix(trimmedCur, "!") {
					// A second leading "!" engages the embedded interactive
					// terminal ("!!command"), and a third makes it private
					// ("!!!command"); strip it like the first.
					if m.interactiveBang {
						m.privateBang = true
					}
					m.interactiveBang = true
					col := m.prompt.Column()
					stripped := trimmedNew[1:]
					m.prompt.SetValue(stripped)
					m.prompt.SetCursorColumn(max(0, col-(len(newVal)-len(stripped))))
					m.setEditorPrompt(m.permModeCached())
				} else if m.bangMode && newVal == "" && curValue != "" {
					// Just cleared last character; mark empty, stay in bang mode.
					m.bangWasEmpty = true
				} else if m.bangMode && newVal != "" {
					m.bangWasEmpty = false
				}

				// Any text modification becomes the current draft.
				m.updateHistoryDraft(curValue)

				// After updating textarea, check if we need to filter completions.
				// Skip filtering on the initial @ keystroke since items are loading async.
				if m.completionsOpen && msg.String() != "@" {
					m.syncCompletionsToCursor()
				}
			}
		case uiFocusMain:
			switch {
			case key.Matches(msg, m.keyMap.ShiftTab):
				if cmd := m.toggleInputMode(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				m.focus = uiFocusEditor
				m.sidebarScrollbarVisible = false
				cmds = append(cmds, m.prompt.Focus())
				m.chat.Blur()
			case key.Matches(msg, m.keyMap.Chat.FocusSidebar):
				if m.state == uiChat && !m.isCompact && m.hasSession() && m.sidebarScrollable {
					m.focus = uiFocusSidebar
					m.chat.Blur()
				}
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				m.focus = uiFocusEditor
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.CancelQueued) && m.chat.SelectedQueued() != nil:
				if cmd := m.cancelQueued(m.chat.SelectedQueued()); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.Expand):
				m.chat.ToggleExpandedSelectedItem()
			case key.Matches(msg, m.keyMap.Chat.Up):
				if m.chat.ScrollSelectedSummary(-1) {
					break
				}
				m.markScrollOnly()
				m.chat.ScrollBy(-1)
				if !m.chat.SelectedItemInView() {
					m.chat.SelectPrev()
					m.chat.ScrollToSelected()
				}
			case key.Matches(msg, m.keyMap.Chat.Down):
				if m.chat.ScrollSelectedSummary(1) {
					break
				}
				m.markScrollOnly()
				m.chat.ScrollBy(1)
				if !m.chat.SelectedItemInView() {
					m.chat.SelectNext()
					m.chat.ScrollToSelected()
				}
			case key.Matches(msg, m.keyMap.Chat.UpOneItem):
				m.chat.SelectPrev()
				m.chat.ScrollToSelected()
			case key.Matches(msg, m.keyMap.Chat.DownOneItem):
				m.chat.SelectNext()
				m.chat.ScrollToSelected()
			case key.Matches(msg, m.keyMap.Chat.HalfPageUp):
				m.markScrollOnly()
				m.chat.ScrollBy(-m.chat.Height() / 2)
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.HalfPageDown):
				m.markScrollOnly()
				m.chat.ScrollBy(m.chat.Height() / 2)
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.PageUp):
				m.markScrollOnly()
				m.chat.ScrollBy(-m.chat.Height())
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.PageDown):
				m.markScrollOnly()
				m.chat.ScrollBy(m.chat.Height())
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.Home):
				if m.chat.ScrollSelectedSummaryToEdge(false) {
					break
				}
				m.chat.ScrollToTop()
				m.chat.SelectFirst()
			case key.Matches(msg, m.keyMap.Chat.End):
				if m.chat.ScrollSelectedSummaryToEdge(true) {
					break
				}
				m.chat.ScrollToBottomAndSelectLast()
			default:
				if ok, cmd := m.chat.HandleKeyMsg(msg); ok {
					cmds = append(cmds, cmd)
				} else {
					handleGlobalKeys(msg)
				}
			}
		case uiFocusSidebar:
			if m.state != uiChat || m.isCompact || !m.hasSession() {
				break
			}
			switch {
			case key.Matches(msg, m.keyMap.Chat.Up):
				m.sidebarOffset = max(0, m.sidebarOffset-4)
				m.sidebarScrollbarSeq++
			case key.Matches(msg, m.keyMap.Chat.Down):
				maxOffset := m.sidebarMaxOffsetVal
				if m.sidebarOffset < maxOffset {
					m.sidebarOffset = min(m.sidebarOffset+4, maxOffset)
					m.sidebarScrollbarSeq++
				}
			case key.Matches(msg, m.keyMap.Chat.Home):
				m.sidebarOffset = 0
				m.sidebarScrollbarSeq++
			case key.Matches(msg, m.keyMap.Chat.End):
				m.sidebarOffset = m.sidebarMaxOffsetVal
				m.sidebarScrollbarSeq++
			case key.Matches(msg, m.keyMap.Chat.FocusChat):
				m.focus = uiFocusMain
				m.sidebarScrollbarVisible = false
				m.chat.Focus()
			case key.Matches(msg, m.keyMap.Tab):
				m.focus = uiFocusEditor
				m.sidebarScrollbarVisible = false
				cmds = append(cmds, m.prompt.Focus())
				m.chat.Blur()
			default:
				handleGlobalKeys(msg)
			}
		default:
			handleGlobalKeys(msg)
		}
	default:
		handleGlobalKeys(msg)
	}

	return tea.Sequence(cmds...)
}

// drawHeader draws the header section of the UI.
func (m *UI) drawHeader(scr uv.Screen, area uv.Rectangle) {
	m.drawHeaderWith(scr, area, m.isCompact, true)
}

// drawTerminalHeader draws the compact header above a terminal that covers
// the whole window. The details panel cannot open there, so its keystroke
// is left out.
func (m *UI) drawTerminalHeader(scr uv.Screen, area uv.Rectangle) {
	m.drawHeaderWith(scr, area, true, false)
}

func (m *UI) drawHeaderWith(scr uv.Screen, area uv.Rectangle, compact, detailsToggle bool) {
	m.header.drawHeader(
		scr,
		area,
		m.session,
		compact,
		m.detailsOpen,
		detailsToggle,
		area.Dx(),
		m.lspErrorCount(),
		m.hyperCredits,
		m.usageForCurrentModel(),
		m.gitBranchLabel(),
		m.subAgentsRunning,
		m.backgroundJobs,
		m.currentContextWindow(),
	)
	var hovered, pressed image.Rectangle
	if m.detailsHintLit {
		hovered = m.header.hintArea
	}
	if m.chromePress.Lit() == chromeDetailsHint {
		pressed = m.header.hintArea
	}
	common.PaintPointer(scr, m.com.Styles, hovered, pressed)
}

// drawBackdropKeepCursor draws the backdrop and keeps its cursor, which
// the view shows while a docked terminal it does not cover lacks focus.
func (m *UI) drawBackdropKeepCursor(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	m.backdropCursor = m.drawBackdrop(scr, area)
	return m.backdropCursor
}

// drawLayers draws the interactive terminal and then the open dialogs over
// the backdrop. The cursor belongs to the front dialog, else to the terminal
// while it holds the keyboard, else to the focused view behind them.
func (m *UI) drawLayers(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	cur := m.backdropCursor
	if m.activeTerminal != nil {
		if terminalCur := m.drawTerminal(scr); m.terminalHasKeyboard() {
			cur = terminalCur
		}
	}
	if m.dialog.HasDialogs() {
		cur = m.dialog.Draw(scr, area)
	}
	return cur
}

// drawTerminal draws the interactive terminal docked in the chat column, or
// over the whole window below the compact header when there is no room.
func (m *UI) drawTerminal(scr uv.Screen) *tea.Cursor {
	view := m.activeTerminal.view
	view.SetFocused(m.terminalHasKeyboard())
	if m.layout.terminal.Dy() > 0 {
		return view.Draw(scr, m.layout.terminal)
	}
	headerArea, terminalArea := terminalFullWindowAreas(scr.Bounds())
	// The header row covers the backdrop drawn beneath the terminal.
	screen.ClearArea(scr, headerArea)
	m.drawTerminalHeader(scr, headerArea)
	return view.Draw(scr, terminalArea)
}

// drawBackdrop draws everything beneath the dialogs and returns the cursor
// to show when no dialog is open.
func (m *UI) drawBackdrop(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	layout := m.generateLayout(area.Dx(), area.Dy())

	if m.layout != layout {
		m.layout = layout
		m.updateSize()
	} else if m.state == uiChat && m.hasSession() {
		// Re-render pills on every draw so the box appears even when
		// the layout footprint hasn't changed (e.g. todos arrived
		// while the panel was collapsed). updateSize already calls
		// renderPills, but only when the layout actually differs;
		// this catches the steady-state case.
		m.renderPills()
	}

	if m.state == uiChat && m.hasSession() && !m.isCompact {
		m.updateSidebarScrollState()
	}

	// Clear the screen first. View reuses its canvas between frames, so
	// nothing may be drawn before this clear.
	screen.Clear(scr)

	switch m.state {
	case uiOnboarding:
		m.drawHeader(scr, layout.header)

		// NOTE: Onboarding flow will be rendered as dialogs below, but
		// positioned at the bottom left of the screen.

	case uiInitialize:
		m.drawHeader(scr, layout.header)

		main := uv.NewStyledString(m.initializeView())
		main.Draw(scr, layout.main)

	case uiLanding:
		m.drawHeader(scr, layout.header)
		main := uv.NewStyledString(m.landingView())
		main.Draw(scr, layout.main)
		m.drawPluginWidgets(scr, layout.promptWidgets, config.WidgetSlotAbovePrompt)

		if m.activeInline != nil {
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if collapsed, ok := m.collapsedInlineEditor(); ok {
				collapsed.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		} else {
			m.drawEditor(scr, layout.editor, scr.Bounds().Dx())
			m.inlineCursor = nil
		}

	case uiChat:
		if m.isCompact {
			m.drawHeader(scr, layout.header)
		} else {
			m.drawSidebar(scr, layout.sidebar)
		}

		m.chat.Draw(scr, layout.main)
		if layout.pills.Dy() > 0 && m.pillsView != "" {
			uv.NewStyledString(m.pillsView).Draw(scr, layout.pills)
			var pressed image.Rectangle
			if b := m.chromePress.Lit(); b > chromeDetailsHint {
				pressed = m.pillAreas[pillTarget(b-chromeDetailsHint)].Add(layout.pills.Min)
			}
			common.PaintPointer(scr, m.com.Styles, m.pillAreas[m.pillHover].Add(layout.pills.Min), pressed)
		}
		m.drawPluginWidgets(scr, layout.promptWidgets, config.WidgetSlotAbovePrompt)

		switch {
		case m.activeInline != nil:
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if collapsed, ok := m.collapsedInlineEditor(); ok {
				collapsed.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		default:
			editorWidth := scr.Bounds().Dx()
			if !m.isCompact {
				editorWidth -= layout.sidebar.Dx()
			}
			m.drawEditor(scr, layout.editor, editorWidth)
			m.inlineCursor = nil
		}

		// Draw details overlay in compact mode when open
		if m.isCompact && m.detailsOpen {
			m.drawSessionDetails(scr, layout.sessionDetails)
		}
	}

	isOnboarding := m.state == uiOnboarding

	// Add status and help layer
	m.status.SetHideHelp(isOnboarding)
	m.status.SetMode(m.mode, m.permModeCached())
	editorMode := ""
	if m.promptActive() {
		editorMode = m.prompt.ModeName()
	}
	m.status.SetEditorMode(editorMode)
	m.status.SetModeMenu(m.modeMenuAvailable(), m.dialog.ContainsDialog(dialog.ModeMenuID))
	m.status.Draw(scr, layout.status)
	m.drawPromptKeyHints(scr, layout.status)

	// Draw completions popup if open
	if rect, ok := m.completionsRect(); ok {
		uv.NewStyledString(m.completions.Render()).Draw(scr, rect)
		bar := m.completions.Scrollbar(m.com.Styles)
		if bar != "" {
			uv.NewStyledString(bar).Draw(scr, image.Rect(rect.Max.X-1, rect.Min.Y, rect.Max.X, rect.Max.Y))
		}
		common.PaintPointer(scr, m.com.Styles, m.completions.HoverRect().Add(rect.Min), m.completions.PressRect().Add(rect.Min))
		if bar != "" {
			m.completions.PaintGrip(scr, m.com.Styles, image.Pt(rect.Max.X-1, rect.Min.Y))
		}
	}

	// Debugging rendering (visually see when the tui rerenders)
	if os.Getenv("CRUSH_UI_DEBUG") == "true" {
		debugView := lipgloss.NewStyle().Background(lipgloss.ANSIColor(rand.Intn(256))).Width(4).Height(2)
		debug := uv.NewStyledString(debugView.String())
		debug.Draw(scr, image.Rectangle{
			Min: image.Pt(4, 1),
			Max: image.Pt(8, 3),
		})
	}

	switch m.focus {
	case uiFocusEditor:
		if m.layout.editor.Dy() <= 0 {
			// Don't show cursor if editor is not visible
			return nil
		}
		if m.detailsOpen && m.isCompact {
			// Don't show cursor if details overlay is open
			return nil
		}

		if m.activeInline != nil {
			return m.inlineEditorCursor()
		}

		if m.prompt.Focused() {
			if cur := m.prompt.Cursor(); cur != nil {
				cur.X++ // Adjust for app margins
				cur.Y += m.layout.editor.Min.Y + 1
				return cur
			}
		}
	}
	return nil
}

// completionsRect is where the completions popup is drawn, and whether it
// is shown: above the cursor, kept on screen.
func (m *UI) completionsRect() (image.Rectangle, bool) {
	if m.state == uiOnboarding || !m.completionsOpen || !m.completions.HasItems() {
		return image.Rectangle{}, false
	}
	w, h := m.completions.Size()
	x := m.completionsPositionStart.X
	y := m.completionsPositionStart.Y - h
	if x+w > m.width {
		x = m.width - w
	}
	x = max(0, x)
	y = max(0, y+1) // Offset for attachments row
	return image.Rect(x, y, x+w, y+h), true
}

// inlineEditorCursor places the cursor the active inline editor drew
// on screen, or returns nil when it falls outside the editor area, so a
// squeezed editor never shows its cursor on the help line or off screen.
func (m *UI) inlineEditorCursor() *tea.Cursor {
	cur := m.inlineCursor
	if cur == nil {
		return nil
	}
	editor := m.layout.editor
	if cur.X < 0 || cur.X >= editor.Dx() || cur.Y < 0 || cur.Y >= editor.Dy() {
		return nil
	}
	placed := *cur
	placed.X++               // Adjust for app margins
	placed.Y += editor.Min.Y // Inline editor draws from area top
	return &placed
}

// mouseMode determines the Bubble Tea mouse reporting mode to request. When
// mouse support is disabled via configuration, no mouse mode is requested so
// the terminal emulator (or tmux) can handle text selection, copy/paste, and
// scrolling natively. Otherwise every motion is reported, so that what is
// under the pointer lights up; motion over nothing that reacts to it serves
// the last frame again.
func mouseMode(enabled bool) tea.MouseMode {
	if !enabled {
		return tea.MouseModeNone
	}
	return tea.MouseModeAllMotion
}

// View renders the UI model's view.
func (m *UI) View() tea.View {
	var v tea.View
	v.AltScreen = true
	if !m.isTransparent {
		v.BackgroundColor = m.com.Styles.Background
	}
	v.MouseMode = mouseMode(m.mouseEnabled)
	v.ReportFocus = m.caps.ReportFocusEvents
	v.WindowTitle = "crush " + home.Short(m.com.Workspace.WorkingDir())
	// The mode menu reads its number keys by where they sit, so it works on
	// any keyboard layout. Terminals that support it report that only while
	// asked, and only for keys sent as escape codes, so the menu asks for
	// every key that way while it is open.
	if m.frontModeMenu() != nil {
		v.KeyboardEnhancements = tea.KeyboardEnhancements{
			ReportAlternateKeys:        true,
			ReportAllKeysAsEscapeCodes: true,
			ReportAssociatedText:       true,
		}
	}

	// Fold the transcript to the verbosity setting before the frame key
	// is taken, so the key covers the folded items.
	m.chat.SyncVerbosity()
	if still, ok := m.stillFrame(); ok {
		v.Content, v.Cursor = still.content, still.cursor
		m.applyTerminalStatus(&v)
		v.Images = m.viewImages()
		return v
	}

	key, cacheable := m.currentFrameKey()
	if cacheable {
		if content, cursor, ok := m.frames.get(key); ok {
			v.Content = content
			v.Cursor = cursor
			m.served = servedFrame{content, cursor, m.width, m.height}
			m.applyTerminalStatus(&v)
			v.Images = m.viewImages()
			return v
		}
	}

	var layers func(uv.Screen, uv.Rectangle) *tea.Cursor
	if m.dialog.HasDialogs() || m.activeTerminal != nil {
		layers = m.drawLayers
	}
	content, cursor := m.renderer.frame(m.width, m.height, m.dialogMotionOnly, m.drawBackdropKeepCursor, layers)
	m.dialogMotionOnly = false
	v.Content, v.Cursor = content, cursor
	m.served = servedFrame{content, cursor, m.width, m.height}
	if cacheable {
		m.storeFrame(key, content, v.Cursor)
	}
	m.applyTerminalStatus(&v)
	v.Images = m.viewImages()

	return v
}

// applyTerminalStatus attaches the program status, how to resume Crush, and
// the terminal progress bar while the agent is busy. Kept outside the frame
// cache so the randomized progress value stays fresh.
func (m *UI) applyTerminalStatus(v *tea.View) {
	v.ProgramStatus = m.programStatus()
	v.ProgramResume = m.programResume()
	if m.progressBarEnabled && m.sendProgressBar && m.isAgentBusy() {
		// HACK: use a random percentage to prevent ghostty from hiding it
		// after a timeout.
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, rand.Intn(100))
	}
}

// attachmentsKeymap returns the keys the attachment chips react to.
func attachmentsKeymap(km KeyMap) attachments.Keymap {
	return attachments.Keymap{
		DeleteMode: km.Editor.AttachmentDeleteMode,
		DeleteAll:  km.Editor.DeleteAllAttachments,
		Escape:     km.Editor.Escape,
		Focus:      km.Editor.FocusAttachments,
		Left:       km.Editor.AttachmentLeft,
		Right:      km.Editor.AttachmentRight,
		Remove:     km.Editor.RemoveAttachment,
	}
}

// attachmentsHelp returns the keys that work while the keyboard is on the
// attachment chips.
func (m *UI) attachmentsHelp() []key.Binding {
	back := m.keyMap.Editor.Escape
	back.SetHelp("esc", "back to typing")
	return []key.Binding{
		m.keyMap.Editor.AttachmentLeft,
		m.keyMap.Editor.OpenAttachment,
		m.keyMap.Editor.RemoveAttachment,
		back,
	}
}

// ShortHelp implements [help.KeyMap].
func (m *UI) ShortHelp() []key.Binding {
	// The mode menu has no help line of its own: the status bar under it
	// shows its keys.
	if menu := m.frontModeMenu(); menu != nil {
		return menu.ShortHelp()
	}

	var binds []key.Binding
	k := &m.keyMap

	// While the interactive terminal holds focus, its controls are the only
	// ones that matter.
	if m.terminalHasKeyboard() {
		return m.terminalHints()
	}

	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		if m.focus == uiFocusEditor {
			return m.activeInline.ShortHelp()
		}
		return []key.Binding{
			m.inlineFocusHelp(),
			k.Chat.UpDown,
			k.Chat.PageUp,
			k.Chat.PageDown,
		}
	}

	if m.focus == uiFocusEditor && m.attachments.Focused() {
		return m.attachmentsHelp()
	}

	tab := k.Tab
	commands := k.Commands
	if m.focus == uiFocusEditor && m.prompt.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
	case uiChat:
		if m.focus == uiFocusMain && m.chat.SelectedQueued() != nil {
			binds = append(binds, k.Chat.CancelQueued)
		}
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() {
			cancelBinding := k.Chat.Cancel
			if m.promptOwnsEscape() {
				cancelBinding.SetHelp("esc", "normal mode")
			} else if m.isCanceling {
				cancelBinding.SetHelp("esc", "press again to cancel")
			} else if m.promptQueue.ServerQueued() {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, cancelBinding)
		}

		m.setTabHelp(&tab)

		binds = append(
			binds,
			tab,
			k.ShiftTab,
			commands,
			k.Models,
		)

		if m.canToggleSidebar() {
			binds = append(binds, k.Chat.ToggleSidebar)
		}

		switch m.focus {
		case uiFocusEditor:
			binds = append(
				binds,
				k.Editor.Newline,
			)
		case uiFocusSidebar:
			binds = append(
				binds,
				k.Chat.UpDown,
				k.Chat.FocusChat,
			)
		case uiFocusMain:
			binds = append(
				binds,
				k.Chat.UpDown,
				k.Chat.UpDownOneItem,
				k.Chat.PageUp,
				k.Chat.PageDown,
				k.Chat.Copy,
			)
		}
	default:
		// TODO: other states
		// if m.session == nil {
		// no session selected
		binds = append(binds,
			k.Tab,
			commands,
			k.ShiftTab,
			k.Models,
			k.Editor.Newline,
		)
	}

	binds = append(
		binds,
		k.Quit,
		k.Help,
	)

	return binds
}

// setTabHelp labels tab for where it moves the focus. From the editor it
// selects the last queued message while any wait, which x then cancels.
func (m *UI) setTabHelp(tab *key.Binding) {
	switch {
	case m.focus != uiFocusEditor:
		tab.SetHelp("tab", "focus editor")
	case m.activeTerminal != nil && !m.activeTerminal.fullscreen:
		// A docked terminal sits between the editor and the chat in the
		// focus ring.
		tab.SetHelp("tab", "focus terminal")
	case m.chat.HasQueued():
		tab.SetHelp("tab", "select queued")
	default:
		tab.SetHelp("tab", "focus chat")
	}
}

// FullHelp implements [help.KeyMap].
func (m *UI) FullHelp() [][]key.Binding {
	// While the interactive terminal holds focus, its controls are the only
	// ones that matter.
	if m.terminalHasKeyboard() {
		return [][]key.Binding{m.terminalHints()}
	}
	if menu := m.frontModeMenu(); menu != nil {
		return menu.FullHelp()
	}

	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		if m.focus == uiFocusEditor {
			return [][]key.Binding{m.activeInline.ShortHelp()}
		}
		return [][]key.Binding{
			{m.inlineFocusHelp()},
			{
				m.keyMap.Chat.UpDown,
				m.keyMap.Chat.UpDownOneItem,
				m.keyMap.Chat.PageUp,
				m.keyMap.Chat.PageDown,
			},
			{
				m.keyMap.Chat.HalfPageUp,
				m.keyMap.Chat.HalfPageDown,
				m.keyMap.Chat.Home,
				m.keyMap.Chat.End,
			},
		}
	}

	if m.focus == uiFocusEditor && m.attachments.Focused() {
		return [][]key.Binding{m.attachmentsHelp()}
	}

	var binds [][]key.Binding
	k := &m.keyMap
	help := k.Help
	help.SetHelp("ctrl+g", "less")
	hasAttachments := len(m.attachments.List()) > 0
	hasSession := m.hasSession()
	commands := k.Commands
	if m.focus == uiFocusEditor && m.prompt.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
	case uiChat:
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() {
			cancelBinding := k.Chat.Cancel
			if m.promptOwnsEscape() {
				cancelBinding.SetHelp("esc", "normal mode")
			} else if m.isCanceling {
				cancelBinding.SetHelp("esc", "press again to cancel")
			} else if m.promptQueue.ServerQueued() {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, []key.Binding{cancelBinding})
		}

		mainBinds := []key.Binding{}
		tab := k.Tab
		m.setTabHelp(&tab)

		mainBinds = append(
			mainBinds,
			tab,
			k.ShiftTab,
			k.ModeMenu,
			commands,
			k.Models,
			k.Sessions,
			k.ToggleYolo,
		)
		if hasSession {
			mainBinds = append(mainBinds, k.Chat.NewSession, k.Chat.EndFollow)
		}
		if m.canToggleSidebar() {
			mainBinds = append(mainBinds, k.Chat.ToggleSidebar)
		}

		binds = append(binds, mainBinds)

		switch m.focus {
		case uiFocusEditor:
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
				k.Editor.PasteText,
				k.Editor.SelectAll,
				k.Editor.CopySelection,
				k.Editor.CutSelection,
			}
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.AddImage, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.FocusAttachments,
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		case uiFocusSidebar:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
				},
				[]key.Binding{
					k.Chat.FocusChat,
				},
				[]key.Binding{
					k.Chat.Home,
					k.Chat.End,
				},
			)
		case uiFocusMain:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
					k.Chat.UpDownOneItem,
					k.Chat.PageUp,
					k.Chat.PageDown,
				},
				[]key.Binding{
					k.Chat.HalfPageUp,
					k.Chat.HalfPageDown,
					k.Chat.Home,
					k.Chat.End,
					k.Chat.EndFollow,
					k.Chat.FocusSidebar,
				},
				[]key.Binding{
					k.Chat.Copy,
					k.Chat.ClearHighlight,
				},
			)
			if m.chat.SelectedQueued() != nil {
				binds = append(binds, []key.Binding{k.Chat.CancelQueued})
			}
		}
	default:
		if m.session == nil {
			// no session selected
			binds = append(
				binds,
				[]key.Binding{
					k.ShiftTab,
					k.ModeMenu,
					commands,
					k.Models,
					k.Sessions,
					k.ToggleYolo,
				},
			)
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
				k.Editor.PasteText,
				k.Editor.SelectAll,
				k.Editor.CopySelection,
				k.Editor.CutSelection,
			}
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.AddImage, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.FocusAttachments,
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		}
	}

	binds = append(
		binds,
		[]key.Binding{
			help,
			k.Quit,
		},
	)

	return binds
}

// inlineFocusHelp returns the Tab binding used to restore a blurred inline
// editor. Collapsible editors provide context-specific wording.
func (m *UI) inlineFocusHelp() key.Binding {
	tab := m.keyMap.Tab
	description := "focus editor"
	if collapsed, ok := m.activeInline.(dialog.CollapsibleInlineEditor); ok {
		description = collapsed.CollapsedHelp()
	}
	tab.SetHelp("tab", description)
	return tab
}

// attachmentsLimitReached reports whether the current model's attachment
// limit is already exhausted by the pending attachments.
func (m *UI) attachmentsLimitReached() bool {
	max := m.currentModelMaxAttachments()
	return max > 0 && len(m.attachments.List()) >= max
}

// toggleCompactMode toggles compact mode between uiChat and uiChatCompact states.
func (m *UI) toggleCompactMode() tea.Cmd {
	m.forceCompactMode = !m.forceCompactMode

	err := m.com.Workspace.SetCompactMode(config.ScopeGlobal, m.forceCompactMode)
	if err != nil {
		return util.ReportError(err)
	}

	var cmds []tea.Cmd
	if m.forceCompactMode && m.focus == uiFocusSidebar {
		// The sidebar is going away, so focus the editor again to keep key
		// events routed somewhere useful.
		m.sidebarScrollbarVisible = false
		if m.activeInline != nil {
			m.focusActiveInline(uiFocusEditor)
		} else {
			m.focus = uiFocusEditor
			cmds = append(cmds, m.prompt.Focus())
		}
	}

	m.updateLayoutAndSize()

	return tea.Batch(cmds...)
}

// canToggleSidebar reports whether the sidebar can be shown right now, i.e.
// a chat session is active and the terminal is large enough for the full
// layout.
func (m *UI) canToggleSidebar() bool {
	return m.state == uiChat && m.hasSession() &&
		m.width >= compactModeWidthBreakpoint &&
		m.height >= compactModeHeightBreakpoint
}

// updateLayoutAndSize updates the layout and sizes of UI components.
func (m *UI) updateLayoutAndSize() {
	// Determine if we should be in compact mode
	if m.state == uiChat {
		if m.forceCompactMode {
			m.isCompact = true
		} else if m.width < compactModeWidthBreakpoint || m.height < compactModeHeightBreakpoint {
			m.isCompact = true
		} else {
			m.isCompact = false
		}
	}

	// First pass sizes components from their current heights.
	previousInlineHeight := -1
	if m.activeInline != nil {
		previousInlineHeight = m.activeInline.Height(m.editorContentWidth())
	}
	m.layout = m.generateLayout(m.width, m.height)
	prevHeight := m.prompt.Height()
	m.updateSize()

	// SetWidth can change textarea or inline-editor height due to soft-wrap
	// recalculation. If that happens, reconcile once with the new height.
	inlineHeightChanged := m.activeInline != nil &&
		m.activeInline.Height(m.editorContentWidth()) != previousInlineHeight
	if m.prompt.Height() != prevHeight || inlineHeightChanged {
		m.layout = m.generateLayout(m.width, m.height)
		m.updateSize()
	}

	// Agent-driven terminals read the whole screen, so they keep their
	// ghost fullscreen size as the window and panel change.
	m.syncAgentTerminalSize()

	// Keep an open mode menu over the badge it opened from.
	if m.dialog != nil {
		if menu, ok := m.dialog.Dialog(dialog.ModeMenuID).(*dialog.ModeMenu); ok {
			menu.SetAnchor(m.modeMenuAnchor())
		}
	}
}

// handleTextareaHeightChange checks whether the textarea height changed and,
// if so, recalculates the layout. When the chat is in follow mode it keeps
// the view scrolled to the bottom. The returned command, if non-nil, must be
// batched by the caller.
func (m *UI) handleTextareaHeightChange(prevHeight int) tea.Cmd {
	if m.prompt.Height() == prevHeight {
		return nil
	}
	m.updateLayoutAndSize()
	if m.state == uiChat && m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	return nil
}

// updateTextarea updates the textarea for msg and then reconciles layout if
// the textarea height changed as a result.
func (m *UI) updateTextarea(msg tea.Msg) tea.Cmd {
	return m.updateTextareaWithPrevHeight(msg, m.prompt.Height())
}

// textareaArea is where the textarea is drawn inside layout.editor, below
// the attachment previews and the attachments row. renderEditorView always
// reserves that row (an empty line when there are none), so the textarea
// starts at least one row lower.
func (m *UI) textareaArea() image.Rectangle {
	origin := image.Pt(m.layout.editor.Min.X, m.layout.editor.Min.Y+1)
	return image.Rectangle{Min: origin, Max: origin.Add(image.Pt(m.layout.editor.Dx(), m.prompt.Height()))}
}

// forwardMouseToTextarea forwards a mouse event to the textarea with
// coordinates translated into the textarea's local space. It reports whether
// the event landed within the textarea's rendered region and was forwarded.
func (m *UI) forwardMouseToTextarea(msg tea.MouseMsg) (bool, tea.Cmd) {
	mouse := msg.Mouse()
	area := m.textareaArea()
	origin := area.Min
	if !image.Pt(mouse.X, mouse.Y).In(area) {
		return false, nil
	}

	rel := tea.Mouse{
		X:      mouse.X - origin.X,
		Y:      mouse.Y - origin.Y,
		Button: mouse.Button,
		Mod:    mouse.Mod,
	}

	switch msg.(type) {
	case tea.MouseClickMsg:
		m.textareaMouseSelecting = true
		_, cmd := m.prompt.Update(tea.MouseClickMsg(rel))
		m.syncCompletionsToCursor()
		return true, cmd
	case tea.MouseMotionMsg:
		if !m.textareaMouseSelecting {
			return true, nil
		}
		_, cmd := m.prompt.Update(tea.MouseMotionMsg(rel))
		m.syncCompletionsToCursor()
		return true, cmd
	case tea.MouseReleaseMsg:
		m.textareaMouseSelecting = false
		_, cmd := m.prompt.Update(tea.MouseReleaseMsg(rel))
		return true, cmd
	default:
		return false, nil
	}
}

// scrollTextarea scrolls the prompt, down when lines is positive, if its
// text is taller than it, and reports whether it is. The prompt is joy's
// editor, which scrolls the wheel at its own pace: it gets one wheel turn.
func (m *UI) scrollTextarea(lines int) bool {
	rows, _ := m.prompt.SoftwrappedDimensions()
	if lines == 0 || rows <= m.prompt.Height() {
		return false
	}
	button := tea.MouseWheelDown
	if lines < 0 {
		button = tea.MouseWheelUp
	}
	_, _ = m.prompt.Update(tea.MouseWheelMsg{Button: button})
	m.syncCompletionsToCursor()
	return true
}

// updateTextareaWithPrevHeight is for cases when the height of the layout may
// have changed.
//
// Particularly, it's for cases where the textarea changes before
// textarea.Update is called (for example, SetValue, Reset, and InsertRune). We
// pass the height from before those changes took place so we can compare
// "before" vs "after" sizing and recalculate the layout if the textarea grew
// or shrank.
func (m *UI) updateTextareaWithPrevHeight(msg tea.Msg, prevHeight int) tea.Cmd {
	ta, cmd := m.prompt.Update(msg)
	m.prompt = ta
	return tea.Batch(cmd, m.handleTextareaHeightChange(prevHeight))
}

// updateSize updates the sizes of UI components based on the current layout.
func (m *UI) updateSize() {
	m.invalidateFrames()

	// Set status width
	m.status.SetWidth(m.layout.status.Dx())

	m.chat.SetSize(m.layout.main.Dx(), m.layout.main.Dy())
	m.prompt.SetWidth(m.layout.editor.Dx())
	if resizable, ok := m.activeInline.(dialog.ResizableInlineEditor); ok {
		resizable.SetWidth(m.layout.editor.Dx())
	}
	m.renderPills()

	// Handle different app states
	switch m.state {
	case uiChat:
		if !m.isCompact {
			m.cacheSidebarLogo(m.layout.sidebar.Dx())
		}
	}
}

// generateLayout calculates the layout rectangles for all UI components based
// on the current UI state and terminal dimensions.
func (m *UI) generateLayout(w, h int) uiLayout {
	// The screen area we're working with
	area := image.Rect(0, 0, w, h)

	// The help height
	helpHeight := 1
	// The editor height: textarea height + margin for attachments and bottom spacing.
	// When an inline editor is active, use its height instead.
	editorHeight := m.prompt.Height() + editorHeightMargin
	if m.activeInline != nil {
		// The editor content width depends only on terminal width
		// and layout (not on editor height), so passing the current
		// frame's width to Height() keeps layout in sync with the
		// width Draw will use, preventing flicker during fast resize.
		editorWidth := m.editorContentWidth()
		if collapsed, ok := m.collapsedInlineEditor(); ok {
			editorHeight = collapsed.CollapsedHeight() + 1
		} else {
			editorHeight = m.activeInline.Height(editorWidth)
		}
	}
	// The sidebar width
	sidebarWidth := 32
	// The header height
	const landingHeaderHeight = 4

	var helpKeyMap help.KeyMap = m
	if m.status != nil && m.status.ShowingAll() {
		for _, row := range helpKeyMap.FullHelp() {
			helpHeight = max(helpHeight, len(row))
		}
	}

	// Add app margins
	var appRect, helpRect image.Rectangle
	layout.Vertical(
		layout.Len(area.Dy()-helpHeight),
		layout.Fill(1),
	).Split(area).Assign(&appRect, &helpRect)
	appRect.Min.Y += 1
	appRect.Max.Y -= 1
	helpRect.Min.Y -= 1
	appRect.Min.X += 1
	appRect.Max.X -= 1

	if slices.Contains([]uiState{uiOnboarding, uiInitialize, uiLanding}, m.state) {
		// extra padding on left and right for these states
		appRect.Min.X += 1
		appRect.Max.X -= 1
	}

	uiLayout := uiLayout{
		area:   area,
		status: helpRect,
	}

	// Handle different app states
	switch m.state {
	case uiOnboarding, uiInitialize:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// help

		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		uiLayout.header = headerRect
		uiLayout.main = mainRect

	case uiLanding:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// editor
		// ------
		// help
		// The blank row above the header is the first thing a short
		// terminal gives up, before any landing content, and only when
		// the full landing layout does not fit without it.
		mainRows := appRect.Dy() - landingHeaderHeight - editorHeight
		widgetRows := m.pluginSlotHeight(config.WidgetSlotAbovePrompt, mainRows)
		mainRows -= widgetRows
		modelRows := lipgloss.Height(m.modelInfo(appRect.Dx()))
		if appRect.Min.Y > area.Min.Y && mainRows < landingFullHeight(modelRows) {
			appRect.Min.Y--
		}
		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		var editorRect image.Rectangle
		editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), 0)
		layout.Vertical(
			layout.Len(mainRect.Dy()-editorHeight),
			layout.Fill(1),
		).Split(mainRect).Assign(&mainRect, &editorRect)
		// Remove extra padding from editor (but keep it for header and main)
		editorRect.Min.X -= 1
		editorRect.Max.X += 1
		if widgetRows > 0 {
			// Widgets line up with the editor rather than the padded main.
			uiLayout.promptWidgets = carveBottom(&mainRect, widgetRows)
			uiLayout.promptWidgets.Min.X = editorRect.Min.X
			uiLayout.promptWidgets.Max.X = editorRect.Max.X
		}
		uiLayout.header = headerRect
		uiLayout.main = mainRect
		uiLayout.editor = editorRect

	case uiChat:
		if m.isCompact {
			// Layout
			//
			// compact-header
			// ------
			// main
			// ------
			// editor
			// ------
			// help
			const compactHeaderHeight = 1
			var headerRect, mainRect image.Rectangle
			layout.Vertical(
				layout.Len(compactHeaderHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&headerRect, &mainRect)
			detailsHeight := min(sessionDetailsMaxHeight, area.Dy()-1) // One row for the header
			var sessionDetailsArea image.Rectangle
			layout.Vertical(
				layout.Len(detailsHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&sessionDetailsArea, new(image.Rectangle))
			uiLayout.sessionDetails = sessionDetailsArea
			uiLayout.sessionDetails.Min.Y += compactHeaderHeight // adjust for header
			// Add one line gap between header and main content
			mainRect.Min.Y += 1
			var editorRect image.Rectangle
			editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), inlineChatReserve)
			layout.Vertical(
				layout.Len(mainRect.Dy()-editorHeight),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			uiLayout.promptWidgets = m.carvePromptWidgets(&mainRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.header = headerRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main, without inverting a main pane
			// the editor already squeezed to nothing.
			uiLayout.main.Max.Y = max(uiLayout.main.Min.Y, uiLayout.main.Max.Y-1)
			uiLayout.editor = editorRect
			m.dockTerminal(&uiLayout, pillsHeight)
		} else {
			// Layout
			//
			// ------|---
			// main  |
			// ------| side
			// editor|
			// ------|
			// help  |

			var mainRect, sideRect image.Rectangle
			layout.Horizontal(
				layout.Len(appRect.Dx()-sidebarWidth),
				layout.Fill(1),
			).Split(appRect).Assign(&mainRect, &sideRect)
			sideRect.Max.Y = helpRect.Max.Y - 1
			uiLayout.status.Max.X = mainRect.Max.X
			// Add padding left
			sideRect.Min.X += 1
			var editorRect image.Rectangle
			editorHeight := m.fitInlineEditorHeight(editorHeight, mainRect.Dy(), inlineChatReserve)
			layout.Vertical(
				layout.Len(mainRect.Dy()-editorHeight),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			uiLayout.promptWidgets = m.carvePromptWidgets(&mainRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.sidebar = sideRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main, without inverting a main pane
			// the editor already squeezed to nothing.
			uiLayout.main.Max.Y = max(uiLayout.main.Min.Y, uiLayout.main.Max.Y-1)
			uiLayout.editor = editorRect
			m.dockTerminal(&uiLayout, pillsHeight)
		}
	}

	return uiLayout
}

const (
	// inlineChatReserve is the height kept for the chat above an inline
	// editor: two rows of messages plus the chat's bottom margin.
	inlineChatReserve = 3
	// inlineEditorMinHeight is the height an inline editor keeps before
	// it gives up rows to the chat reserve, so a question stays usable
	// on a very short terminal.
	inlineEditorMinHeight = 3
)

// fitInlineEditorHeight caps the height of an active inline editor so it
// never claims more than the space it shares with the pane above it. An
// editor that fits keeps its full height. One that does not has to scroll
// anyway, so the pane keeps reserve rows while the editor still has
// inlineEditorMinHeight; below that the editor wins, but never more than
// avail. The textarea is sized by its own limits and passes through
// unchanged.
func (m *UI) fitInlineEditorHeight(editorHeight, avail, reserve int) int {
	if m.activeInline == nil {
		return editorHeight
	}
	avail = max(0, avail)
	if editorHeight <= avail {
		return max(0, editorHeight)
	}
	limit := max(avail-reserve, min(avail, inlineEditorMinHeight))
	return max(0, min(editorHeight, limit))
}

// Docked interactive terminal sizing. The panel shares the chat column
// instead of covering the whole window, so it must stay small enough that a
// usable slice of chat remains visible above it.
const (
	// terminalDockMaxContentRows caps the docked emulator height so the
	// terminal never dominates the chat column.
	terminalDockMaxContentRows = 16
	// terminalDockChrome is the vertical space the panel spends on its
	// border and header around the emulator.
	terminalDockChrome = 3
	// terminalDockMinChatRows keeps a usable slice of chat visible above
	// the docked terminal; below this the terminal falls back to a
	// full-window overlay.
	terminalDockMinChatRows = 4
	// terminalHeaderRows is the compact header kept above a terminal that
	// covers the whole window.
	terminalHeaderRows = 1
	// terminalFullWindowChrome is the vertical space a full-window
	// terminal spends on the header row, its border, and its own header.
	terminalFullWindowChrome = terminalHeaderRows + terminalDockChrome
)

// terminalDockPanelHeight returns the docked terminal panel height (chrome
// included) for a chat column of the given height, or 0 when there is not
// enough room to keep a usable chat visible above the panel.
func terminalDockPanelHeight(avail int) int {
	content := min(terminalDockMaxContentRows, max(shell.MinInteractiveRows, avail/2-terminalDockChrome))
	panel := content + terminalDockChrome
	if avail-panel < terminalDockMinChatRows {
		return 0
	}
	return panel
}

// terminalFullWindowAreas splits the window for a terminal that covers it:
// the compact header row on top, the terminal below.
func terminalFullWindowAreas(area image.Rectangle) (header, terminal image.Rectangle) {
	layout.Vertical(
		layout.Len(terminalHeaderRows),
		layout.Fill(1),
	).Split(area).Assign(&header, &terminal)
	return header, terminal
}

// dockTerminal docks the interactive terminal at the bottom of the chat
// column. With no pills below it, the panel also takes the chat's bottom
// margin so it sits right above the editor.
func (m *UI) dockTerminal(l *uiLayout, pillsHeight int) {
	if m.activeTerminal == nil || m.activeTerminal.fullscreen {
		return
	}
	main := l.main
	if pillsHeight == 0 {
		main.Max.Y++
	}
	chat, terminal := dockTerminalPanel(main)
	if terminal.Empty() {
		return
	}
	l.main, l.terminal = chat, terminal
}

// dockTerminalPanel splits main (the chat column) to reserve a docked
// interactive terminal panel at its bottom. When main is too short to leave
// a usable chat above the panel it returns the original main and a zero
// rect; the terminal then draws as a full-window overlay.
func dockTerminalPanel(main image.Rectangle) (image.Rectangle, image.Rectangle) {
	panel := terminalDockPanelHeight(main.Dy())
	if panel <= 0 {
		return main, image.Rectangle{}
	}
	var chat, terminal image.Rectangle
	layout.Vertical(
		layout.Len(main.Dy()-panel),
		layout.Fill(1),
	).Split(main).Assign(&chat, &terminal)
	return chat, terminal
}

// uiLayout defines the positioning of UI elements.
type uiLayout struct {
	// area is the overall available area.
	area uv.Rectangle

	// header is the header shown in special cases
	// e.x when the sidebar is collapsed
	// or when in the landing page
	// or in init/config
	header uv.Rectangle

	// main is the area for the main pane. (e.x chat, configure, landing)
	main uv.Rectangle

	// terminal is the area for the docked interactive terminal panel.
	// Empty when no terminal is docked; the terminal then draws as a
	// full-window overlay instead.
	terminal uv.Rectangle

	// pills is the area for the pills panel.
	pills uv.Rectangle

	// promptWidgets is the area for plugin widgets, directly above the
	// editor. It is empty unless a plugin declares a widget that fits.
	promptWidgets uv.Rectangle

	// editor is the area for the editor pane.
	editor uv.Rectangle

	// sidebar is the area for the sidebar.
	sidebar uv.Rectangle

	// status is the area for the status view.
	status uv.Rectangle

	// session details is the area for the session details overlay in compact mode.
	sessionDetails uv.Rectangle
}

func (m *UI) openEditor(value string) tea.Cmd {
	tmpfile, err := os.CreateTemp("", "msg_*.md")
	if err != nil {
		return util.ReportError(err)
	}
	tmpPath := tmpfile.Name()
	defer tmpfile.Close() //nolint:errcheck
	if _, err := tmpfile.WriteString(value); err != nil {
		return util.ReportError(err)
	}
	cmd, err := editor.Command(
		"crush",
		tmpPath,
		editor.AtPosition(
			m.prompt.Line()+1,
			m.prompt.Column()+1,
		),
	)
	if err != nil {
		return util.ReportError(err)
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer func() {
			_ = os.Remove(tmpPath)
		}()

		if err != nil {
			return util.ReportError(err)
		}
		return editorFileMsg(tmpPath)
	})
}

// editorFileMsg reads the file the external editor was supposed to write and
// turns it into the message that replaces the composer text. An emptied buffer
// yields an empty Text, which clears the composer just like deleting every
// character in-app does.
func editorFileMsg(path string) tea.Msg {
	content, err := os.ReadFile(path)
	if err != nil {
		return util.ReportError(err)
	}
	return openEditorMsg{
		Text: strings.TrimSpace(string(content)),
	}
}

// setPermissionMode writes mode to the workspace and through the
// permission-mode cache (no re-probe needed), then refreshes the editor
// prompt. Every permission-mode write goes through here, so the cache is
// never left trailing the workspace.
func (m *UI) setPermissionMode(mode permission.PermissionMode) {
	m.com.Workspace.PermissionSetMode(mode)
	m.permModeCache.set(mode)
	// Supersede any in-flight busy/permission probe: its result carries the
	// old generation and would otherwise overwrite the value we just wrote.
	// Bump the generation (rather than invalidateBusyCaches, which would
	// clear the fresh value) so applyBusyState's guard discards and
	// re-dispatches the stale probe.
	m.busyFetchGen++
	m.setEditorPrompt(mode)
}

// setYolo turns YOLO on or off. Turning it off goes all the way back to
// normal, so a sysadmin session that declines YOLO really does get its
// prompts back rather than landing one rung down.
func (m *UI) setYolo(on bool) {
	mode := permission.PermissionModeNormal
	if on {
		mode = permission.PermissionModeYolo
	}
	m.setPermissionMode(mode)
}

// toggleMode flips the permission mode between target and Normal. It reports
// whether target is now the active mode.
func (m *UI) toggleMode(target permission.PermissionMode) (enabled bool) {
	mode := permission.PermissionModeNormal
	if m.com.Workspace.PermissionMode() != target {
		mode = target
		enabled = true
	}
	m.setPermissionMode(mode)
	return enabled
}

// permissionModes is the permission axis in cycle order: ask about anything
// unusual, let a classifier decide, refuse dangerous commands outright, then
// refuse nothing.
var permissionModes = []permission.PermissionMode{
	permission.PermissionModeNormal,
	permission.PermissionModeAuto,
	permission.PermissionModeYolo,
	permission.PermissionModeSysadmin,
}

// cyclePermissionMode advances the permission axis and reports the mode it
// landed on. It knows nothing about which agent serves the turn, so the two
// axes stay independent: planning under a classifier is a real state, and
// walking the axis must not interrupt it.
func (m *UI) cyclePermissionMode() permission.PermissionMode {
	current := m.com.Workspace.PermissionMode()
	next := permissionModes[0]
	for i, mode := range permissionModes {
		if mode == current {
			next = permissionModes[(i+1)%len(permissionModes)]
			break
		}
	}
	m.setPermissionMode(next)
	return next
}

// permissionModeBanner announces the rung the axis landed on. Normal needs no
// badge, because nothing unusual is running.
func permissionModeBanner(mode permission.PermissionMode) tea.Cmd {
	switch mode {
	case permission.PermissionModeAuto:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeAuto, Msg: autoModeBannerMsg})
	case permission.PermissionModeYolo:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg})
	case permission.PermissionModeSysadmin:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeSysadmin, Msg: sysadminModeBannerMsg})
	default:
		return util.ReportInfo("Permission mode: " + permissionModeName(mode))
	}
}

// permissionModeName is the human-readable name for a permission mode.
func permissionModeName(mode permission.PermissionMode) string {
	switch mode {
	case permission.PermissionModeAuto:
		return "auto"
	case permission.PermissionModeYolo:
		return "yolo"
	case permission.PermissionModeSysadmin:
		return "sysadmin"
	default:
		return "normal"
	}
}

// toggleModeAndReport flips the permission mode and announces where it
// landed. Reaching a mode from the command palette shows the same badge
// banner as reaching it from the Shift+Tab cycle, so one mode does not
// announce itself two different ways depending on the road in. Dropping
// back to normal is ordinary news and reads as such: it names the mode
// rather than saying "disabled", which is a lie when the toggle landed
// somewhere rather than switching something off.
func (m *UI) toggleModeAndReport(target permission.PermissionMode) tea.Cmd {
	if !m.toggleMode(target) {
		return util.ReportInfo("Permission mode: " + permissionModeName(permission.PermissionModeNormal))
	}
	return permissionModeBanner(target)
}

// setEditorPrompt configures the textarea prompt function based on the current
// permission mode, or whether plan or bang mode is enabled.
func (m *UI) setEditorPrompt(mode permission.PermissionMode) {
	if m.bangMode {
		m.prompt.SetPromptFunc(4, m.bangPromptFunc)
		return
	}
	if m.mode == uiInputModePlan {
		m.prompt.SetPromptFunc(4, m.planPromptFunc)
		return
	}
	switch mode {
	case permission.PermissionModeSysadmin:
		m.prompt.SetPromptFunc(4, m.sysadminPromptFunc)
	case permission.PermissionModeYolo:
		m.prompt.SetPromptFunc(4, m.yoloPromptFunc)
	default:
		m.prompt.SetPromptFunc(4, m.normalPromptFunc)
	}
}

// normalPromptFunc returns the normal editor prompt style ("> " on the
// first line, "::: " on subsequent lines).
func (m *UI) normalPromptFunc(info PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptNormalIconFocused.Render()
		}
		return "::: "
	}
	if info.Focused {
		return t.Editor.PromptNormalFocused.Render()
	}
	return t.Editor.PromptNormalBlurred.Render()
}

// planPromptFunc marks planning with a badge beside the editor.
func (m *UI) planPromptFunc(info PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptPlanIconFocused.Render()
		}
		return t.Editor.PromptPlanIconBlurred.Render()
	}
	if info.Focused {
		return t.Editor.PromptPlanDotsFocused.Render()
	}
	return t.Editor.PromptPlanDotsBlurred.Render()
}

// yoloPromptFunc returns the yolo mode editor prompt style with warning icon
// and colored dots.
func (m *UI) yoloPromptFunc(info PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptYoloIconFocused.Render()
		} else {
			return t.Editor.PromptYoloIconBlurred.Render()
		}
	}
	if info.Focused {
		return t.Editor.PromptYoloDotsFocused.Render()
	}
	return t.Editor.PromptYoloDotsBlurred.Render()
}

// bangPromptFunc returns the bang mode editor prompt style with Turtle-colored
// icon and dots.
func (m *UI) bangPromptFunc(info PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptBangIconFocused.Render()
		}
		return t.Editor.PromptBangIconBlurred.Render()
	}
	if info.Focused {
		return t.Editor.PromptBangDotsFocused.Render()
	}
	return t.Editor.PromptBangDotsBlurred.Render()
}

// toggleInputMode advances the purpose axis (code -> plan -> code). Which
// permission rung applies is a separate axis, so switching agents never
// changes how commands get approved, and walking permissions never changes who
// is doing the work.
func (m *UI) toggleInputMode() tea.Cmd {
	if m.isAgentBusy() || m.modeSwitching {
		return util.ReportWarn("Agent is busy, please wait before switching input mode...")
	}
	if m.mode == uiInputModePlan {
		return m.setInputMode(uiInputModeCode)
	}
	return m.setInputMode(uiInputModePlan)
}

// Mode banner copy shown in the status bar after switching modes.
const (
	planModeBannerMsg     = "Plan with Crush before generating any code."
	autoModeBannerMsg     = "A classifier decides what runs. You are asked only when it is unsure."
	yoloModeBannerMsg     = "System level commands stay blocked. The rest run unprompted."
	sysadminModeBannerMsg = "All commands are unblocked. Use wisely."
	codeModeBannerMsg     = "Back to coding. Tools that need permission ask first."
)

// modeBanner announces the mode the UI just landed in.
func modeBanner(mode uiInputMode, perm permission.PermissionMode) tea.Cmd {
	switch {
	case mode == uiInputModePlan:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypePlan, Msg: planModeBannerMsg})
	case perm == permission.PermissionModeSysadmin:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeSysadmin, Msg: sysadminModeBannerMsg})
	case perm == permission.PermissionModeAuto:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeAuto, Msg: autoModeBannerMsg})
	case perm == permission.PermissionModeYolo:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeYolo, Msg: yoloModeBannerMsg})
	default:
		return util.CmdHandler(util.InfoMsg{Type: util.InfoTypeCode, Msg: codeModeBannerMsg})
	}
}

func (m *UI) setInputMode(target uiInputMode) tea.Cmd {
	agentID := config.AgentPlan
	if target == uiInputModeCode {
		agentID = config.AgentCoder
	}

	// The permission mode is orthogonal to the input mode, so report it
	// alongside the mode instead of treating a YOLO-enabled coder as plain
	// "code".
	perm := permission.PermissionModeNormal
	if target == uiInputModeCode {
		perm = m.permModeCached()
	}

	// The agent switch is an HTTP round-trip in client/server mode, so it
	// runs off the update loop together with the model update. The mode and
	// editor prompt only change once the switch succeeds (applyModeSwitch),
	// so a failed switch never leaves the editor claiming a mode the
	// server's active agent does not match.
	m.modeSwitching = true
	return func() tea.Msg {
		err := m.com.Workspace.AgentSetMain(agentID)
		if err == nil {
			err = m.com.Workspace.UpdateAgentModel(context.Background())
		}
		return modeSwitchedMsg{
			mode: target,
			perm: perm,
			err:  err,
		}
	}
}

// applyModeSwitch finalizes an input-mode switch once the backend has
// settled. On error the previous mode is kept so the editor never claims a
// mode the server's active agent does not match.
func (m *UI) applyModeSwitch(msg modeSwitchedMsg) []tea.Cmd {
	if msg.err != nil {
		return []tea.Cmd{util.ReportError(msg.err)}
	}
	m.mode = msg.mode
	m.modeAdopted = false
	// Supersede any in-flight busy probe: it may have read the agent from
	// before this switch, and followMainAgent would then switch back.
	m.busyFetchGen++
	m.setEditorPrompt(m.permModeCached())
	var cmds []tea.Cmd
	if msg.continueSessionID != "" && m.session != nil && m.session.ID == msg.continueSessionID {
		cmds = append(cmds, m.sendMessageInternal("Implement the plan.", true))
	}
	return append(cmds, modeBanner(msg.mode, msg.perm))
}

// modeSwitchedMsg reports that the async agent switch started by
// setInputMode has finished (successfully or not).
type modeSwitchedMsg struct {
	continueSessionID string
	mode              uiInputMode
	perm              permission.PermissionMode
	err               error
}

// followMainAgent adopts the input mode of the workspace's main agent and
// reports whether the mode changed. Every client of a server workspace
// shares that agent, so this is how a switch another client made shows
// here. It never switches the agent itself, and it leaves the mode alone
// while this client's own switch is in flight or when the agent is unknown,
// as with a server too old to report it.
func (m *UI) followMainAgent(agent string) bool {
	if m.modeSwitching {
		return false
	}
	mode := m.mode
	switch agent {
	case config.AgentCoder:
		mode = uiInputModeCode
	case config.AgentPlan:
		mode = uiInputModePlan
	}
	if mode == m.mode {
		return false
	}
	m.mode = mode
	m.modeAdopted = true
	return true
}

// sysadminPromptFunc returns the sysadmin mode editor prompt style with red
// warning icon and red dots.
func (m *UI) sysadminPromptFunc(info PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptSysadminIconFocused.Render()
		} else {
			return t.Editor.PromptSysadminIconBlurred.Render()
		}
	}
	if info.Focused {
		return t.Editor.PromptSysadminDotsFocused.Render()
	}
	return t.Editor.PromptSysadminDotsBlurred.Render()
}

// closeCompletions closes the completions popup and resets state.
func (m *UI) closeCompletions() {
	m.completionsOpen = false
	m.completionsQuery = ""
	m.completionsStartIndex = 0
	m.completions.Close()
}

// completionsDone acts on what the completions popup returned for a key or
// a click: a pick is inserted, closing the popup unless it stays open.
func (m *UI) completionsDone(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case completions.SelectionMsg[completions.FileCompletionValue]:
		cmd = m.insertFileCompletion(msg.Value.Path)
		if !msg.KeepOpen {
			m.closeCompletions()
		}
	case completions.SelectionMsg[completions.ResourceCompletionValue]:
		cmd = m.insertMCPResourceCompletion(msg.Value)
		if !msg.KeepOpen {
			m.closeCompletions()
		}
	case completions.ClosedMsg:
		m.completionsOpen = false
	}
	return cmd
}

// dragCompletionsScrollbar scrolls the completions popup while its thumb is
// dragged, the pointer at row y, and reports whether it is.
func (m *UI) dragCompletionsScrollbar(y int) bool {
	rect, ok := m.completionsRect()
	return ok && m.completions.Drag(y-rect.Min.Y)
}

// releaseCompletions ends a press on the completions popup on a release of
// button at x, y, and returns the item it picks, if any. It reports whether
// a press on the popup held the pointer.
func (m *UI) releaseCompletions(button tea.MouseButton, x, y int) (tea.Msg, bool) {
	if !m.completionsOpen {
		return nil, false
	}
	x, y = m.completionsPoint(x, y)
	return m.completions.Release(button, x, y)
}

// completionsPoint returns x, y relative to the completions popup, or -1, -1
// while it is not shown.
func (m *UI) completionsPoint(x, y int) (int, int) {
	if rect, ok := m.completionsRect(); ok {
		return x - rect.Min.X, y - rect.Min.Y
	}
	return -1, -1
}

// insertCompletionText replaces the @word that opened the popup with text
// and a space, and puts the cursor after that space. Returns false if the
// @word is gone.
func (m *UI) insertCompletionText(text string) bool {
	start, end, ok := m.completionsSpan()
	if !ok {
		return false
	}
	value := m.prompt.Value()
	rest := value[end:]
	if !strings.HasPrefix(rest, " ") {
		rest = " " + rest
	}
	m.prompt.SetValue(value[:start] + text + rest)
	m.setTextareaCursorOffset(start + len(text) + len(" "))
	return true
}

// insertFileCompletion inserts the selected file path into the textarea,
// replacing the @query, and adds the file as an attachment.
func (m *UI) insertFileCompletion(path string) tea.Cmd {
	prevHeight := m.prompt.Height()
	if !m.insertCompletionText(path) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	fileCmd := func() tea.Msg {
		if !m.currentModelSupportsImages() && common.IsImagePath(path) {
			return util.NewWarnMsg("The current model does not support image attachments")
		}
		if !m.currentModelSupportsAudio() && common.IsAudioPath(path) {
			return util.NewWarnMsg("The current model does not support audio attachments")
		}

		absPath, _ := filepath.Abs(path)

		if m.hasSession() {
			// Skip attachment if file was already read and hasn't been modified.
			lastRead := m.com.Workspace.FileTrackerLastReadTime(context.Background(), m.session.ID, absPath)
			if !lastRead.IsZero() {
				if info, err := os.Stat(path); err == nil && !info.ModTime().After(lastRead) {
					return nil
				}
			}
		} else if slices.Contains(m.sessionFileReads, absPath) {
			return nil
		}

		m.sessionFileReads = append(m.sessionFileReads, absPath)

		// Add file as attachment.
		content, err := os.ReadFile(path)
		if err != nil {
			// If it fails, let the LLM handle it later.
			return nil
		}

		return message.Attachment{
			FilePath: path,
			FileName: filepath.Base(path),
			MimeType: mimeOf(content),
			Content:  content,
		}
	}
	return tea.Batch(heightCmd, fileCmd)
}

// insertMCPResourceCompletion inserts the selected resource into the textarea,
// replacing the @query, and adds the resource as an attachment.
func (m *UI) insertMCPResourceCompletion(item completions.ResourceCompletionValue) tea.Cmd {
	displayText := cmp.Or(item.Title, item.URI)

	prevHeight := m.prompt.Height()
	if !m.insertCompletionText(displayText) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	resourceCmd := func() tea.Msg {
		contents, err := m.com.Workspace.ReadMCPResource(
			context.Background(),
			item.MCPName,
			item.URI,
		)
		if err != nil {
			slog.Warn("Failed to read MCP resource", "uri", item.URI, "error", err)
			return nil
		}
		if len(contents) == 0 {
			return nil
		}

		content := contents[0]
		var data []byte
		if content.Text != "" {
			data = []byte(content.Text)
		} else if len(content.Blob) > 0 {
			data = content.Blob
		}
		if len(data) == 0 {
			return nil
		}

		mimeType := item.MIMEType
		if mimeType == "" && content.MIMEType != "" {
			mimeType = content.MIMEType
		}
		if mimeType == "" {
			mimeType = "text/plain"
		}

		if !m.currentModelSupportsImages() && strings.HasPrefix(mimeType, "image/") {
			return util.NewWarnMsg("The current model does not support image attachments")
		}
		if !m.currentModelSupportsAudio() && strings.HasPrefix(mimeType, "audio/") {
			return util.NewWarnMsg("The current model does not support audio attachments")
		}

		return message.Attachment{
			FilePath: item.URI,
			FileName: displayText,
			MimeType: mimeType,
			Content:  data,
		}
	}
	return tea.Batch(heightCmd, resourceCmd)
}

// completionsPosition returns the X and Y position for the completions popup.
func (m *UI) completionsPosition() image.Point {
	cur := m.prompt.Cursor()
	if cur == nil {
		return image.Point{
			X: m.layout.editor.Min.X,
			Y: m.layout.editor.Min.Y,
		}
	}
	return image.Point{
		X: cur.X + m.layout.editor.Min.X,
		Y: m.layout.editor.Min.Y + cur.Y,
	}
}

// textareaCursorOffset returns the cursor's byte offset in the textarea value.
func (m *UI) textareaCursorOffset() int {
	lines := strings.Split(m.prompt.Value(), "\n")
	row := min(m.prompt.Line(), len(lines)-1)
	offset := 0
	for _, line := range lines[:row] {
		offset += len(line) + 1
	}
	line := []rune(lines[row])
	return offset + len(string(line[:min(m.prompt.Column(), len(line))]))
}

// setTextareaCursorOffset moves the cursor to a byte offset in the textarea
// value, the inverse of textareaCursorOffset.
func (m *UI) setTextareaCursorOffset(offset int) {
	before := m.prompt.Value()[:offset]
	row := strings.Count(before, "\n")
	m.prompt.SetCursorPosition(row, utf8.RuneCountInString(before[strings.LastIndexByte(before, '\n')+1:]))
}

// syncCompletionsToCursor filters by the @word under the cursor, and closes
// the popup once the cursor leaves the @word that opened it. Accepting a
// completion replaces that word, so another @word must not reuse the popup.
func (m *UI) syncCompletionsToCursor() {
	if !m.completionsOpen {
		return
	}
	start, end, ok := m.completionsSpan()
	if !ok {
		m.closeCompletions()
		return
	}
	cursor := m.textareaCursorOffset()
	if cursor <= start {
		m.closeCompletions()
		return
	}
	if cursor > end {
		m.closeCompletions()
		return
	}
	m.completionsQuery = m.prompt.Value()[start+len("@") : end]
	m.completions.Filter(m.completionsQuery)
}

// completionsSpan returns the byte range of the @word that opened the
// popup, from its @ up to the next whitespace. ok is false once an edit
// has removed that @.
func (m *UI) completionsSpan() (start, end int, ok bool) {
	value, start := m.prompt.Value(), m.completionsStartIndex
	if start >= len(value) || value[start] != '@' {
		return 0, 0, false
	}
	end = len(value)
	if i := strings.IndexFunc(value[start:], unicode.IsSpace); i >= 0 {
		end = start + i
	}
	return start, end, true
}

// isWhitespace returns true if the byte is a whitespace character.
func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// isAgentBusy returns true if the agent coordinator exists and is currently
// busy processing a request. It only reads the memoized state (it runs in
// per-message paths like the textarea placeholder, where a workspace probe
// would be an HTTP round-trip per keystroke in client/server mode); the
// value is refreshed off-thread, see workspace_cache.go.
func (m *UI) isAgentBusy() bool {
	if m.bangCancel != nil {
		return true
	}
	return m.agentBusyCache.val
}

// nextMessageNote tells the user a model change made mid-run skips the
// running turn.
func (m *UI) nextMessageNote() string {
	if m.isAgentBusy() {
		return " (applies to your next message)"
	}
	return ""
}

// hasSession returns true if there is an active session with a valid ID.
func (m *UI) hasSession() bool {
	return m.session != nil && m.session.ID != ""
}

// CurrentSession returns the active session, or nil when there is none.
// It is safe to call after the TUI has exited.
func (m *UI) CurrentSession() *session.Session {
	return m.session
}

// mimeOf detects the MIME type of the given content.
func mimeOf(content []byte) string {
	mimeBufferSize := min(512, len(content))
	return http.DetectContentType(content[:mimeBufferSize])
}

var readyPlaceholders = [...]string{
	"Ready!",
	"Ready...",
	"Ready?",
	"Ready for instructions",
}

var workingPlaceholders = [...]string{
	"Working!",
	"Working...",
	"Brrrrr...",
	"Prrrrrrrr...",
	"Processing...",
	"Thinking...",
}

// randomizePlaceholders selects random placeholder text for the textarea's
// ready and working states.
func (m *UI) randomizePlaceholders() {
	m.workingPlaceholder = workingPlaceholders[rand.Intn(len(workingPlaceholders))]
	m.readyPlaceholder = readyPlaceholders[rand.Intn(len(readyPlaceholders))]
}

// drawEditor draws the editor view, width columns wide, in area.
func (m *UI) drawEditor(scr uv.Screen, area uv.Rectangle, width int) {
	uv.NewStyledString(m.renderEditorView(width)).Draw(scr, area)
	// A held chip, drawn in its hover look on the first row, lights one
	// step further, as a held button does.
	if start, end, ok := m.attachments.PressSpan(); ok {
		y := area.Min.Y
		common.PaintHover(scr, m.com.Styles, image.Rect(area.Min.X+start, y, area.Min.X+end, y+1))
	}
}

// renderEditorView renders the editor view with attachments if any.
func (m *UI) renderEditorView(width int) string {
	var attachmentsView string
	if len(m.attachments.List()) > 0 {
		attachmentsView = m.attachments.Render(width)
	}
	return strings.Join([]string{
		attachmentsView,
		m.prompt.View(),
		"", // margin at bottom of editor
	}, "\n")
}

// cacheSidebarLogo renders and caches the sidebar logo at the specified width.
func (m *UI) cacheSidebarLogo(width int) {
	m.sidebarLogo = renderLogo(m.com.Styles, true, m.com.IsHyper(), width)
}

// applyThemeForProvider swaps the active theme to the one associated with
// the given provider, but only when that theme differs from the one
// already applied. Most providers share a single theme, so re-selecting a
// model from the same theme family would otherwise pay the full cost of
// invalidating the markdown renderer cache and re-rendering the entire
// transcript for no visible change.
// A theme explicitly selected in the config always wins, so provider
// changes never discard the user's choice. An active host theme wins too:
// the provider's theme is only recorded, to revert to once the host clears
// its theme.
func (m *UI) applyThemeForProvider(providerID string) {
	// A theme the user explicitly selected always wins over the
	// per-provider default, so provider or session changes never discard
	// their choice. The in-memory flag covers client/server mode, where
	// the config round-trip may not surface the selection right away.
	if m.userThemeSelected || common.ThemeNameFromConfig(m.com.Config()) != "" {
		return
	}
	key := styles.ThemeKeyForProvider(providerID)
	if key == m.themeKey {
		return
	}
	m.themeKey = key
	if m.hostTheme.active {
		return
	}
	m.applyTheme(styles.ThemeForKey(key))
}

// applyTheme replaces the active styles with the given theme, drops the
// shared style caches, and refreshes every component that caches style
// data.
func (m *UI) applyTheme(s styles.Styles) {
	*m.com.Styles = s
	common.InvalidateStyleCaches()
	m.refreshStyles()
	m.chat.Restyle()
}

// previewTheme shows a theme from an open theme dialog, saving the theme in
// effect beforehand so closing the dialog can restore it.
func (m *UI) previewTheme(s styles.Styles) {
	if m.preThemeStyles == nil {
		saved := m.com.Styles.Clone()
		m.preThemeStyles = &saved
	}
	m.applyTheme(s)
}

// refreshStyles pushes the current *m.com.Styles into every subcomponent
// that copies or pre-renders style-dependent values at construction time.
// Callers are responsible for invalidating chat render caches.
func (m *UI) refreshStyles() {
	t := m.com.Styles
	m.invalidateSkillItems()
	m.sidebarFiles = sidebarFilesCache{}
	m.header.refresh()
	if m.layout.sidebar.Dx() > 0 {
		m.cacheSidebarLogo(m.layout.sidebar.Dx())
	}
	m.prompt.SetStyles(t.Editor.Textarea)
	m.completions.SetStyles(t.Completions.Normal, t.Completions.Focused, t.Completions.Match)
	m.attachments.SetStyles(t.Attachments)
	m.status.help.Styles = t.Help
	m.dialog.RefreshStyles()
	if r, ok := m.activeInline.(dialog.StyleRefresher); ok {
		r.RefreshStyles()
	}
}

// attachSkill reads a skill's content by ID and returns it as a markdown
// attachment to be added to the attachment toolbar. The user can then
// compose a message and send it with the skill attached.
// The name parameter is used as a fallback when the server does not
// return one.
func (m *UI) attachSkill(skillID, name string) tea.Cmd {
	return func() tea.Msg {
		content, result, err := m.com.Workspace.ReadSkill(context.Background(), skillID)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		fileName := result.Name
		if fileName == "" {
			fileName = name
		}
		return message.Attachment{
			FilePath: fileName,
			FileName: fileName,
			MimeType: "text/markdown",
			Content:  content,
		}
	}
}

// openThemeNewDialog opens the new theme naming dialog. The new theme
// inherits its palette from the currently active theme.
func (m *UI) openThemeNewDialog() {
	if m.dialog.ContainsDialog(dialog.ThemeNewID) {
		m.dialog.BringToFront(dialog.ThemeNewID)
		return
	}
	base := common.ThemeNameFromConfig(m.com.Config())
	m.dialog.OpenDialog(dialog.NewThemeNew(m.com, base))
}

// openThemeDialog opens the theme picker dialog.
func (m *UI) openThemeDialog() {
	if m.dialog.ContainsDialog(dialog.ThemeID) {
		m.dialog.BringToFront(dialog.ThemeID)
		return
	}
	themeDialog := dialog.NewTheme(m.com)
	m.dialog.OpenDialog(themeDialog)
}

// openThemeEditorDialog opens the theme editor dialog for the given theme.
// An empty themeName edits the currently active theme.
func (m *UI) openThemeEditorDialog(themeName string) {
	if m.dialog.ContainsDialog(dialog.ThemeEditorID) {
		m.dialog.BringToFront(dialog.ThemeEditorID)
		return
	}
	themeDialog := dialog.NewThemeEditor(m.com, themeName)
	m.dialog.OpenDialog(themeDialog)
}

// ensureSession makes sure a session is active, creating one if none is. It
// returns a command that loads the freshly created session (nil when a session
// already existed) and an error if creation failed. It mutates UI state, so
// callers must run on the Update goroutine.
func (m *UI) ensureSession() (tea.Cmd, error) {
	if m.hasSession() {
		return nil, nil
	}
	newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
	if err != nil {
		return nil, err
	}
	if m.forceCompactMode {
		m.isCompact = true
	}
	var cmd tea.Cmd
	if newSession.ID != "" {
		m.session = &newSession
		cmd = m.loadSession(newSession.ID)
	}
	m.setState(uiChat, m.focus)
	return cmd, nil
}

// sendMessage sends a message with the given content and attachments.
func (m *UI) sendMessage(content string, attachments ...message.Attachment) tea.Cmd {
	return m.sendMessageInternal(content, false, attachments...)
}

// sendMessageInternal can hide a generated continuation from the chat.
func (m *UI) sendMessageInternal(content string, hidden bool, attachments ...message.Attachment) tea.Cmd {
	if err := m.com.Workspace.AgentReadyErr(); err != nil {
		return util.ReportError(err)
	}

	// Any new prompt supersedes a pending, unconfirmed plan or checkpoint preview.
	m.setPlanReadyPending("")
	m.pendingPreview = nil
	if _, ok := m.activeInline.(*dialog.CheckpointHandoffInline); ok {
		m.activeInline = nil
		m.prompt.Focus()
	}
	m.turnOutcome = ""

	var cmds []tea.Cmd
	loadCmd, err := m.ensureSession()
	if err != nil {
		return util.ReportError(err)
	}
	if loadCmd != nil {
		cmds = append(cmds, loadCmd)
	}

	// A queued prompt belongs with the queued messages and keeps the running
	// turn's spinner and clock. A fresh turn gets its own, from now.
	sessionID := m.currentSessionID()
	queued := m.turnInFlight(sessionID)
	// Loading an idle session freezes ghost spinners; sending unfreezes.
	m.animClock.frozen = false
	if !queued {
		common.StartTurn(sessionID)
		echo := content
		echoAttachments := attachments
		if hidden {
			echo, echoAttachments = "", nil
		}
		if m.showPendingTurn(sessionID, echo, echoAttachments) {
			m.chat.ScrollToBottom()
		}
	}

	ctx := context.Background()
	cmds = append(cmds, func() tea.Msg {
		for _, path := range m.sessionFileReads {
			m.com.Workspace.FileTrackerRecordRead(ctx, m.session.ID, path)
			m.com.Workspace.LSPStart(ctx, path)
		}
		return nil
	})

	// sessionID is captured above, before the commands below run, so it
	// cannot race the main goroutine updating m.session.
	// Optimistically mark the agent busy: the prompt we are about to submit
	// either starts a run or is enqueued behind one. This keeps esc pressed
	// right after enter routing to cancelAgent instead of reading a stale
	// idle value; the authoritative state arrives via agentRunSubmittedMsg.
	// Bump the busy/queue generations so any probe started before this
	// optimistic write is discarded rather than reverting us to idle.
	m.agentBusyCache.set(true)
	m.busyFetchGen++
	m.invalidatePromptQueue()
	// A prompt sent behind a busy turn shows as queued right away
	// rather than once the agent has built its run and enqueued it. Hidden
	// prompts never show, matching the server's list.
	var pendingID uint64
	if queued && !hidden {
		pendingID = m.promptQueue.Add(content)
		m.updateLayoutAndSize()
	}
	cmds = append(cmds, func() tea.Msg {
		// AgentRun is fire-and-forget: it returns once the prompt has
		// been accepted (HTTP 202) or synchronously with a validation
		// or transport error. Run failures and cancellation surface
		// through SSE-derived events, not this return value.
		runCtx := context.Background()
		if hidden {
			runCtx = message.WithHiddenUserMessage(runCtx)
		}
		err := m.com.Workspace.AgentRun(runCtx, sessionID, content, attachments...)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		return agentRunSubmittedMsg{sessionID: sessionID, pendingID: pendingID, err: err}
	})
	return tea.Batch(cmds...)
}

// handleChannelMessage injects a channel event pushed by an MCP server into a
// session so the agent reacts to it on its next turn. The rendered <channel>
// element is already validated and escaped by the mcp package. If no session is
// active yet, one is created so a pushed event is never silently dropped; if the
// agent is busy, AgentRun enqueues the message and it is picked up on the next
// step.
//
// Injection is skipped entirely when the workspace routes channel events
// itself (client/server mode): the server injects each event exactly once,
// and injecting here as well would duplicate the turn once per attached
// client. The injected turn still reaches this client through the normal
// session/message event stream.
func (m *UI) handleChannelMessage(ev mcp.Event) tea.Cmd {
	if m.com.Workspace.RoutesChannelEvents() {
		return nil
	}
	if ev.ChannelMessage == "" || !m.com.Workspace.AgentIsReady() {
		return nil
	}
	loadCmd, err := m.ensureSession()
	if err != nil {
		slog.Debug("Failed to create session for channel message", "error", err, "channel", ev.Name)
		return channelErrorCmd(ev.Name, fmt.Errorf("create session: %w", err))
	}
	if !m.hasSession() {
		slog.Debug("Channel message dropped: no active session after ensureSession", "channel", ev.Name)
		return tea.Batch(loadCmd, channelErrorCmd(ev.Name, errors.New("no active session after creating one")))
	}
	// The coordinator sets the channel binding during the turn
	// (syncSessionChannel), so there is no need to write it here —
	// doing so would race with the coordinator's own write and
	// publish a duplicate session update.
	sessionID := m.session.ID
	channel := ev.Name
	content := ev.ChannelMessage
	runCmd := func() tea.Msg {
		err := m.com.Workspace.AgentRunChannel(context.Background(), channel, sessionID, content)
		if err == nil {
			return nil
		}
		slog.Debug("Failed to inject channel message", "error", err, "session", sessionID, "channel", channel)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		// Surface the failure the way a typed prompt's is surfaced.
		// Otherwise a session driven by channel events that fails every
		// turn looks healthy in the TUI.
		return channelErrorCmd(channel, err)()
	}
	if loadCmd != nil {
		return tea.Batch(loadCmd, runCmd)
	}
	return runCmd
}

// channelErrorCmd reports a failure handling a channel event to the UI,
// prefixed with the channel name so it reads as coming from that channel
// rather than from something the user typed.
func channelErrorCmd(channel string, err error) tea.Cmd {
	if channel == "" {
		channel = "channel"
	}
	return util.ReportError(fmt.Errorf("%s: %w", channel, err))
}

// runShellCommand executes a shell command server-side without triggering
// the LLM. The result is displayed as a tool-style item in the chat.
func (m *UI) runShellCommand(command string) tea.Cmd {
	return m.runShellCommandInternal(command, false)
}

// runShellCommandInternal is the shared implementation for bang-mode shell
// execution. isFirstMessage indicates the command is the first user message
// in a newly created session, which triggers title generation.
func (m *UI) runShellCommandInternal(command string, isFirstMessage bool) tea.Cmd {
	var cmds []tea.Cmd
	if !m.hasSession() {
		newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
		if err != nil {
			return util.ReportError(err)
		}
		if m.forceCompactMode {
			m.isCompact = true
		}
		if newSession.ID != "" {
			m.session = &newSession
			cmds = append(cmds, m.loadSession(newSession.ID))
		}
		m.setState(uiChat, m.focus)
		// Defer shell execution until loadSessionMsg fires so the chat
		// list is stable before we add items or start streaming.
		m.pendingBangCommand = command
		return tea.Batch(cmds...)
	}

	sessionID := m.session.ID
	contentWidth := min(m.layout.main.Dx()-2, 120)

	m.countLiveBangRun(sessionID, command)

	// Append a pending shell item immediately so the user sees feedback.
	pendingItem := chat.NewPendingShellItem(m.com.Styles, command)
	// Bang mode runs without the agent, so re-enable the animation clock
	// that a non-busy session reload may have frozen.
	m.animClock.frozen = false
	m.chat.AppendMessages(pendingItem)
	m.chat.ScrollToBottom()

	// Stream output via channel. The progress callback writes chunks
	// to streamCh; a reader cmd converts them to shellStreamMsg values.
	streamCh := make(chan string, 64)
	pendingID := pendingItem.ID()

	onProgress := func(chunk string) {
		select {
		case streamCh <- chunk:
		default:
			// Drop if UI can't keep up.
		}
	}

	// Reader cmd: drains streamCh into shellStreamMsg until closed.
	cmds = append(cmds, func() tea.Msg {
		chunk, ok := <-streamCh
		if !ok {
			return nil
		}
		return shellStreamMsg{PendingID: pendingID, Chunk: chunk, streamCh: streamCh}
	})

	ctx, cancel := context.WithCancel(context.Background())
	m.bangCancel = cancel
	m.turnOutcome = ""

	cmds = append(cmds, func() tea.Msg {
		resp, err := m.com.Workspace.AgentRunShellCommand(ctx, sessionID, command, contentWidth, onProgress, isFirstMessage)
		close(streamCh)
		if err != nil && !errors.Is(err, context.Canceled) {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("shell: %v", err),
			}
		}
		exitCode := resp.ExitCode
		if errors.Is(err, context.Canceled) {
			exitCode = 130 // conventional SIGINT exit code
		}
		return shellResultMsg{
			PendingID: pendingID,
			Command:   command,
			Output:    resp.Output,
			ExitCode:  exitCode,
		}
	})
	return tea.Batch(cmds...)
}

const cancelTimerDuration = 2 * time.Second

// cancelTimerCmd creates a command that expires the cancel timer.
func cancelTimerCmd() tea.Cmd {
	return tea.Tick(cancelTimerDuration, func(time.Time) tea.Msg {
		return cancelTimerExpiredMsg{}
	})
}

// cancelAgent handles the cancel key press. The first press sets isCanceling to true
// and starts a timer. The second press (before the timer expires) actually
// cancels the agent.
func (m *UI) cancelAgent() tea.Cmd {
	if !m.hasSession() {
		return nil
	}

	// Gate on the memoized ready state: esc is a hot key and AgentIsReady
	// is a synchronous HTTP round-trip in client/server mode.
	if !m.agentReady {
		return nil
	}

	if m.isCanceling {
		// Second escape press — actually cancel.
		m.isCanceling = false

		// Cancel a running bang command if one is in progress.
		if m.bangCancel != nil {
			m.bangCancel()
			m.bangCancel = nil
		}

		m.com.Workspace.AgentCancel(m.session.ID)
		// Stop the spinning todo indicator and drop the memoized busy
		// state the cancel just changed; the pill re-renders now from
		// last-known state and again when the off-thread refresh (and
		// the agent's own events) land.
		m.todoIsSpinning = false
		m.invalidateBusyCaches()
		m.renderPills()
		return m.dispatchBusyRefresh()
	}

	// Queued prompts pending: esc clears the queue, decided from the cached
	// queue rather than a synchronous workspace probe.
	if m.promptQueue.ServerQueued() {
		m.clearPromptQueue()
		return nil
	}

	// First escape press - set canceling state and start timer.
	m.isCanceling = true
	return cancelTimerCmd()
}

// openDialog opens a dialog by its ID.
func (m *UI) openDialog(id string) tea.Cmd {
	var cmds []tea.Cmd
	switch id {
	case dialog.SessionsID:
		if cmd := m.openSessionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ModelsID:
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.CommandsID:
		if cmd := m.openCommandsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ReasoningID:
		if cmd := m.openReasoningDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.NotificationsID:
		if cmd := m.openNotificationsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.VerbosityID:
		m.openVerbosityDialog()
	case dialog.MCPTogglesID:
		if cmd := m.openMCPTogglesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.RoutersID:
		if cmd := m.openRoutersDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.RouterEditorID:
		if cmd := m.openRouterEditor(""); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.SkillsTogglesID:
		if cmd := m.openSkillsTogglesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.FilePickerID:
		if cmd := m.openFilesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ThemeID:
		m.openThemeDialog()
	case dialog.ThemeNewID:
		m.openThemeNewDialog()
	case dialog.ThemeEditorID:
		m.openThemeEditorDialog("")
	case dialog.ChannelsID:
		m.openChannelsDialog()
	case dialog.TerminalsID:
		m.openTerminalsDialog()
	case dialog.QuitID:
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ModeMenuID:
		m.openModeMenu(false)
	default:
		// Unknown dialog
		break
	}
	return tea.Batch(cmds...)
}

// openQuitDialog opens the quit confirmation dialog.
func (m *UI) openQuitDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.QuitID) {
		// Bring to front
		m.dialog.BringToFront(dialog.QuitID)
		return nil
	}

	quitDialog := dialog.NewQuit(m.com, m.runningSubAgents())
	m.dialog.OpenDialog(quitDialog)
	return nil
}

// openModelsDialog opens the models dialog.
func (m *UI) openModelsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.ModelsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.ModelsID)
		return nil
	}

	isOnboarding := m.state == uiOnboarding
	modelsDialog, err := dialog.NewModels(m.com, isOnboarding)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(modelsDialog)

	return nil
}

// openCommandsDialog opens the commands dialog.
func (m *UI) openCommandsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.CommandsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.CommandsID)
		return nil
	}

	var sessionID string
	hasSession := m.session != nil
	if hasSession {
		sessionID = m.session.ID
	}
	hasTodos := hasSession && hasIncompleteTodos(m.session.Todos)

	commands, err := dialog.NewCommands(m.com, sessionID, hasSession, hasTodos, m.isTransparent, m.paletteCustomCommands(), m.mcpPrompts)
	if err != nil {
		return util.ReportError(err)
	}

	commands.SetPendingPreview(m.pendingPreview)
	commands.SetHasCheckpoint(m.session != nil && m.session.SummaryMessageID != "")

	m.dialog.OpenDialog(commands)

	return commands.InitialCmd()
}

// openReasoningDialog opens the reasoning effort dialog.
func (m *UI) openReasoningDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.ReasoningID) {
		m.dialog.BringToFront(dialog.ReasoningID)
		return nil
	}

	reasoningDialog, err := dialog.NewReasoning(m.com)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(reasoningDialog)
	return nil
}

// openNotificationsDialog opens the notification style picker dialog.
func (m *UI) openNotificationsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.NotificationsID) {
		m.dialog.BringToFront(dialog.NotificationsID)
		return nil
	}

	notificationsDialog := dialog.NewNotifications(m.com)
	m.dialog.OpenDialog(notificationsDialog)
	return nil
}

// openVerbosityDialog opens the verbosity picker dialog.
func (m *UI) openVerbosityDialog() {
	if m.dialog.ContainsDialog(dialog.VerbosityID) {
		m.dialog.BringToFront(dialog.VerbosityID)
		return
	}
	m.dialog.OpenDialog(dialog.NewVerbosity(m.com))
}

// saveVerbosity persists the verbosity setting to the global config.
func (m *UI) saveVerbosity(v config.Verbosity) tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.verbosity", v); err != nil {
			return util.ReportError(err)()
		}
		return util.NewInfoMsg("Verbosity set to " + string(v))
	}
}

// openChannelsDialog opens the channels management dialog.
func (m *UI) openChannelsDialog() {
	if m.dialog.ContainsDialog(dialog.ChannelsID) {
		m.dialog.BringToFront(dialog.ChannelsID)
		return
	}
	channelsDialog := dialog.NewChannels(m.com, m.mcpStates)
	m.dialog.OpenDialog(channelsDialog)
}

// openSessionsDialog opens the sessions dialog. If the dialog is already open,
// it brings it to the front. Otherwise, it opens the dialog and lists the
// sessions in a command, because client/server mode lists them over HTTP.
func (m *UI) openSessionsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.SessionsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.SessionsID)
		return nil
	}
	picker := dialog.NewSessionsLoading(m.com)
	m.dialog.OpenDialog(picker)
	return m.listSessionsCmd(picker)
}

// listSessionsCmd lists the sessions for picker. The timeout keeps a server
// that never answers from leaving the picker loading.
func (m *UI) listSessionsCmd(picker *dialog.Session) tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		sessions, err := ws.ListSessions(ctx)
		return sessionsLoadedMsg{picker: picker, sessions: sessions, err: err}
	}
}

// openFilesDialog opens the file picker dialog.
func (m *UI) openFilesDialog() tea.Cmd {
	if !m.currentModelSupportsImages() {
		return util.ReportWarn("The current model does not support image attachments")
	}
	if m.dialog.ContainsDialog(dialog.FilePickerID) {
		// Bring to front
		m.dialog.BringToFront(dialog.FilePickerID)
		return nil
	}

	filePicker, cmd := dialog.NewFilePicker(m.com)
	filePicker.SetImageCapabilities(&m.caps)
	m.dialog.OpenDialog(filePicker)
	event.FilePickerOpened()

	return cmd
}

// openPermissionsDialog opens the permissions dialog for a permission request.
func (m *UI) openPermissionsDialog(perm permission.PermissionRequest) tea.Cmd {
	// CRUSH_PERMISSIONS_PIPED=1: another client (an editor Crush runs in)
	// shows the prompts and answers them, so this UI doesn't ask twice.
	if piped, _ := strconv.ParseBool(os.Getenv("CRUSH_PERMISSIONS_PIPED")); piped {
		return nil
	}
	// Close any existing permissions dialog first.
	m.dialog.CloseDialog(dialog.PermissionsID)

	// Get diff mode from config.
	var opts []dialog.PermissionsOption
	if diffMode := m.com.Config().Options.TUI.DiffMode; diffMode != "" {
		opts = append(opts, dialog.WithDiffMode(diffMode == "split"))
	}

	permDialog := dialog.NewPermissions(m.com, perm, opts...)
	m.dialog.OpenDialogWithGrace(permDialog)
	return nil
}

// openBatchFormDialog activates a tabbed multi-question form in
// the editor area. Single questions render without tabs or confirm.
// It reports whether it opened a form, which it doesn't for a batch
// the open form already shows.
func (m *UI) openBatchFormDialog(batch question.Request) bool {
	// Close any existing question form first to prevent stacking.
	if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && qf != nil {
		// The server re-sends a pending batch whenever a client reports
		// its session; keep the form already showing it so the answers
		// typed so far survive.
		if qf.BatchID == batch.ID {
			return false
		}
		m.activeInline = nil
	}

	form := dialog.NewQuestionForm(m.com.Styles, batch)
	form.OnAnswer = func(responses []question.Answer) {
		m.com.Workspace.QuestionAnswer(batch.ID, responses)
	}
	form.OnCancel = func() {
		m.com.Workspace.QuestionCancel(batch.ID)
	}
	m.activeInline = form
	m.prompt.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	m.updateLayoutAndSize()
	return true
}

// handleQuestionNotification dismisses the open question form when the
// batch it shows was resolved: answered or cancelled by any client, or
// abandoned by the run that asked it. Another batch resolving, as when a
// run in another session is cancelled, leaves the form alone.
func (m *UI) handleQuestionNotification(n question.Notification) {
	if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && (n.BatchID == "" || qf.BatchID == n.BatchID) {
		m.activeInline = nil
		m.prompt.Focus()
		m.updateLayoutAndSize()
	}
}

// openInteractiveShell starts an interactive terminal the user asked for
// with the bang prefix. An empty command opens a bare interactive shell.
// A private one is hidden from the agent and keeps no transcript.
func (m *UI) openInteractiveShell(command string, private bool) tea.Cmd {
	if m.activeTerminal != nil {
		return util.ReportError(errTerminalRunning)
	}

	workingDir := m.com.Workspace.WorkingDir()
	cols, rows := m.terminalPanelSize()
	return func() tea.Msg {
		session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
			Command:    command,
			WorkingDir: workingDir,
			Cols:       cols,
			Rows:       rows,
			Private:    private,
		})
		if err != nil {
			return terminalSpawnErrorMsg{Err: err}
		}

		// Register with the manager so the agent can see and drive this
		// session with the terminal tools too.
		if err := shell.GetInteractiveSessionManager().Register(session); err != nil {
			_ = session.Kill()
			_ = session.Close()
			return terminalSpawnErrorMsg{Err: err}
		}

		return terminalSessionMsg{Session: session, UserCommand: command}
	}
}

// frontTerminal returns the interactive terminal when no dialog covers it,
// so key and mouse routing can treat it specially.
func (m *UI) frontTerminal() *dialog.TerminalPanel {
	if m.activeTerminal == nil || m.dialog.HasDialogs() {
		return nil
	}
	return m.activeTerminal.view
}

// handleTerminalMsg passes msg to the interactive terminal and applies the
// action it returns. A detached terminal's watcher may still report its exit
// after the panel is gone, hence the nil check.
func (m *UI) handleTerminalMsg(msg tea.Msg) tea.Cmd {
	t := m.activeTerminal
	if t == nil {
		return nil
	}
	switch action := t.view.HandleMsg(msg).(type) {
	case dialog.ActionTerminalInput:
		// Apply on the update loop so keystrokes keep their order; the
		// session queues them without blocking.
		action.Apply()
	case dialog.ActionTerminalKill:
		session := t.session
		return func() tea.Msg {
			_ = session.Kill()
			_ = session.Close()
			return nil
		}
	case dialog.ActionTerminalFullscreen:
		m.setTerminalFullscreen(!t.fullscreen)
	case dialog.ActionTerminalHandover:
		if action.ToAgent {
			t.session.HandToAgent(t.session.Owner())
		} else {
			t.session.HandToUser()
		}
		return m.applyTerminalControl(action.ToAgent)
	case dialog.ActionTerminalComplete:
		return m.closeTerminalPanel(action.Result)
	}
	return nil
}

// terminalHasKeyboard reports whether keys go to the terminal: it is focused
// and no other dialog covers it.
func (m *UI) terminalHasKeyboard() bool {
	return m.focus == uiFocusTerminal && m.frontTerminal() != nil
}

// focusTerminal gives the interactive terminal the keyboard focus.
func (m *UI) focusTerminal() {
	if m.focus == uiFocusTerminal {
		return
	}
	m.focus = uiFocusTerminal
	m.prompt.Blur()
	m.chat.Blur()
	m.sidebarScrollbarVisible = false
}

// terminalTakesMouse reports whether the interactive terminal should
// consume a mouse event at pos. A full-screen terminal owns everything; a
// docked one owns its panel only, so the chat and editor around it stay
// interactive. When focus is set, landing inside a user-owned panel also
// moves keyboard focus there (used for clicks, never for hover or drag).
// Agent-owned panels are read-only: their events are consumed to protect
// the command the agent is driving, but never focus the terminal.
func (m *UI) terminalTakesMouse(pos image.Point, focus bool) bool {
	if m.frontTerminal() == nil {
		return false
	}
	if !m.activeTerminal.fullscreen && !pos.In(m.layout.terminal) {
		return false
	}
	if focus {
		m.focusTerminal()
	}
	return true
}

// cycleTerminalFocus moves focus around the editor → terminal → chat ring
// while an interactive terminal is showing. Leaving the terminal drops the
// full-screen view first so the view it moves to is visible.
func (m *UI) cycleTerminalFocus() tea.Cmd {
	switch m.focus {
	case uiFocusEditor:
		m.focusTerminal()
		return nil
	case uiFocusTerminal:
		if m.activeTerminal != nil && m.activeTerminal.fullscreen {
			m.setTerminalFullscreen(false)
		}
		m.setState(m.state, uiFocusMain)
		m.prompt.Blur()
		m.chat.Focus()
		m.chat.SetSelected(m.chat.Len() - 1)
		return nil
	default:
		// Chat (or sidebar) -> editor.
		m.focus = uiFocusEditor
		m.chat.Blur()
		m.sidebarScrollbarVisible = false
		return m.prompt.Focus()
	}
}

// setTerminalFullscreen toggles the interactive terminal between the
// docked panel and a full-window overlay. The PTY is resized to the new
// view on the next layout update.
func (m *UI) setTerminalFullscreen(fullscreen bool) {
	if m.activeTerminal == nil || m.activeTerminal.fullscreen == fullscreen {
		return
	}
	m.activeTerminal.fullscreen = fullscreen
	if fullscreen {
		// Nothing else is visible, so the terminal keeps the keyboard.
		m.focusTerminal()
	}
	m.updateLayoutAndSize()
}

// terminalHelpBindings returns the interactive terminal's quit and
// fullscreen bindings for hint and help display, falling back to the
// defaults when no uncovered terminal is showing.
func (m *UI) terminalHelpBindings() (quit, fullscreen key.Binding) {
	quit = key.NewBinding(key.WithKeys("ctrl+q"), key.WithHelp("ctrl+q", "quit"))
	fullscreen = key.NewBinding(key.WithKeys("ctrl+f"), key.WithHelp("ctrl+f", "fullscreen"))
	if terminal := m.frontTerminal(); terminal != nil {
		quit, fullscreen = terminal.Keys()
	}
	return quit, fullscreen
}

// terminalHints returns the bindings the focused terminal answers to, for
// the help and the hint row.
func (m *UI) terminalHints() []key.Binding {
	quit, fullscreen := m.terminalHelpBindings()
	binds := []key.Binding{quit, fullscreen}
	if terminal := m.frontTerminal(); terminal != nil {
		if hand, ok := terminal.HandKey(); ok {
			binds = append(binds, hand)
		}
	}
	tab := m.keyMap.Tab
	tab.SetHelp("tab", "chat")
	return append(binds, tab)
}

// drawTerminalHints fills the editor area with the docked terminal's
// keybind hints while the terminal holds focus. The textarea is blurred
// then, so leaving its prompt on screen would only invite confusion.
func (m *UI) drawTerminalHints(scr uv.Screen, area uv.Rectangle) {
	if area.Dy() <= 0 {
		return
	}

	var parts []string
	for _, binding := range m.terminalHints() {
		parts = append(parts, binding.Help().Key+" "+binding.Help().Desc)
	}
	hints := strings.Join(parts, "   ")
	row := m.com.Styles.Terminal.Hint.Render(hints)

	// Keep the row where the editor's first prompt line sits, below the
	// attachment previews and the attachments row.
	y := area.Min.Y + 1
	uv.NewStyledString(row).Draw(scr, image.Rect(area.Min.X, y, area.Max.X, y+1))
}

// terminalPanelSize is the initial emulator size for a new terminal: the
// docked panel's content area when there is room for it, otherwise the
// window minus the compact header, the panel frame and its header line.
// It is only a starting point; attachTerminalPanel resizes the session to
// the exact draw area.
func (m *UI) terminalPanelSize() (cols, rows int) {
	cols = max(m.width-dialog.TerminalFrameCols, shell.MinInteractiveCols)
	// Mirror generateLayout's chat-column height closely enough to pick
	// the docked or the full-window size.
	avail := m.height - (m.prompt.Height() + editorHeightMargin) - 4
	if panel := terminalDockPanelHeight(avail); panel > 0 {
		return cols, max(panel-terminalDockChrome, shell.MinInteractiveRows)
	}
	return cols, max(m.height-terminalFullWindowChrome, shell.MinInteractiveRows)
}

// attachTerminalPanel opens the terminal panel around an already-running
// session and starts watching it. agentStarted marks sessions the agent
// opened (their output returns through the terminal tools); agentDriven
// marks sessions the agent owns: their panel is a read-only view, so the
// terminal never takes the keyboard and stays out of the focus ring.
// chatSessionID is the chat session the terminal belongs to, which decides
// when the panel is hidden and restored.
func (m *UI) attachTerminalPanel(session *shell.InteractiveSession, command string, agentStarted, agentDriven bool, chatSessionID string) tea.Cmd {
	if session == nil {
		return nil
	}

	// A new panel implies the previously detached terminal is gone: the
	// single-session rule would have refused this attach otherwise.
	m.detachedTerminal = nil

	m.activeTerminal = &activeTerminalSession{
		session:       session,
		agentStarted:  agentStarted,
		agentDriven:   agentDriven,
		userCommand:   command,
		chatSessionID: chatSessionID,
		view: dialog.NewTerminalPanel(m.com, session, dialog.TerminalPanelOptions{
			Command:     command,
			AgentDriven: agentDriven,
		}),
	}
	// A user-owned terminal opens for the user to act in, so it takes the
	// keyboard until they tab away; an agent-driven one is a read-only view
	// and leaves the current focus alone.
	if !agentDriven {
		m.prompt.Blur()
		m.focusTerminal()
	}

	// Size the PTY to its draw area before the first frame so full-screen
	// programs start with the space they will actually have: the docked
	// panel for a user-owned terminal, or the full-window ghost size for an
	// agent-driven one (synced by updateLayoutAndSize).
	m.updateLayoutAndSize()
	if !agentDriven {
		if r := m.layout.terminal; r.Dy() > 0 {
			session.Resize(max(r.Dx()-dialog.TerminalFrameCols, shell.MinInteractiveCols), max(r.Dy()-terminalDockChrome, shell.MinInteractiveRows))
		} else {
			cols, rows := m.terminalPanelSize()
			session.Resize(cols, rows)
		}
	}

	return m.watchTerminalSession(session)
}

// detachTerminal hides the interactive terminal panel without ending the
// session: the process keeps running in the background, and the panel can
// be restored when the chat session it belongs to is opened again.
func (m *UI) detachTerminal() tea.Cmd {
	if m.activeTerminal == nil {
		return nil
	}

	m.detachedTerminal = m.activeTerminal
	m.activeTerminal = nil

	var cmds []tea.Cmd
	if m.focus == uiFocusTerminal {
		m.focus = uiFocusEditor
		cmds = append(cmds, m.prompt.Focus())
	}
	m.updateLayoutAndSize()
	return tea.Batch(cmds...)
}

// restoreDetachedTerminal brings back a terminal panel that was hidden for
// this chat session, if its process is still alive.
func (m *UI) restoreDetachedTerminal(chatSessionID string) tea.Cmd {
	t := m.detachedTerminal
	if t == nil || t.chatSessionID != chatSessionID {
		return nil
	}
	m.detachedTerminal = nil

	if t.session.Exited() {
		// The program is gone; there is nothing to show. Drop it so a new
		// terminal can be started for this session.
		shell.GetInteractiveSessionManager().Remove(t.session.ID())
		return nil
	}

	cmd := m.attachTerminalPanel(t.session, t.userCommand, t.agentStarted, t.agentDriven, t.chatSessionID)
	if t.fullscreen {
		m.setTerminalFullscreen(true)
	}
	return cmd
}

// openTerminalsDialog lists the running interactive terminals of every
// chat, shown or hidden, so the user can switch to one or end it.
func (m *UI) openTerminalsDialog() {
	if m.dialog.ContainsDialog(dialog.TerminalsID) {
		m.dialog.BringToFront(dialog.TerminalsID)
		return
	}

	manager := shell.GetInteractiveSessionManager()
	ids := manager.List()
	// IDs come from a monotonic counter, so this is age order.
	slices.Sort(ids)
	var entries []dialog.TerminalEntry
	for _, id := range ids {
		session, ok := manager.Get(id)
		if !ok || session.Exited() {
			continue
		}
		entry := dialog.TerminalEntry{Session: session}
		chat := session.Owner()
		switch {
		case m.activeTerminal != nil && m.activeTerminal.session == session:
			entry.Shown = true
			chat = m.activeTerminal.chatSessionID
		case m.detachedTerminal != nil && m.detachedTerminal.session == session:
			chat = m.detachedTerminal.chatSessionID
		}
		switch {
		case chat == "":
		case m.session != nil && m.session.ID == chat:
			entry.Chat = "this chat"
		default:
			entry.Chat = "another chat"
		}
		entries = append(entries, entry)
	}
	m.dialog.OpenDialog(dialog.NewTerminals(m.com, entries))
}

// showTerminal brings a running terminal picked in the terminals dialog on
// screen: it focuses the shown one, opens the chat a hidden one belongs to
// (which restores its panel), and docks one the UI never showed.
func (m *UI) showTerminal(session *shell.InteractiveSession) tea.Cmd {
	if session == nil {
		return nil
	}
	if session.Exited() {
		return util.ReportInfo("The terminal has already exited")
	}

	switch {
	case m.activeTerminal != nil && m.activeTerminal.session == session:
		m.focusTerminal()
		return nil
	case m.detachedTerminal != nil && m.detachedTerminal.session == session:
		chat := m.detachedTerminal.chatSessionID
		if chat != "" && (m.session == nil || m.session.ID != chat) {
			return m.loadSession(chat)
		}
		return m.restoreDetachedTerminal(chat)
	}

	detach := m.detachTerminal()
	return tea.Batch(detach, m.attachTerminalPanel(session, session.Command(), session.Owner() != "", session.AgentDriven(), session.Owner()))
}

// killTerminal ends a terminal picked in the terminals dialog. A shown one
// closes through its exit, like a quit from the panel; a hidden one is
// dropped right away, like a hidden terminal found dead on return, so it
// stops holding the terminal slot.
func (m *UI) killTerminal(session *shell.InteractiveSession) tea.Cmd {
	if session == nil {
		return nil
	}
	if m.detachedTerminal != nil && m.detachedTerminal.session == session {
		m.detachedTerminal = nil
		shell.GetInteractiveSessionManager().Remove(session.ID())
	}
	return func() tea.Msg {
		_ = session.Kill()
		_ = session.Close()
		return nil
	}
}

// updateTerminalControl applies a handover the agent made to a terminal
// that is already open, docked or hidden with its chat session. It
// reports false for a request about any other session, which opens a new
// terminal instead.
func (m *UI) updateTerminalControl(req terminal.Request) (tea.Cmd, bool) {
	var cmd tea.Cmd
	switch {
	case m.activeTerminal != nil && m.activeTerminal.session == req.Session:
		cmd = m.applyTerminalControl(req.AgentDriven)
	case m.detachedTerminal != nil && m.detachedTerminal.session == req.Session:
		m.detachedTerminal.agentDriven = req.AgentDriven
		m.detachedTerminal.agentStarted = m.detachedTerminal.agentStarted || req.AgentDriven
	default:
		return nil, false
	}
	if req.AgentDriven {
		return cmd, true
	}

	// The agent needs the user: tell them, even when they look elsewhere.
	note := cmp.Or(req.Description, "The agent handed you the terminal")
	return tea.Batch(
		cmd,
		util.ReportInfo(fmt.Sprintf("Terminal handed to you: %s (%s gives it back)", note, dialog.TerminalHandKey)),
		m.sendNotification(notification.Notification{
			Title:   "Interactive terminal",
			Message: note,
		}),
	), true
}

// applyTerminalControl switches the open terminal to whoever now holds its
// keyboard: an interactive panel with the focus for the user, a read-only
// view for the agent.
func (m *UI) applyTerminalControl(agentDriven bool) tea.Cmd {
	t := m.activeTerminal
	if t == nil || t.agentDriven == agentDriven {
		return nil
	}
	t.agentDriven = agentDriven
	// The agent reads what happens next through the terminal tools; a
	// transcript persisted on exit would land in the middle of its turn.
	t.agentStarted = t.agentStarted || agentDriven
	t.view.SetAgentDriven(agentDriven)

	var cmd tea.Cmd
	if agentDriven {
		if m.focus == uiFocusTerminal {
			m.focus = uiFocusEditor
			cmd = m.prompt.Focus()
		}
	} else {
		m.prompt.Blur()
		m.focusTerminal()
	}
	// Resize the PTY for its new driver: the panel for the user, the
	// ghost fullscreen for the agent.
	m.updateLayoutAndSize()
	return cmd
}

// syncAgentTerminalSize keeps an agent-driven session at its ghost size:
// the full window's height so the agent reads the whole screen, at the
// width of the view the user is watching so nothing is cut off
// horizontally. The docked panel shows the top slice of that screen.
func (m *UI) syncAgentTerminalSize() {
	if m.activeTerminal == nil || !m.activeTerminal.agentDriven {
		return
	}
	cols, rows := m.terminalGhostSize()
	if c, r := m.activeTerminal.session.Size(); c != cols || r != rows {
		m.activeTerminal.session.Resize(cols, rows)
	}
}

// terminalGhostSize is the logical size of an agent-driven session. The
// width follows the view being displayed (docked panel or fullscreen); the
// height is the full-window view's, so the agent sees more rows than the
// panel shows and a fullscreen view matches the logical screen exactly.
func (m *UI) terminalGhostSize() (cols, rows int) {
	cols = max(m.width-dialog.TerminalFrameCols, shell.MinInteractiveCols)
	if !m.activeTerminal.fullscreen {
		if r := m.layout.terminal; r.Dy() > 0 {
			cols = max(r.Dx()-dialog.TerminalFrameCols, shell.MinInteractiveCols)
		}
	}
	rows = max(m.height-terminalFullWindowChrome, shell.MinInteractiveRows)
	return cols, rows
}

// flashTerminalBell surfaces a terminal bell the child just rang, which
// otherwise disappears inside the embedded panel.
func (m *UI) flashTerminalBell() tea.Cmd {
	if m.activeTerminal == nil {
		return nil
	}
	bell := m.activeTerminal.session.LastBell()
	if bell.IsZero() || !bell.After(m.lastTerminalBell) {
		return nil
	}
	m.lastTerminalBell = bell
	return util.ReportInfo("Terminal bell")
}

// watchTerminalSession waits for the session to change or exit and turns
// that into a message so the UI repaints and eventually closes the panel.
func (m *UI) watchTerminalSession(session *shell.InteractiveSession) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-session.Dirty():
			return dialog.TerminalOutputMsg{}
		case <-session.Done():
			return dialog.TerminalExitMsg{}
		}
	}
}

// closeTerminalPanel dismisses the panel when its session ended. Agent
// sessions are read back through the terminal tools; user sessions are
// persisted like bang-mode commands.
func (m *UI) closeTerminalPanel(result dialog.TerminalResult) tea.Cmd {
	active := m.activeTerminal
	m.activeTerminal = nil

	var cmds []tea.Cmd
	// A private terminal never reaches the chat the agent reads.
	if !active.agentStarted && !active.session.Private() {
		command := cmp.Or(active.userCommand, "interactive shell")
		cmds = append(cmds, m.persistTerminalResult(command, result))
	}
	// The terminal held the keyboard; hand it back to the editor.
	if m.focus == uiFocusTerminal {
		m.focus = uiFocusEditor
	}
	if m.focus == uiFocusEditor {
		cmds = append(cmds, m.prompt.Focus())
	}
	return tea.Batch(cmds...)
}

// persistTerminalResult stores a user-run interactive session the same way
// bang-mode shell commands are stored: as a shell command message the
// agent sees, plus a transcript item.
func (m *UI) persistTerminalResult(command string, result dialog.TerminalResult) tea.Cmd {
	var sessionID string
	if m.hasSession() {
		sessionID = m.session.ID
		m.countLiveBangRun(sessionID, command)
	}
	return func() tea.Msg {
		if sessionID != "" {
			if err := m.com.Workspace.PersistShellCommand(
				context.Background(),
				sessionID,
				command,
				result.Output,
				result.ExitCode,
			); err != nil {
				return util.InfoMsg{Type: util.InfoTypeError, Msg: fmt.Sprintf("shell: %v", err)}
			}
		}
		return shellResultMsg{
			Command:  command,
			Output:   result.Output,
			ExitCode: result.ExitCode,
		}
	}
}

// editorContentWidth returns the content width available to the
// editor area for the current state. It depends only on terminal
// width and layout (not on editor height), so it can be computed
// before the editor's height is known. This is the single source
// of truth for the inline editor width used by both layout sizing
// and Height() queries.
func (m *UI) editorContentWidth() int {
	width := m.width - 2 // appRect horizontal margins
	if m.state == uiChat && !m.isCompact {
		width -= 30 // sidebar column
	}
	return max(0, width)
}

// collapsedInlineEditor returns the active inline editor when it should use
// its compact representation while chat has focus.
func (m *UI) collapsedInlineEditor() (dialog.CollapsibleInlineEditor, bool) {
	if m.focus == uiFocusEditor {
		return nil, false
	}
	collapsible, ok := m.activeInline.(dialog.CollapsibleInlineEditor)
	if !ok || !collapsible.ShouldCollapse(m.editorContentWidth(), m.height) {
		return nil, false
	}
	return collapsible, true
}

// handlePermissionNotification updates tool items when permission state
// changes, and shows the classifier working while it is deciding. Only the
// session the user is looking in gets the status: a background session being
// classified should not paint over this one.
func (m *UI) handlePermissionNotification(notification permission.PermissionNotification) tea.Cmd {
	if m.session != nil && notification.SessionID != m.session.ID {
		return nil
	}
	if notification.Classifying {
		return m.status.ShowClassifying()
	}
	m.status.StopClassifying()

	if toolItem := m.chat.MessageItem(notification.ToolCallID); toolItem != nil {
		if permItem, ok := toolItem.(chat.ToolMessageItem); ok {
			if notification.Granted {
				permItem.SetStatus(chat.ToolStatusRunning)
			} else if !notification.Cancelled {
				permItem.SetStatus(chat.ToolStatusAwaitingPermission)
			}
		}
	}

	// If this notification reflects a final resolution (granted or denied),
	// dismiss any open permissions dialog whose tool call ID matches. This
	// covers the case where another client resolved the request remotely.
	if !notification.Granted && !notification.Denied && !notification.Cancelled {
		return nil
	}
	if d := m.dialog.Dialog(dialog.PermissionsID); d != nil {
		if perm, ok := d.(*dialog.Permissions); ok && perm.ToolCallID() == notification.ToolCallID {
			m.dialog.CloseDialog(dialog.PermissionsID)
		}
	}
	return nil
}

// handlePlanHandoff checks whether a completed run in plan mode contained the
// plan-ready sentinel marker and, if so, opens the plan handoff dialog.
func (m *UI) handlePlanHandoff(rc notify.RunComplete) tea.Cmd {
	if m.mode != uiInputModePlan {
		return nil
	}
	if rc.Error != "" || rc.Cancelled {
		return nil
	}
	if m.session == nil || rc.SessionID != m.session.ID {
		return nil
	}
	if !plan.ReadyMarkerPresent(rc.Text) {
		slog.Debug("Plan run completed without ready marker", "session_id", rc.SessionID)
		return nil
	}
	m.setPlanReadyPending(rc.SessionID)
	if _, ok := m.activeInline.(*dialog.PlanHandoffInline); ok {
		return nil
	}
	m.openPlanHandoff()
	return nil
}

// resetPlanModeState drops any pending plan handoff and switches back to the
// default input mode (code, or plan when options.default_mode says so). Used
// when the UI moves to a different session, since plan mode is scoped to the
// session it was enabled in. A mode followed from another client is kept:
// the agent is shared, so switching it back would end planning in the
// client that enabled it.
func (m *UI) resetPlanModeState() tea.Cmd {
	m.setPlanReadyPending("")
	if _, ok := m.activeInline.(*dialog.PlanHandoffInline); ok {
		m.activeInline = nil
		m.prompt.Focus()
	}
	target := uiInputModeCode
	if cfg := m.com.Config(); cfg != nil && cfg.Options.StartsInPlanMode() {
		target = uiInputModePlan
	}
	if m.mode == target || m.modeAdopted {
		return nil
	}
	// The backend rejects agent switches while a run is active (409). When
	// one is, keep the mode as-is: the server's active agent still matches
	// what the editor shows, and the next Shift+Tab lands back in code mode
	// once the run finishes.
	if m.isAgentBusy() {
		return nil
	}
	return m.setInputMode(target)
}

// setPlanReadyPending records (or clears, with an empty ID) the session that
// has an unconfirmed ready plan.
func (m *UI) setPlanReadyPending(sessionID string) {
	m.planReadySessionID = sessionID
}

// openPlanHandoff replaces the textarea with the inline "switch to code"
// prompt. Dismissing it keeps the pending plan, so the prompt can be reopened
// by pressing enter on an empty editor while still in plan mode.
func (m *UI) openPlanHandoff() {
	inline := dialog.NewPlanHandoffInline(m.com)
	inline.OnConfirm = func(yolo bool) tea.Cmd {
		// The handoff asks a yes/no question about YOLO, so answer it
		// literally: declining drops the session back to normal.
		if m.yoloActive() != yolo {
			m.setYolo(yolo)
		}
		m.setPlanReadyPending("")
		sessionID := m.session.ID
		cmd := m.setInputMode(uiInputModeCode)
		return func() tea.Msg {
			result := cmd()
			if switched, ok := result.(modeSwitchedMsg); ok {
				switched.continueSessionID = sessionID
				return switched
			}
			return result
		}
	}
	inline.OnRequestChanges = func(feedback string) tea.Cmd {
		return m.sendMessage(feedback)
	}
	m.activeInline = inline
	m.prompt.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	if m.status != nil {
		m.updateLayoutAndSize()
	}
}

// openCheckpointHandoff replaces the textarea with the inline prompt asking
// what to do with a previewed checkpoint. Dismissing it keeps the staged
// checkpoint, so the palette still offers keep and discard afterwards.
func (m *UI) openCheckpointHandoff() {
	if m.pendingPreview == nil || m.session == nil {
		return
	}
	// Captured at open time: acceptance has to use the counters computed when
	// this preview was written, so a later change to the staged preview cannot
	// make the adopted checkpoint disagree with the plan that produced it.
	preview := *m.pendingPreview
	inline := dialog.NewCheckpointHandoffInline(m.com)
	inline.OnKeep = func() tea.Cmd { return m.acceptCheckpoint(preview) }
	inline.OnDiscard = func() tea.Cmd { return m.discardCheckpoint(preview.CheckpointID) }
	inline.OnRedo = func(comments string) tea.Cmd { return m.redoCheckpoint(preview.CheckpointID, comments) }
	m.activeInline = inline
	m.prompt.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	if m.status != nil {
		m.updateLayoutAndSize()
	}
}

// acceptCheckpoint adopts the staged checkpoint named by preview.
func (m *UI) acceptCheckpoint(preview compaction.Preview) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	return func() tea.Msg {
		if err := m.com.Workspace.AgentConfirmSummarize(context.Background(), sessionID, preview); err != nil {
			return util.ReportError(err)()
		}
		return discardPreviewMsg{}
	}
}

// abandonPendingPreview drops any staged checkpoint preview that the user left
// unanswered when leaving the session.
func (m *UI) abandonPendingPreview() tea.Cmd {
	if m.pendingPreview == nil {
		return nil
	}
	checkpointID := m.pendingPreview.CheckpointID
	m.pendingPreview = nil
	if _, ok := m.activeInline.(*dialog.CheckpointHandoffInline); ok {
		m.activeInline = nil
		m.prompt.Focus()
	}
	if m.session == nil || checkpointID == "" {
		return nil
	}
	sessionID := m.session.ID
	return func() tea.Msg {
		_ = m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID)
		return nil
	}
}

// discardCheckpoint throws the staged checkpoint away and changes nothing.
func (m *UI) discardCheckpoint(checkpointID string) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	return func() tea.Msg {
		if err := m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID); err != nil {
			return util.ReportError(err)()
		}
		return discardPreviewMsg{}
	}
}

// redoCheckpoint discards the staged checkpoint and writes another with the
// user's notes as the emphasis. The old one has to go first: previews are rows
// in the transcript, so answering twice without discarding would leave the
// session holding checkpoints nobody asked for, each rendering as a summary.
func (m *UI) redoCheckpoint(checkpointID, comments string) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	m.pendingPreview = nil
	return func() tea.Msg {
		if err := m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID); err != nil {
			return util.ReportError(err)()
		}
		fresh, err := m.com.Workspace.AgentSummarizePreview(context.Background(), sessionID, comments)
		if err != nil {
			return util.ReportError(err)()
		}
		return previewCheckpointMsg{preview: fresh}
	}
}

// handleAgentNotification translates domain agent events into desktop
// notifications using the UI notification backend.
// compactionVisible reports whether the in-flight compaction note describes
// the session the user is looking at. A compaction keeps running when they
// switch away, and its status must not follow them to the next session.
func (m *UI) compactionVisible() bool {
	return m.summarizingNote != "" && m.session != nil && m.summarizingNoteSession == m.session.ID
}

func (m *UI) handleAgentNotification(n notify.Notification) tea.Cmd {
	var cmds []tea.Cmd
	switch n.Type {
	case notify.TypeAgentFinished:
		cmds = append(cmds, m.sendNotification(notification.Notification{
			Title:   "Crush is waiting...",
			Message: fmt.Sprintf("Agent's turn completed in \"%s\"", n.SessionTitle),
		}))
		// Show what the stored balance says right away, and fetch again:
		// the refresh for the turn's last response is only kicked off once
		// its request finishes, so it may still be in flight here.
		m.updateHyperCredits()
		if m.com.IsHyper() {
			cmds = append(cmds, m.fetchHyperCredits())
		}
	case notify.TypeAgentError:
		// Terminal edge like TypeAgentFinished; fall through to the
		// busy/queue refresh below.
		m.endPendingTurn(n.SessionID)
	case notify.TypeReAuthenticate:
		return m.handleReAuthenticate(n.ProviderID)
	case notify.TypeAWSSSOAuth:
		return m.handleAWSSSOAuth(n.AWSSOCommand, n.AWSSOURL)
	case notify.TypeAWSSSOAuthResult:
		return m.handleAWSSSOAuthResult(n.Message)
	case notify.TypeSummarizing:
		// While a compaction runs a pill in place of the to-do pill says
		// what it is doing and how far along it is, so minutes of streaming
		// are not mistaken for a hang; when it ends the toast reports the
		// outcome. The session update refreshes the context meter.
		if m.session == nil || n.SessionID != m.session.ID {
			return nil
		}
		prevPillsHeight := m.pillsAreaHeight()
		if n.Done {
			m.summarizingNote = ""
			m.summarizingNoteSession = ""
		} else {
			m.summarizingNote = n.Progress
			m.summarizingNoteSession = n.SessionID
		}
		if m.pillsAreaHeight() != prevPillsHeight {
			m.updateLayoutAndSize()
		} else {
			m.renderPills()
		}
		m.invalidateFrames()
		if !n.Done {
			return m.ensureAnimating()
		}
		if n.Progress == "" {
			return nil
		}
		return util.ReportInfo(n.Progress)
	default:
		return nil
	}
	// TypeAgentFinished / TypeAgentError are the busy→idle edge: the agent
	// clears its active request before publishing precisely so observers
	// can re-probe. Drop the memoized busy state and re-fetch it and the
	// prompt queue off-thread.
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *UI) handleReAuthenticate(providerID string) tea.Cmd {
	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}
	providerCfg, ok := cfg.Providers.Get(providerID)
	if !ok {
		return nil
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return nil
	}
	return m.openAuthenticationDialog(providerCfg.ToProvider(), cfg.Models[agentCfg.Model], agentCfg.Model)
}

// handleAWSSSOAuth opens the AWS SSO progress dialog (or updates the SSO URL
// on an already-open one). The refresh command runs in the coordinator; this
// dialog is a display surface driven by agent notifications.
func (m *UI) handleAWSSSOAuth(command, url string) tea.Cmd {
	// Update the URL on an already-open dialog.
	if existing := m.dialog.Dialog(dialog.AWSSSOID); existing != nil {
		if awsDlg, ok := existing.(*dialog.AWSSSO); ok && url != "" {
			awsDlg.SetURL(url)
		}
		m.dialog.BringToFront(dialog.AWSSSOID)
		return nil
	}
	if command == "" {
		return nil
	}
	dlg, cmd := dialog.NewAWSSSO(m.com, command)
	if url != "" {
		dlg.SetURL(url)
	}
	m.dialog.OpenDialogWithGrace(dlg)
	return cmd
}

// handleAWSSSOAuthResult finishes the AWS SSO dialog once the refresh command
// exits: it closes on success or shows the error so the user can dismiss it.
func (m *UI) handleAWSSSOAuthResult(errMsg string) tea.Cmd {
	existing := m.dialog.Dialog(dialog.AWSSSOID)
	if existing == nil {
		return nil
	}
	awsDlg, ok := existing.(*dialog.AWSSSO)
	if !ok {
		return nil
	}
	if errMsg == "" {
		// Success: the turn retries transparently, so no need to linger.
		m.dialog.CloseDialog(dialog.AWSSSOID)
		return nil
	}
	awsDlg.Finish(errMsg)
	return nil
}

// newSession clears the current session state and prepares for a new session.
// The actual session creation happens when the user sends their first message.
// Returns a command to reload prompt history.
func (m *UI) newSession() tea.Cmd {
	if !m.hasSession() {
		return nil
	}

	// The terminal belongs to the session it was opened in: hide it while
	// its process keeps running in the background.
	detachCmd := m.detachTerminal()
	previewCmd := m.abandonPendingPreview()
	planCmd := m.resetPlanModeState()
	m.turnOutcome = ""
	// A load still in flight must not bring the session back.
	m.abandonSessionLoad()
	m.session = nil
	m.lastAssistantModel = config.SelectedModel{}
	m.sidebarOffset = 0
	m.sessionFiles = nil
	m.sessionFileReads = nil
	m.setState(uiLanding, uiFocusEditor)
	m.prompt.Focus()
	m.chat.Blur()
	m.chat.ClearMessages()
	m.pillsExpanded = false
	m.pillsAutoExpanded = false
	m.promptQueue.Reset()
	m.promptQueueCheckedAt = time.Now()
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	m.pillsView = ""
	m.historyReset()
	agenttools.ResetCache()
	return tea.Batch(
		detachCmd,
		previewCmd,
		planCmd,
		func() tea.Msg {
			m.com.Workspace.LSPStopAll(context.Background())
			return nil
		},
		m.loadPromptHistory(),
		m.reportCurrentSession(""),
		m.scheduleMemRelease(),
	)
}

// checkBangModeAfterPaste engages bang mode when pasted text starts with
// optional whitespace followed by "!". It strips the prefix and adjusts
// the cursor, mirroring the keypress bang-mode entry logic.
func (m *UI) checkBangModeAfterPaste() {
	if m.bangMode {
		return
	}
	val := m.prompt.Value()
	trimmed := strings.TrimLeftFunc(val, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "!") {
		return
	}
	m.bangMode = true
	m.bangWasEmpty = true
	stripped := trimmed[1:]
	m.prompt.SetValue(stripped)
	col := m.prompt.Column()
	m.prompt.SetCursorColumn(max(0, col-(len(val)-len(stripped))))
	m.setEditorPrompt(m.permModeCached())
}

// handlePasteMsg handles a paste message.
func (m *UI) handlePasteMsg(msg tea.PasteMsg) tea.Cmd {
	// The focused terminal takes the paste; a terminal the user tabbed away
	// from does not, so the paste lands in the focused view instead.
	if m.terminalHasKeyboard() {
		return m.handleTerminalMsg(msg)
	}

	if m.focus != uiFocusEditor {
		return nil
	}

	if hasPasteExceededThreshold(msg) {
		return func() tea.Msg {
			content := []byte(msg.Content)
			if int64(len(content)) > common.MaxAttachmentSize {
				return util.ReportWarn("Paste is too big (>5mb)")
			}
			name := fmt.Sprintf("paste_%d.txt", m.pasteIdx())
			mimeBufferSize := min(512, len(content))
			mimeType := http.DetectContentType(content[:mimeBufferSize])
			return message.Attachment{
				FileName: name,
				FilePath: name,
				MimeType: mimeType,
				Content:  content,
			}
		}
	}

	// Attempt to parse pasted content as file paths. If possible to parse,
	// all files exist and are valid, add as attachments.
	// Otherwise, paste as text.
	paths := fsext.ParsePastedFiles(msg.Content)
	allExistsAndValid := func() bool {
		if len(paths) == 0 {
			return false
		}
		for _, path := range paths {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return false
			}
			if !common.IsImagePath(path) && !common.IsAudioPath(path) {
				return false
			}
		}
		return true
	}
	if !allExistsAndValid() {
		prevHeight := m.prompt.Height()
		cmd := m.updateTextareaWithPrevHeight(msg, prevHeight)
		m.checkBangModeAfterPaste()
		return cmd
	}
	if !m.currentModelSupportsImages() && slices.ContainsFunc(paths, common.IsImagePath) {
		return util.ReportWarn("The current model does not support image attachments")
	}
	if !m.currentModelSupportsAudio() && slices.ContainsFunc(paths, common.IsAudioPath) {
		return util.ReportWarn("The current model does not support audio attachments")
	}

	var cmds []tea.Cmd
	for _, path := range paths {
		cmds = append(cmds, m.handleFilePathPaste(path))
	}
	return tea.Batch(cmds...)
}

func hasPasteExceededThreshold(msg tea.PasteMsg) bool {
	var (
		lineCount = 0
		colCount  = 0
	)
	for line := range strings.SplitSeq(msg.Content, "\n") {
		lineCount++
		colCount = max(colCount, len(line))

		if lineCount > pasteLinesThreshold || colCount > pasteColsThreshold {
			return true
		}
	}
	return false
}

// handleFilePathPaste handles a pasted file path.
func (m *UI) handleFilePathPaste(path string) tea.Cmd {
	return func() tea.Msg {
		fileInfo, err := os.Stat(path)
		if err != nil {
			return util.ReportError(err)
		}
		if fileInfo.IsDir() {
			return util.ReportWarn("Cannot attach a directory")
		}
		if fileInfo.Size() > common.MaxAttachmentSize {
			return util.ReportWarn("File is too big (>5mb)")
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return util.ReportError(err)
		}

		mimeBufferSize := min(512, len(content))
		mimeType := http.DetectContentType(content[:mimeBufferSize])
		fileName := filepath.Base(path)
		return message.Attachment{
			FilePath: path,
			FileName: fileName,
			MimeType: mimeType,
			Content:  content,
		}
	}
}

// pasteTextFromClipboard reads text from the system clipboard and returns a
// tea.PasteMsg so it flows through the same paste logic as bracketed paste.
func (m *UI) pasteTextFromClipboard() tea.Msg {
	textData, err := clipboard.Read(clipboard.FormatText)
	if err != nil || len(textData) == 0 {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  "Clipboard is empty or does not contain text",
		}
	}
	return tea.PasteMsg{Content: string(textData)}
}

// pasteImageFromClipboard reads image data from the system clipboard and
// creates an attachment. If no image data is found, it falls back to
// interpreting clipboard text as a file path.
func (m *UI) pasteImageFromClipboard() tea.Msg {
	if !m.currentModelSupportsImages() {
		return util.NewWarnMsg("The current model does not support image attachments")
	}
	imageData, err := clipboard.Read(clipboard.FormatImage)
	if int64(len(imageData)) > common.MaxAttachmentSize {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  "File too large, max 5MB",
		}
	}
	name := fmt.Sprintf("paste_%d.png", m.pasteIdx())
	if err == nil {
		return message.Attachment{
			FilePath: name,
			FileName: name,
			MimeType: mimeOf(imageData),
			Content:  imageData,
		}
	}

	textData, textErr := clipboard.Read(clipboard.FormatText)
	if textErr != nil || len(textData) == 0 {
		return nil // Clipboard is empty or does not contain an image
	}

	path := strings.TrimSpace(string(textData))
	path = strings.ReplaceAll(path, "\\ ", " ")
	if _, statErr := os.Stat(path); statErr != nil {
		return nil // Clipboard does not contain an image or valid file path
	}

	if !common.IsImagePath(path) {
		return util.NewInfoMsg("File type is not a supported image format")
	}

	fileInfo, statErr := os.Stat(path)
	if statErr != nil {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("Unable to read file: %v", statErr),
		}
	}
	if fileInfo.Size() > common.MaxAttachmentSize {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  "File too large, max 5MB",
		}
	}

	content, readErr := os.ReadFile(path)
	if readErr != nil {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("Unable to read file: %v", readErr),
		}
	}

	return message.Attachment{
		FilePath: path,
		FileName: filepath.Base(path),
		MimeType: mimeOf(content),
		Content:  content,
	}
}

var pasteRE = regexp.MustCompile(`paste_(\d+).txt`)

func (m *UI) pasteIdx() int {
	result := 0
	for _, at := range m.attachments.List() {
		found := pasteRE.FindStringSubmatch(at.FileName)
		if len(found) == 0 {
			continue
		}
		idx, err := strconv.Atoi(found[1])
		if err == nil {
			result = max(result, idx)
		}
	}
	return result + 1
}

// drawSessionDetails draws the session details in compact mode.
// detailsHintAt reports whether x, y lies on the compact header's hint
// that opens and closes the details panel.
func (m *UI) detailsHintAt(x, y int) bool {
	return m.state == uiChat && m.isCompact && image.Pt(x, y).In(m.header.hintArea)
}

// detailsPanelAt reports whether x, y lies on the details panel open over
// the chat.
func (m *UI) detailsPanelAt(x, y int) bool {
	return m.state == uiChat && m.isCompact && m.detailsOpen && image.Pt(x, y).In(m.detailsPanel)
}

func (m *UI) drawSessionDetails(scr uv.Screen, area uv.Rectangle) {
	m.detailsPanel = image.Rectangle{}
	if m.session == nil {
		return
	}

	s := m.com.Styles

	width := area.Dx() - s.CompactDetails.View.GetHorizontalFrameSize()
	height := area.Dy() - s.CompactDetails.View.GetVerticalFrameSize()

	title := s.CompactDetails.Title.Width(width).MaxHeight(2).Render(m.session.Title)
	version := s.CompactDetails.Version.Width(width).AlignHorizontal(lipgloss.Right).Render(version.Version)

	// Spacers go first when the terminal is short, so the sections keep
	// as many rows as possible. The sections normally leave a spare row
	// so the panel stops short of the editor; a short terminal spends it
	// on an item too.
	detailsHeader := lipgloss.JoinVertical(lipgloss.Left, title, "", m.modelInfo(width), "")
	remainingHeight := height - lipgloss.Height(detailsHeader) - lipgloss.Height(version)
	sectionChrome := 3 // section title, spacing and the spare row
	if remainingHeight < 3 {
		detailsHeader = lipgloss.JoinVertical(lipgloss.Left, title, m.modelInfo(width))
		remainingHeight = height - lipgloss.Height(detailsHeader) - lipgloss.Height(version)
		sectionChrome = 2
	}

	const maxSectionWidth = 50
	// Subagents take the leading column when any exist, since a running
	// subagent is the one thing here that changes while you watch.
	subAgents := m.subAgentStatuses()
	columns := 4
	if len(subAgents) > 0 {
		columns++
	}
	sectionWidth := max(1, min(maxSectionWidth, (width-(columns-1))/columns)) // one space between columns
	maxItemsPerSection := remainingHeight - sectionChrome

	var sections string
	if maxItemsPerSection >= 1 {
		lspSection := m.lspInfo(sectionWidth, maxItemsPerSection, false)
		mcpSection := m.mcpInfo(sectionWidth, maxItemsPerSection, false)
		skillsSection := m.skillsInfo(sectionWidth, maxItemsPerSection, false)
		filesSection := m.filesInfo(m.com.Workspace.WorkingDir(), sectionWidth, maxItemsPerSection, false)
		sections = lipgloss.JoinHorizontal(lipgloss.Top, filesSection, " ", lspSection, " ", mcpSection, " ", skillsSection)
		if len(subAgents) > 0 {
			sections = lipgloss.JoinHorizontal(lipgloss.Top, m.subAgentsInfo(subAgents, sectionWidth, maxItemsPerSection, false), " ", sections)
		}
		sections = lipgloss.NewStyle().MaxWidth(width).MaxHeight(remainingHeight).Render(sections)
	}
	body := []string{detailsHeader, version}
	if sections != "" {
		body = []string{detailsHeader, sections, version}
	}
	panel := s.CompactDetails.View.
		Width(area.Dx()).
		Render(lipgloss.JoinVertical(lipgloss.Left, body...))
	m.detailsPanel = image.Rect(area.Min.X, area.Min.Y, area.Max.X, area.Min.Y+lipgloss.Height(panel)).Intersect(area)
	uv.NewStyledString(panel).Draw(scr, area)
}

func (m *UI) runMCPPrompt(clientID, promptID string, arguments map[string]string) tea.Cmd {
	load := func() tea.Msg {
		prompt, err := m.com.Workspace.GetMCPPrompt(clientID, promptID, arguments)
		if err != nil {
			// TODO: make this better
			return util.ReportError(err)()
		}

		if prompt == "" {
			return nil
		}
		return sendMessageMsg{
			Content: prompt,
		}
	}

	var cmds []tea.Cmd
	if cmd := m.dialog.StartLoading(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, load, func() tea.Msg {
		return closeDialogMsg{}
	})

	return tea.Sequence(cmds...)
}

// handleStateChanged reacts to an MCP state change: the memoized sidebar
// states refresh off-thread (an authoritative re-fetch rather than the event
// payload, so a missed field cannot drift), the coordinator rebuilds to pick
// up newly registered tools, and the MCP prompts reload.
func (m *UI) handleStateChanged() []tea.Cmd {
	return []tea.Cmd{
		m.requestMCPRefresh(),
		m.updateAgentModelCmd(func() tea.Msg {
			m.com.Workspace.UpdateAgentModel(context.Background())
			return nil
		}),
		m.loadMCPrompts,
	}
}

func refreshMCPCmd(kind string, refresh func(context.Context, string) error, name string) tea.Cmd {
	return func() tea.Msg {
		if err := refresh(context.Background(), name); err != nil {
			slog.Error("Failed to refresh MCP "+kind, "name", name, "error", err)
		}
		return nil
	}
}

func (m *UI) copyChatHighlight() tea.Cmd {
	text := m.chat.HighlightContent()
	return common.CopyToClipboardWithCallback(
		text,
		"Selected text copied to clipboard",
		func() tea.Msg {
			m.chat.ClearMouse()
			return nil
		},
	)
}

func (m *UI) enableDockerMCP() tea.Msg {
	ctx := context.Background()
	if err := m.com.Workspace.EnableDockerMCP(ctx); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP enabled and started successfully")
}

func (m *UI) disableDockerMCP() tea.Msg {
	if err := m.com.Workspace.DisableDockerMCP(); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP disabled successfully")
}

// renderLogo renders the Crush logo with the given styles and dimensions.
func renderLogo(t *styles.Styles, compact, hyper bool, width int) string {
	return logo.Render(t.Logo.GradCanvas, version.Version, compact, logo.Opts{
		FieldColor:   t.Logo.FieldColor,
		TitleColorA:  t.Logo.TitleColorA,
		TitleColorB:  t.Logo.TitleColorB,
		CharmColor:   t.Logo.CharmColor,
		VersionColor: t.Logo.VersionColor,
		Width:        width,
		Hyper:        hyper,
	})
}

// markDispatchRunning puts the dispatch item for this label back into its
// working state after its subagent was reopened with a follow-up. A label
// can be reused, and only its latest dispatch is the one reopened.
func (m *UI) markDispatchRunning(label string) {
	if label == "" {
		return
	}
	for i := m.chat.Len() - 1; i >= 0; i-- {
		item, ok := m.chat.MessageItemAt(i).(*chat.AgentToolMessageItem)
		if ok && item.DispatchLabel() == label {
			item.MarkDispatchRunning()
			break
		}
	}
	m.animClock.frozen = false
}

// markDispatchReported stops the spinner on the agent_dispatch item that
// launched the subagent with this label.
func (m *UI) markDispatchReported(label string) {
	if label == "" {
		return
	}
	for i := range m.chat.Len() {
		item, ok := m.chat.MessageItemAt(i).(*chat.AgentToolMessageItem)
		if ok && item.DispatchLabel() == label {
			item.MarkDispatchReported()
		}
	}
}

// previewCheckpointMsg carries a staged checkpoint back from the workspace so
// the model can hold it for the accept/discard commands.
type previewCheckpointMsg struct{ preview compaction.Preview }

// discardPreviewMsg clears the staged checkpoint once it has been accepted or
// thrown away, so the palette stops offering a decision that is already made.
type discardPreviewMsg struct{}
