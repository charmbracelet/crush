package dialog

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// ActionClose is a message to close the current dialog.
type ActionClose struct{}

// ActionQuit is a message to quit the application.
type ActionQuit = tea.QuitMsg

// ActionOpenDialog is a message to open a dialog.
type ActionOpenDialog struct {
	DialogID string
}

// ActionSelectSession is a message indicating a session has been selected.
type ActionSelectSession struct {
	Session session.Session
}

// ActionSelectModel is a message indicating a model has been selected.
type ActionSelectModel struct {
	Provider       catwalk.Provider
	Model          config.SelectedModel
	ModelType      config.SelectedModelType
	ReAuthenticate bool
}

// Router actions.
type (
	// ActionSelectRouter activates a router in place of the large model.
	ActionSelectRouter struct {
		Name string
	}
	// ActionEditRouter opens the router editor. An empty Name creates a
	// new router.
	ActionEditRouter struct {
		Name string
	}
	// ActionSaveRouter persists a router. OrigName is the router's name
	// before editing (empty for a new router).
	ActionSaveRouter struct {
		OrigName string
		Name     string
		Router   config.RouterConfig
	}
	// ActionDeleteRouter removes a router.
	ActionDeleteRouter struct {
		Name string
	}
	// ActionPickRouterModel asks for a model picker for an editor field.
	ActionPickRouterModel struct {
		Target string
	}
	// ActionRouterModelPicked carries the picker's choice back to the
	// router editor.
	ActionRouterModelPicked struct {
		Target string
		Model  config.SelectedModel
	}
)

// Messages for commands
type (
	ActionNewSession              struct{}
	ActionToggleHelp              struct{}
	ActionToggleCompactMode       struct{}
	ActionToggleThinking          struct{}
	ActionTogglePills             struct{}
	ActionExternalEditor          struct{}
	ActionToggleYoloMode          struct{}
	ActionToggleSysadminMode      struct{}
	ActionToggleAutoMode          struct{}
	ActionToggleNotifications     struct{}
	ActionSelectNotificationStyle struct {
		Style string
	}
	ActionSelectVerbosity struct {
		Verbosity config.Verbosity
	}
	ActionToggleTransparentBackground struct{}
	ActionToggleMouseSupport          struct{}
	ActionSwitchTheme                 struct {
		Theme string
	}
	ActionPreviewTheme struct {
		Theme string
	}
	ActionRevertThemePreview  struct{}
	ActionPreviewThemePalette struct {
		Base    string
		Palette styles.Palette
	}
	ActionSaveThemePalette struct {
		Name    string
		Base    string
		Palette styles.Palette
	}
	ActionEditTheme struct {
		Name string
	}
	ActionRevertThemePalette    struct{}
	ActionRevertOverriddenTheme struct {
		Name string
	}
	ActionCreateTheme struct {
		Name string
		Base string
	}
	ActionRenameTheme struct {
		OldName string
		NewName string
	}
	ActionDeleteTheme struct {
		Name string
	}
	ActionInitializeProject struct{}
	// ActionSummarize compacts a session. Arguments and Args follow the
	// custom-command pattern: Arguments describes what to collect before
	// compacting, a non-nil Args marks that the values arrived, and
	// Instructions carries the user's emphasis for the checkpoint.
	ActionSummarize struct {
		SessionID    string
		Arguments    []commands.Argument
		Args         map[string]string
		Instructions string
	}

	// ActionRestoreSummarize undoes the last compaction of a session, bringing
	// back the messages its checkpoint replaced.
	ActionRestoreSummarize struct {
		SessionID string
	}

	// ActionPreviewSummarize writes a checkpoint without adopting it, so the
	// user can read what would be kept before the session gives up the text it
	// replaces. Accepting and discarding are separate actions because the
	// answer may not arrive until later: the preview stays staged until then.
	ActionPreviewSummarize struct {
		SessionID    string
		Arguments    []commands.Argument
		Args         map[string]string
		Instructions string
	}

	// ActionAcceptPreview adopts a staged checkpoint. Preview carries the
	// counters computed when it was written, so acceptance cannot disagree
	// with the plan that produced the text.
	ActionAcceptPreview struct {
		SessionID string
		Preview   compaction.Preview
	}

	// ActionDiscardPreview throws away a staged checkpoint. The session was
	// never pointed at it, which is the whole safety of previewing.
	ActionDiscardPreview struct {
		SessionID    string
		CheckpointID string
	}
	// ActionSelectReasoningEffort is a message indicating a reasoning effort
	// has been selected.
	ActionSelectReasoningEffort struct {
		Effort string
	}
	// ActionSelectMode switches to the mode picked in the mode menu.
	ActionSelectMode struct {
		Mode Mode
	}
	// ActionSetDefaultMode makes the mode picked with shift in the mode
	// menu the one Crush starts in.
	ActionSetDefaultMode struct {
		Mode Mode
	}
	// ActionPermissionResponse carries the user's decision on a
	// permission request.
	ActionPermissionResponse struct {
		Permission permission.PermissionRequest
		Action     PermissionAction
	}
	// Messages for the integrated pinentry dialog.
	ActionPinentrySubmit struct {
		RequestID string
		Secret    string
	}
	ActionPinentryCancel struct {
		RequestID string
	}
	// Messages for the integrated SSH askpass dialog. The secret only
	// ever travels through ActionSSHSubmit to the workspace, mirroring
	// how the permission dialog resolves its requests.
	ActionSSHSubmit struct {
		RequestID string
		Secret    string
	}
	ActionSSHCancel struct {
		RequestID string
	}
	// Messages for the terminals dialog.
	ActionOpenTerminal struct {
		Session *shell.InteractiveSession
	}
	ActionKillTerminal struct {
		Session *shell.InteractiveSession
	}
	// ActionRunCustomCommand is a message to run a custom command.
	ActionRunCustomCommand struct {
		Content   string
		Arguments []commands.Argument
		Args      map[string]string // Actual argument values
		Skill     *skills.Skill     // Set when this is a skill command
	}
	// ActionAttachSkill is sent when a skill is selected from the commands
	// dialog to be attached to the conversation as a markdown attachment.
	ActionAttachSkill struct {
		ID   string
		Name string
	}
	// ActionRunPluginCommand runs a palette command a plugin declared,
	// once its arguments are filled in.
	ActionRunPluginCommand struct {
		Name        string
		Title       string
		Description string
		Arguments   []commands.Argument
		Args        map[string]string // Actual argument values
	}
	// ActionRunMCPPrompt is a message to run a custom command.
	ActionRunMCPPrompt struct {
		Title       string
		Description string
		PromptID    string
		ClientID    string
		Arguments   []commands.Argument
		Args        map[string]string // Actual argument values
	}
	// ActionEnableDockerMCP is a message to enable Docker MCP.
	ActionEnableDockerMCP struct{}
	// ActionDisableDockerMCP is a message to disable Docker MCP.
	ActionDisableDockerMCP struct{}

	// ActionTerminalInput carries interactive terminal input. The apply
	// function queues it for the child without blocking; the model runs it
	// on the update loop so keystrokes reach the child in order.
	ActionTerminalInput struct {
		Apply func()
	}

	// ActionTerminalKill asks the model to terminate the interactive
	// session's process. The result still arrives through the exit
	// message path.
	ActionTerminalKill struct{}

	// ActionTerminalFullscreen asks the model to toggle the terminal
	// between the docked panel and a full-window overlay.
	ActionTerminalFullscreen struct{}

	// ActionTerminalHandover asks the model to move the keyboard of a
	// terminal the agent owns: to the agent when ToAgent, else to the user.
	ActionTerminalHandover struct {
		ToAgent bool
	}

	// ActionTerminalComplete is sent when an interactive terminal's
	// process exited, carrying the final transcript.
	ActionTerminalComplete struct {
		Result TerminalResult
	}
)

// CompactInstructionsArg is the argument the compact dialog collects the
// user's emphasis under, so the collected value can be read back there.
const CompactInstructionsArg = "instructions"

// Messages for MCP OAuth authentication dialog.
type (
	// ActionMCPAuthStarted is sent when the user approves authentication
	// for an MCP server. The UI should initiate the actual auth flow
	// using the provided context, which the dialog will cancel if the
	// user closes it.
	ActionMCPAuthStarted struct {
		Name string
		Ctx  context.Context
	}

	// ActionMCPAuthComplete is sent when MCP authentication succeeds.
	ActionMCPAuthComplete struct {
		Name string
	}

	// ActionMCPAuthErrored is sent when MCP authentication fails.
	ActionMCPAuthErrored struct {
		Name  string
		Error error
	}
)

// Messages for API key input dialog.
type (
	ActionChangeAPIKeyState struct {
		State APIKeyInputState
	}
)

// Messages for OAuth2 device flow dialog.
type (
	// ActionInitiateOAuth is sent when the device auth is initiated
	// successfully.
	ActionInitiateOAuth struct {
		DeviceCode      string
		UserCode        string
		ExpiresIn       int
		VerificationURL string
		Interval        int
	}

	// ActionCompleteOAuth is sent when the device flow completes successfully.
	ActionCompleteOAuth struct {
		Token *oauth.Token
	}

	// ActionOAuthErrored is sent when the device flow encounters an error.
	ActionOAuthErrored struct {
		Error error
	}

	// ActionCloseOAuth closes the OAuth dialog and runs the given cleanup
	// command, cancelling any in-flight authorization. It exists so a
	// dismissed dialog does not leave a poller or loopback listener
	// running in the background.
	ActionCloseOAuth struct {
		Cmd tea.Cmd
	}

	// ActionSelectAuthMethod is sent when the user picks how to
	// authenticate a provider that supports both OAuth and API keys.
	ActionSelectAuthMethod struct {
		Provider  catwalk.Provider
		Model     config.SelectedModel
		ModelType config.SelectedModelType
		UseOAuth  bool
	}
)

// ActionCmd represents an action that carries a [tea.Cmd] to be passed to the
// Bubble Tea program loop.
type ActionCmd struct {
	Cmd tea.Cmd
}

// ActionHighlight carries the command to run after a click that acted on
// nothing, such as one between a picker's rows. Unlike [ActionCmd], it
// leaves a quick next click on the same cell to the dialog.
type ActionHighlight struct {
	Cmd tea.Cmd
}

// ActionFilePickerSelected is a message indicating a file has been selected in
// the file picker dialog.
type ActionFilePickerSelected struct {
	Path string
}

// Cmd returns a command that reads the file at path and sends a
// [message.Attachement] to the program.
func (a ActionFilePickerSelected) Cmd() tea.Cmd {
	path := a.Path
	if path == "" {
		return nil
	}
	return func() tea.Msg {
		isFileLarge, err := common.IsFileTooBig(path, common.MaxAttachmentSize)
		if err != nil {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("unable to read the image: %v", err),
			}
		}
		if isFileLarge {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  "file too large, max 5MB",
			}
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("unable to read the image: %v", err),
			}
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
