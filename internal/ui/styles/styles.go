// Package styles define styling and theming for the project.
package styles

import (
	"encoding/json"
	"fmt"
	"image/color"
	"log/slog"
	"strings"

	"charm.land/bubbles/v2/filepicker"
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v3"
	"github.com/charmbracelet/crush/internal/ui/diffview"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	CheckIcon       string = "✓"
	SpinnerIcon     string = "⋯"
	LoadingIcon     string = "⟳"
	ModelIcon       string = "◇"
	HypercreditIcon string = "◆"

	// GitBranchIcon is the Powerline branch glyph, shown only with Nerd Fonts.
	GitBranchIcon string = "\ue0a0"

	ArrowRightIcon string = "→"

	// CodespanPadding is the padding rendered around inline code spans in
	// markdown. It displays identically to the blank padding it replaced,
	// but selection copies recognize it and turn it back into the original
	// backticks (see list.HighlightContent). It never reaches the terminal,
	// which gets plain spaces instead (see common.BlankCodespanPadding).
	//
	// It is a no-break space tagged with the text-presentation variation
	// selector (U+FE0E): the pair is a single one-cell grapheme that
	// renders as a blank and, being non-breaking, keeps word wrap from
	// tearing a codespan between its padding and its text. The selector
	// makes the sentinel distinct from a real no-break space in message
	// text (pasted text, some LLM output), which a selection copy must
	// preserve verbatim.
	//
	// The selector must be U+FE0E, not the emoji-presentation U+FE0F:
	// ansi.StringWidth measures any cluster ending in U+FE0F as two
	// cells wide, while terminals render it as one, and that mismatch
	// makes the frame differ repaint the line on every frame (visible
	// as flicker).
	CodespanPadding string = "\u00a0\ufe0e"

	ToolPending string = "●"
	ToolSuccess string = "✓"
	ToolError   string = "×"

	RadioOn  string = "◉"
	RadioOff string = "○"

	BorderThin  string = "│"
	BorderThick string = "▌"

	SectionSeparator string = "─"

	TodoCompletedIcon  string = "✓"
	TodoPendingIcon    string = "•"
	TodoInProgressIcon string = "→"

	ImageIcon  string = "■"
	TextIcon   string = "≡"
	SkillIcon  string = "▲"
	RemoveIcon string = "✕"

	ColorSwatchIcon string = "■"

	ScrollbarThumb string = "┃"
	ScrollbarTrack string = "│"

	ChannelIcon string = "↳"

	// LSP severity icons are Nerd Font glyphs, shown only when the terminal
	// is expected to render them. Each glyph carries a trailing space as a
	// separator from the count that follows it. Terminals without Nerd
	// Font support fall back to the letters E, W, I, and H through
	// nerdfont.Glyph at the call sites, which supply their own spacing.
	LSPErrorIcon   string = "\U000F0159 " // nf-md-close_circle
	LSPWarningIcon string = "\U000F0028 " // nf-md-alert
	LSPInfoIcon    string = "\U000F02FC " // nf-md-information
	LSPHintIcon    string = "\U000F0335 " // nf-md-bug_outline
)

const (
	defaultMargin     = 2
	defaultListIndent = 2
)

type Styles struct {
	// ANSI holds the 16 standard ANSI colors (0-7 normal, 8-15 bright)
	// used to remap legible colors onto raw terminal output, such as the
	// output of bang-mode shell commands. Terminal programs emit the
	// basic 16-color SGR codes (red, green, blue, …) and leave the actual
	// colors up to the terminal; without this palette they fall through
	// to the user's terminal defaults, which are often illegible on
	// Crush's background. Defining them here keeps output readable and
	// on-brand regardless of terminal configuration.
	ANSI [16]color.Color

	// Header
	Header struct {
		Charm             lipgloss.Style // Style for "Charm™" label
		Diagonals         lipgloss.Style // Style for diagonal separators (╱)
		Percentage        lipgloss.Style // Style for context percentage
		HypercreditIcon   lipgloss.Style // Style for Hypercredit count (◆ N)
		Keystroke         lipgloss.Style // Style for keystroke hints (e.g., "ctrl+d")
		KeystrokeTip      lipgloss.Style // Style for keystroke action text (e.g., "open", "close")
		WorkingDir        lipgloss.Style // Style for current working directory
		GitBranch         lipgloss.Style // Style for the current git branch name
		Separator         lipgloss.Style // Style for separator dots (•)
		Wrapper           lipgloss.Style // Outer container for the entire header row
		LogoGradCanvas    lipgloss.Style // Canvas for the compact "CRUSH" gradient
		LogoGradFromColor color.Color    // "CRUSH" wordmark gradient start
		LogoGradToColor   color.Color    // "CRUSH" wordmark gradient end
	}

	CompactDetails struct {
		View    lipgloss.Style
		Version lipgloss.Style
		Title   lipgloss.Style
	}

	// Tool calls
	ToolCallSuccess lipgloss.Style

	// Text selection
	TextSelection lipgloss.Style

	// Markdown & Chroma
	Markdown      ansi.StyleConfig
	QuietMarkdown ansi.StyleConfig
	PlanMarkdown  ansi.StyleConfig

	// Inputs
	TextInput textinput.Styles

	// Help
	Help help.Styles

	// Diff
	Diff diffview.Style

	// FilePicker
	FilePicker filepicker.Styles

	// Buttons
	Button struct {
		Focused lipgloss.Style
		Blurred lipgloss.Style
		// Inactive styles buttons of a prompt that is not in the
		// active pane: slightly lighter than Blurred so the choices
		// stay legible while the chat has focus.
		Inactive lipgloss.Style
		Hovered  lipgloss.Style
		Negative lipgloss.Style // Selected negative/destructive action.
	}

	// Editor
	Editor struct {
		Textarea textarea.Styles

		// Normal mode prompt ("> " icon on the first line, "::: " after).
		PromptNormalIconFocused lipgloss.Style
		PromptNormalIconBlurred lipgloss.Style
		PromptNormalFocused     lipgloss.Style
		PromptNormalBlurred     lipgloss.Style

		// Plan mode prompt.
		PromptPlanIconFocused lipgloss.Style
		PromptPlanIconBlurred lipgloss.Style
		PromptPlanDotsFocused lipgloss.Style
		PromptPlanDotsBlurred lipgloss.Style

		// YOLO mode prompt.
		PromptYoloIconFocused lipgloss.Style
		PromptYoloIconBlurred lipgloss.Style
		PromptYoloDotsFocused lipgloss.Style
		PromptYoloDotsBlurred lipgloss.Style

		// Bang mode prompt (" ! " icon + ":::" dots, Turtle color).
		PromptBangIconFocused lipgloss.Style
		PromptBangIconBlurred lipgloss.Style
		PromptBangDotsFocused lipgloss.Style
		PromptBangDotsBlurred lipgloss.Style

		// Question mode prompt (" ? " icon + ":::" dots).
		PromptQuestionIconFocused lipgloss.Style
		PromptQuestionIconBlurred lipgloss.Style

		// Question choice styling.
		QuestionSelected   lipgloss.Style // Active choice text (Dolly).
		QuestionUnselected lipgloss.Style // Inactive header text (Sash).
		QuestionBody       lipgloss.Style // Description/body text.
		QuestionConfirm    lipgloss.Style // Confirm tab title (primary).
		QuestionNote       lipgloss.Style // Saved note text (dimmer than body).
		QuestionCursorBar  lipgloss.Style // Active cursor indicator bar.
		QuestionRadioOn    lipgloss.Style // Selected single-choice radio.
		QuestionRadioOff   lipgloss.Style // Unselected single-choice radio.
		QuestionCheckOn    lipgloss.Style // Checked multi-choice indicator.
		QuestionCheckOff   lipgloss.Style // Unchecked multi-choice indicator.

		// Sysadmin mode prompt (" # " icon + ":::" dots).
		PromptSysadminIconFocused lipgloss.Style
		PromptSysadminIconBlurred lipgloss.Style
		PromptSysadminDotsFocused lipgloss.Style
		PromptSysadminDotsBlurred lipgloss.Style
	}

	// Radio
	Radio struct {
		On    lipgloss.Style
		Off   lipgloss.Style
		Label lipgloss.Style // Text next to a radio button
	}

	// Tabs for batch question forms. Uses uv types for direct
	// screen rendering without lipgloss.
	Tab struct {
		ActiveBorder          uv.Border
		InactiveBorder        uv.Border
		ActiveBorderBlurred   uv.Border
		InactiveBorderBlurred uv.Border
		ActiveStyle           uv.Style
		InactiveStyle         uv.Style
	}

	// Background
	Background color.Color

	// Exit banner
	ExitBanner struct {
		Text  lipgloss.Style // Parting message, session title, and resume command
		Label lipgloss.Style // Session and Continue labels
	}

	// Logo
	Logo struct {
		FieldColor         color.Color
		TitleColorA        color.Color
		TitleColorB        color.Color
		CharmColor         color.Color
		VersionColor       color.Color
		SmallCharm         lipgloss.Style // "Charm™" label in SmallRender
		SmallDiagonals     lipgloss.Style // Diagonal line fill in SmallRender
		GradCanvas         lipgloss.Style // Blank canvas for gradient painting
		SmallGradFromColor color.Color    // Small "Crush" wordmark gradient start
		SmallGradToColor   color.Color    // Small "Crush" wordmark gradient end
	}

	// Working indicator gradient (spinners/shimmers on assistant "thinking",
	// tool-call pending, CLI generating, startup).
	WorkingGradFromColor color.Color
	WorkingGradToColor   color.Color
	WorkingLabelColor    color.Color // Label text color next to every working spinner
	WorkingTimerColor    color.Color // Elapsed timer suffix color
	CanceledLabelColor   color.Color // Label text color for canceled prompts

	// Section Title
	Section struct {
		Title lipgloss.Style
		Line  lipgloss.Style
	}

	// Initialize
	Initialize struct {
		Header  lipgloss.Style
		Content lipgloss.Style
		Accent  lipgloss.Style
	}

	// LSP
	LSP struct {
		ErrorDiagnostic   lipgloss.Style
		WarningDiagnostic lipgloss.Style
		HintDiagnostic    lipgloss.Style
		InfoDiagnostic    lipgloss.Style
	}

	// Sidebar
	Sidebar struct {
		SessionTitle lipgloss.Style // Current session title at top of sidebar
		WorkingDir   lipgloss.Style // Working directory path (PrettyPath)
	}

	// ModelInfo (model name, provider, reasoning, token/cost summary)
	ModelInfo struct {
		Icon                 lipgloss.Style // Model icon (◇)
		Name                 lipgloss.Style // Model name text
		Provider             lipgloss.Style // "via <provider>" text
		ProviderFallback     lipgloss.Style // Provider on its own second line
		Reasoning            lipgloss.Style // Reasoning effort text
		TokenCount           lipgloss.Style // "(42K)" token count
		TokenPercentage      lipgloss.Style // "42%" percent of context window
		ContextFull          lipgloss.Style // "81% Full" once the window is nearly used up
		EstimatedUsagePrefix lipgloss.Style // "~" prefix for estimated usage
		Cost                 lipgloss.Style // "$0.42" cost readout
		HypercreditIcon      lipgloss.Style // Hypercredit icon (◆)
		HypercreditText      lipgloss.Style // Remaining Hypercredits text
	}

	// Resource styles the LSP/MCP/skills sidebar lists: their heading,
	// each row's status icon, name, status text, and truncation hints.
	Resource struct {
		Heading         lipgloss.Style // Section header ("LSPs", "MCPs", "Skills")
		Name            lipgloss.Style // Resource name (e.g. "gopls")
		StatusText      lipgloss.Style // Row status description (e.g. "starting...")
		OfflineIcon     lipgloss.Style // Offline/unstarted/stopped status icon
		WorkingIcon     lipgloss.Style // In-progress icon style with no preset glyph
		DisabledIcon    lipgloss.Style // Disabled status icon
		BusyIcon        lipgloss.Style // Busy/starting status icon
		ErrorIcon       lipgloss.Style // Error status icon
		OnlineIcon      lipgloss.Style // Online/ready status icon
		OnlineText      lipgloss.Style // Online/ready status text (e.g. "connected"), no icon
		NeedsAuthIcon   lipgloss.Style // Needs authentication status icon
		AdditionalText  lipgloss.Style // "None" and "…and N more" text
		CapabilityCount lipgloss.Style // "N tools" / "N prompts" / "N resources"
		RowTitleBase    lipgloss.Style // Base style applied over row titles in common.Status
		RowDescBase     lipgloss.Style // Base style applied over row descriptions in common.Status
		DefaultTitleFg  color.Color    // Default title color when opt is zero
		DefaultDescFg   color.Color    // Default description color when opt is zero
	}

	// Files
	Files struct {
		Path           lipgloss.Style
		Additions      lipgloss.Style
		Deletions      lipgloss.Style
		SectionTitle   lipgloss.Style // "Modified Files" heading
		EmptyMessage   lipgloss.Style // "None" placeholder when no files
		TruncationHint lipgloss.Style // "…and N more" message
	}

	// Chat
	// Messages - chat message item styles
	Messages struct {
		UserBlurred      lipgloss.Style
		UserFocused      lipgloss.Style
		AssistantBlurred lipgloss.Style
		AssistantFocused lipgloss.Style
		NoContent        lipgloss.Style
		Thinking         lipgloss.Style
		ErrorTag         lipgloss.Style
		ErrorTitle       lipgloss.Style
		ErrorDetails     lipgloss.Style
		ToolCallFocused  lipgloss.Style
		ToolCallCompact  lipgloss.Style
		ToolCallBlurred  lipgloss.Style

		// Shell (bang mode) item styles.
		ShellBarFocused    lipgloss.Style // Left vertical bar when focused.
		ShellBarBlurred    lipgloss.Style // Left vertical bar when blurred.
		ShellPrompt        lipgloss.Style // "$" prompt symbol (focused).
		ShellPromptBlurred lipgloss.Style // "$" prompt symbol (blurred).
		ShellCommand       lipgloss.Style // Command text (syntax-highlighted).
		ShellOutput        lipgloss.Style // Plain output text.
		ShellExitCode      lipgloss.Style // Non-zero exit code indicator.
		ShellTruncation    lipgloss.Style // "N more lines" hint.

		SectionHeader lipgloss.Style

		// Plan section styles
		PlanBox lipgloss.Style // Border+padding for the final plan message

		// Compaction section styles
		CompactionScissors lipgloss.Style // "-- >8 --" rule above a session checkpoint
		CompactionHeader   lipgloss.Style // "Session Summary" label
		CompactionNote     lipgloss.Style // What the checkpoint replaced and what stayed

		// Thinking section styles
		ThinkingBox            lipgloss.Style // Background for thinking content
		ThinkingTruncationHint lipgloss.Style // "… (N lines hidden)" hint
		ThinkingFooterTitle    lipgloss.Style // "Thought for" text
		ThinkingFooterDuration lipgloss.Style // Duration value
		AssistantInfoIcon      lipgloss.Style
		AssistantInfoModel     lipgloss.Style
		AssistantInfoProvider  lipgloss.Style
		AssistantInfoDuration  lipgloss.Style
		SubduedHypercreditIcon lipgloss.Style // Subdued ◆ for hypercredit figures within subdued text
		AssistantCanceled      lipgloss.Style // Italic "Canceled" footer

		// Channel message metadata line styles.
		ChannelInfoIcon      lipgloss.Style // Chat-bubble glyph prefix
		ChannelInfoSender    lipgloss.Style // Sender name in channel metadata line
		ChannelInfoProvider  lipgloss.Style // "via <channel>" text
		ChannelInfoTimestamp lipgloss.Style // "at <timestamp>" text
		RecoveryIcon         lipgloss.Style // Glyph of the line about interrupted work
		RecoveryText         lipgloss.Style // "Resumed" and "Stopped"
	}

	// Tool - styles for tool call rendering
	Tool struct {
		// Icon styles with tool status
		IconPending   lipgloss.Style
		IconSuccess   lipgloss.Style
		IconError     lipgloss.Style
		IconCancelled lipgloss.Style

		// Tool name styles
		NameNormal lipgloss.Style // Top-level tool name
		NameNested lipgloss.Style // Nested child tool name (inside Agent/Agentic Fetch)

		// Parameter list styles
		ParamMain   lipgloss.Style
		ParamKey    lipgloss.Style
		Description lipgloss.Style // A tool's own summary of what it is doing

		// Content rendering styles
		ContentLine           lipgloss.Style // Individual content line with background and width
		ContentTruncation     lipgloss.Style // Truncation message "… (N lines)"
		ContentCodeLine       lipgloss.Style // Code line with background and width
		ContentCodeTruncation lipgloss.Style // Code truncation message with bgBase
		ContentCodeBg         color.Color    // Background color for syntax highlighting
		Body                  lipgloss.Style // Body content padding (PaddingLeft(2))

		// Deprecated - kept for backward compatibility
		ContentBg         lipgloss.Style // Content background
		ContentText       lipgloss.Style // Content text
		ContentLineNumber lipgloss.Style // Line numbers in code

		// State message styles
		StateWaiting   lipgloss.Style // "Requesting permission..."
		StateCancelled lipgloss.Style // "Canceled."

		// Error styles
		ErrorTag     lipgloss.Style // ERROR tag
		ErrorMessage lipgloss.Style // Error message text

		// Warning styles (used for permission denied)
		WarnTag     lipgloss.Style // WARN tag
		WarnMessage lipgloss.Style // Warning message text

		// Diff styles
		DiffTruncation lipgloss.Style // Diff truncation message with padding

		// Multi-edit note styles
		NoteTag     lipgloss.Style // NOTE tag (yellow background)
		NoteMessage lipgloss.Style // Note message text

		// Job header styles (for bash jobs)
		JobIconPending lipgloss.Style // Pending job icon (green dark)
		JobIconError   lipgloss.Style // Error job icon (red dark)
		JobIconSuccess lipgloss.Style // Success job icon (green)
		JobToolName    lipgloss.Style // Job tool name "Bash" (blue)
		JobAction      lipgloss.Style // Action text (Start, Output, Kill)
		JobPID         lipgloss.Style // PID text
		JobDescription lipgloss.Style // Description text

		// Terminal tool header styles. The action chip is colored by what
		// the agent did to the session; keystrokes it sent get their own
		// accent.
		TerminalActionStart lipgloss.Style // Start (green)
		TerminalActionWrite lipgloss.Style // Write (info blue)
		TerminalActionRead  lipgloss.Style // Read (muted)
		TerminalActionKill  lipgloss.Style // Kill (red)
		TerminalKeys        lipgloss.Style // Keystrokes the agent sent

		// Agent task styles
		AgentTaskTag lipgloss.Style // Agent task tag (blue background, bold)
		AgentPrompt  lipgloss.Style // Agent prompt text
		AgentName    lipgloss.Style // Subagent first name
		AgentLabel   lipgloss.Style // Label a subagent was dispatched with, after its first name
		AgentMessage lipgloss.Style // Message sent to a subagent

		// Agentic fetch styles
		AgenticFetchPromptTag lipgloss.Style // Agentic fetch prompt tag (green background, bold)

		// Todo styles
		TodoRatio          lipgloss.Style // Todo ratio (e.g., "2/5")
		TodoCompletedIcon  lipgloss.Style // Completed todo icon
		TodoInProgressIcon lipgloss.Style // In-progress todo icon
		TodoPendingIcon    lipgloss.Style // Pending todo icon
		TodoStatusNote     lipgloss.Style // " · completed N" / " · starting task" trailing note
		TodoItem           lipgloss.Style // Todo text in tool-call bodies

		// MCP tools
		MCPName     lipgloss.Style // The mcp name
		MCPToolName lipgloss.Style // The mcp tool name
		MCPArrow    lipgloss.Style // The mcp arrow icon

		// Images and external resources
		ResourceLoadedText      lipgloss.Style
		ResourceLoadedIndicator lipgloss.Style
		ResourceName            lipgloss.Style
		ResourceSize            lipgloss.Style
		MediaType               lipgloss.Style

		// Hooks
		HookLabel        lipgloss.Style // "Hook" label
		HookName         lipgloss.Style // Hook command name
		HookMatcher      lipgloss.Style // Matcher regex pattern
		HookArrow        lipgloss.Style // Arrow indicator
		HookDetail       lipgloss.Style // Decision detail text
		HookOK           lipgloss.Style // "OK" status
		HookDenied       lipgloss.Style // "Denied" status
		HookDeniedLabel  lipgloss.Style // "Hook" label when denied
		HookDeniedReason lipgloss.Style // Denied reason text
		HookRewrote      lipgloss.Style // "Rewrote Input" indicator

		// Action verb colors for tool-call headers.
		ActionCreate  lipgloss.Style // Constructive actions (e.g. "Add", "Create")
		ActionDestroy lipgloss.Style // Destructive actions (e.g. "Remove", "Delete")

		// Tool result helpers.
		ResultEmpty      lipgloss.Style // "No results" placeholder
		ResultTruncation lipgloss.Style // "… and N more" truncation line
		ResultItemName   lipgloss.Style // Item name (left column in result lists)
		ResultItemDesc   lipgloss.Style // Item description (right column)
	}

	// Dialog styles
	Dialog struct {
		Title              lipgloss.Style
		TitleText          lipgloss.Style
		TitleError         lipgloss.Style
		TitleAccent        lipgloss.Style
		TitleLineBase      lipgloss.Style // Base for the gradient ╱╱╱ next to dialog titles
		TitleGradFromColor color.Color    // Default dialog title ╱╱╱ gradient start
		TitleGradToColor   color.Color    // Default dialog title ╱╱╱ gradient end
		// View is the main content area style.
		View          lipgloss.Style
		PrimaryText   lipgloss.Style
		SecondaryText lipgloss.Style
		// HelpView is the line that contains the help.
		HelpView lipgloss.Style
		Help     struct {
			Ellipsis       lipgloss.Style
			ShortKey       lipgloss.Style
			ShortDesc      lipgloss.Style
			ShortSeparator lipgloss.Style
			FullKey        lipgloss.Style
			FullDesc       lipgloss.Style
			FullSeparator  lipgloss.Style
		}

		NormalItem   lipgloss.Style
		SelectedItem lipgloss.Style
		InputPrompt  lipgloss.Style

		// PromptMessage is the friendly description of what an
		// integrated credential prompt (GPG pinentry) is asking for.
		PromptMessage lipgloss.Style
		// PromptKey styles the labeled key rows shown under it.
		PromptKey lipgloss.Style
		// SSHMessage is the friendly description of what an integrated
		// SSH askpass prompt is asking for.
		SSHMessage lipgloss.Style
		// SSHKey styles the labeled account/key row shown under it.
		SSHKey lipgloss.Style
		// SSHKeyValue sets the value in that row (account, key path or
		// host key fingerprint) apart from its label.
		SSHKeyValue lipgloss.Style

		List lipgloss.Style

		Spinner lipgloss.Style

		// ContentPanel is used for content blocks with subtle background.
		ContentPanel   lipgloss.Style
		ContentPanelBg color.Color // Background color for ContentPanel syntax highlighting.

		// Scrollbar styles for scrollable content.
		ScrollbarThumb lipgloss.Style
		ScrollbarTrack lipgloss.Style

		// Arguments
		Arguments struct {
			Content                  lipgloss.Style
			Description              lipgloss.Style
			InputLabelBlurred        lipgloss.Style
			InputLabelFocused        lipgloss.Style
			InputRequiredMarkBlurred lipgloss.Style
			InputRequiredMarkFocused lipgloss.Style
		}

		// ListItem styles the info-text rendered alongside list items (commands,
		// models, reasoning options). Sessions have their own overrides below.
		ListItem struct {
			InfoBlurred lipgloss.Style
			InfoFocused lipgloss.Style
		}

		Models struct {
			ConfiguredText lipgloss.Style // "Configured" badge shown on the ModelGroup header
		}

		Permissions struct {
			KeyText   lipgloss.Style // Left key cell of a key/value row
			ValueText lipgloss.Style // Right value cell of a key/value row
			ParamsBg  color.Color    // Background color behind highlighted JSON parameters
		}

		Quit struct {
			Content lipgloss.Style // Wrapper for the quit dialog's inner content
			Hint    lipgloss.Style // Style for quit hint
			Warning lipgloss.Style // Style for the work-in-progress warning
			Frame   lipgloss.Style // Outer rounded border framing the quit dialog
		}

		// ModeMenu styles the popover the mode badge opens.
		ModeMenu struct {
			Border     lipgloss.Style // Frame around the modes
			Title      lipgloss.Style // "Mode" set into the top border
			Name       lipgloss.Style // Mode name
			Desc       lipgloss.Style // What the mode does
			Key        lipgloss.Style // Number that picks the mode
			DefaultTag lipgloss.Style // Note on the mode Crush starts in
			Check      lipgloss.Style // Check mark after the name of the mode in use

			// Accents tint the focus bar and the focused mode's name with
			// the color of the mode's badge.
			NormalAccent   color.Color
			PlanAccent     color.Color
			YoloAccent     color.Color
			SysadminAccent color.Color
		}

		APIKey struct {
			Spinner lipgloss.Style // Loading spinner while validating the key
		}

		// AuthMethod styles the OAuth-vs-API-key choice dialog.
		AuthMethod struct {
			Prompt      lipgloss.Style // "How would you like to authenticate?" question line
			CardBlurred lipgloss.Style // Unselected choice card frame and label
			CardFocused lipgloss.Style // Selected choice card frame and label
		}

		OAuth struct {
			Spinner      lipgloss.Style // Loading spinner
			Instructions lipgloss.Style // Emphasized instruction text
			UserCode     lipgloss.Style // Prominent user code display
			Success      lipgloss.Style // Positive status text (e.g. "Authentication successful!")
			Link         lipgloss.Style // Underlined verification URL
			Enter        lipgloss.Style // "enter" keyword highlight in instructions
			ErrorText    lipgloss.Style // Error message when authentication fails
			StatusText   lipgloss.Style // Narrative status text ("Initializing...", "Verifying...", etc.)
			UserCodeBg   color.Color    // Background color of the centered user-code box
		}

		ImagePreview lipgloss.Style

		Sessions struct {
			// styles for when we are in delete mode
			DeletingView                   lipgloss.Style
			DeletingItemFocused            lipgloss.Style
			DeletingItemBlurred            lipgloss.Style
			DeletingTitle                  lipgloss.Style
			DeletingMessage                lipgloss.Style
			DeletingTitleGradientFromColor color.Color
			DeletingTitleGradientToColor   color.Color

			// styles for when we are in update mode
			RenamingView                   lipgloss.Style
			RenamingingItemFocused         lipgloss.Style
			RenamingItemBlurred            lipgloss.Style
			RenamingingTitle               lipgloss.Style
			RenamingingMessage             lipgloss.Style
			RenamingTitleGradientFromColor color.Color
			RenamingTitleGradientToColor   color.Color
			RenamingPlaceholder            lipgloss.Style

			InfoBlurred lipgloss.Style // Timestamp text on unfocused session items
			InfoFocused lipgloss.Style // Timestamp text on the focused session item
		}
	}

	// Status bar and help
	Status struct {
		Help lipgloss.Style

		// Mode badges shown before the help hints. The normal badge only
		// shows where the badge opens the mode menu.
		ModeBadgeNormal   lipgloss.Style
		ModeBadgePlan     lipgloss.Style
		ModeBadgeYolo     lipgloss.Style
		ModeBadgeSysadmin lipgloss.Style

		// Full-width banners shown when switching modes.
		ModeBannerPlan          lipgloss.Style
		ModeBannerPlanBadge     lipgloss.Style
		ModeBannerYolo          lipgloss.Style
		ModeBannerYoloBadge     lipgloss.Style
		ModeBannerSysadmin      lipgloss.Style
		ModeBannerSysadminBadge lipgloss.Style
		ModeBannerCode          lipgloss.Style
		ModeBannerCodeBadge     lipgloss.Style

		ErrorIndicator   lipgloss.Style
		WarnIndicator    lipgloss.Style
		InfoIndicator    lipgloss.Style
		UpdateIndicator  lipgloss.Style
		SuccessIndicator lipgloss.Style

		ErrorMessage   lipgloss.Style
		WarnMessage    lipgloss.Style
		InfoMessage    lipgloss.Style
		UpdateMessage  lipgloss.Style
		SuccessMessage lipgloss.Style
	}

	// Completions popup styles
	Completions struct {
		Normal  lipgloss.Style
		Focused lipgloss.Style
		Match   lipgloss.Style
	}

	// Attachments styles
	Attachments AttachmentStyles

	// Pills styles for todo/queue pills
	Pills struct {
		Base               lipgloss.Style // Base pill style with padding
		Focused            lipgloss.Style // Pill with visible rounded border
		Selected           lipgloss.Style // Pill whose list is open
		QueueItemPrefix    lipgloss.Style // Prefix for queue list items
		QueueItemText      lipgloss.Style // Queue list item body text
		QueueAttachment    lipgloss.Style // Icon of what is attached to a queue item
		QueueLabel         lipgloss.Style // "N Queued" label text
		InterruptedIcon    lipgloss.Style // Icon of the interrupted work pill
		ResumeIcon         lipgloss.Style // Interrupted item that will resume
		StoppedIcon        lipgloss.Style // Interrupted item that stays stopped
		QueueIconBase      lipgloss.Style // Base style for queue gradient triangles
		QueueGradFromColor color.Color    // Start color for queue indicator gradient
		QueueGradToColor   color.Color    // End color for queue indicator gradient
		TodoLabel          lipgloss.Style // "To-Do" label
		TodoProgress       lipgloss.Style // Todo ratio (e.g. "2/5")
		TodoCurrentTask    lipgloss.Style // Current in-progress task name
		TodoItem           lipgloss.Style // Todo text in the open list
		TodoSpinner        lipgloss.Style // Todo spinner style
		HelpKey            lipgloss.Style // Keystroke hint style
		HelpText           lipgloss.Style // Help action text style
		Area               lipgloss.Style // Pills area container
	}

	// Terminal styles for the embedded interactive terminal.
	Terminal struct {
		Border        lipgloss.Style // Frame around the embedded terminal.
		BorderFocused lipgloss.Style // Frame while the terminal has the keyboard.
		Header        lipgloss.Style // Header row: the command or program title.
		Hint          lipgloss.Style // Subtle header text, such as the TUI label.
		Owner         lipgloss.Style // Header chip naming who owns the session.
		Running       lipgloss.Style // Header dot for a running session.
		RunningLabel  lipgloss.Style // Header label beside the running dot.
		Exited        lipgloss.Style // Header chip for an exited session.
		TooSmall      lipgloss.Style // Message shown when the window is too small.
		Fg            color.Color    // Default terminal foreground, matching body text.
		Bg            color.Color    // Default terminal background.
		Cursor        color.Color    // Terminal cursor color.
	}
}

// ChromaTheme converts the current markdown chroma styles to a chroma
// StyleEntries map.
func (s *Styles) ChromaTheme() chroma.StyleEntries {
	return ChromaEntries(s.Markdown.CodeBlock.Chroma)
}

// ChromaEntries converts a markdown chroma config to chroma style entries,
// the same way glamour does for code blocks. A nil config has no entries.
func ChromaEntries(c *ansi.Chroma) chroma.StyleEntries {
	if c == nil {
		return chroma.StyleEntries{}
	}
	return chroma.StyleEntries{
		chroma.Text:                chromaStyle(c.Text),
		chroma.Error:               chromaStyle(c.Error),
		chroma.Comment:             chromaStyle(c.Comment),
		chroma.CommentPreproc:      chromaStyle(c.CommentPreproc),
		chroma.Keyword:             chromaStyle(c.Keyword),
		chroma.KeywordReserved:     chromaStyle(c.KeywordReserved),
		chroma.KeywordNamespace:    chromaStyle(c.KeywordNamespace),
		chroma.KeywordType:         chromaStyle(c.KeywordType),
		chroma.Operator:            chromaStyle(c.Operator),
		chroma.Punctuation:         chromaStyle(c.Punctuation),
		chroma.Name:                chromaStyle(c.Name),
		chroma.NameBuiltin:         chromaStyle(c.NameBuiltin),
		chroma.NameTag:             chromaStyle(c.NameTag),
		chroma.NameAttribute:       chromaStyle(c.NameAttribute),
		chroma.NameClass:           chromaStyle(c.NameClass),
		chroma.NameConstant:        chromaStyle(c.NameConstant),
		chroma.NameDecorator:       chromaStyle(c.NameDecorator),
		chroma.NameException:       chromaStyle(c.NameException),
		chroma.NameFunction:        chromaStyle(c.NameFunction),
		chroma.NameOther:           chromaStyle(c.NameOther),
		chroma.Literal:             chromaStyle(c.Literal),
		chroma.LiteralNumber:       chromaStyle(c.LiteralNumber),
		chroma.LiteralDate:         chromaStyle(c.LiteralDate),
		chroma.LiteralString:       chromaStyle(c.LiteralString),
		chroma.LiteralStringEscape: chromaStyle(c.LiteralStringEscape),
		chroma.GenericDeleted:      chromaStyle(c.GenericDeleted),
		chroma.GenericEmph:         chromaStyle(c.GenericEmph),
		chroma.GenericInserted:     chromaStyle(c.GenericInserted),
		chroma.GenericStrong:       chromaStyle(c.GenericStrong),
		chroma.GenericSubheading:   chromaStyle(c.GenericSubheading),
		chroma.Background:          chromaStyle(c.Background),
	}
}

// AttachmentStyles are the styles for one attachment chip row. They are
// passed to the attachments renderer as a unit so adding a style does not
// mean touching every construction site.
type AttachmentStyles struct {
	Normal      lipgloss.Style
	Focused     lipgloss.Style // Name of the chip under the pointer or selected with the keyboard.
	Image       lipgloss.Style
	Text        lipgloss.Style
	Skill       lipgloss.Style
	IconFocused lipgloss.Style // Colors of a highlighted chip's icon.
	Remove      lipgloss.Style
	RemoveHover lipgloss.Style // Remove button under the pointer.
	Deleting    lipgloss.Style
	More        lipgloss.Style // "N more…" hint for chips that didn't fit
}

// DialogHelpStyles returns the styles for dialog help.
func (s *Styles) DialogHelpStyles() help.Styles {
	return help.Styles(s.Dialog.Help)
}

// Clone returns a deep copy of the Styles struct, ensuring pointer fields
// (particularly within ansi.StyleConfig) are not aliased. This is used to
// safely snapshot styles before a theme preview.
func (s *Styles) Clone() Styles {
	clone := *s
	clone.Markdown = cloneStyleConfig(s.Markdown)
	clone.QuietMarkdown = cloneStyleConfig(s.QuietMarkdown)
	return clone
}

// WithTransparentBackground returns a copy of s with the viewport and panel
// backgrounds cleared so the terminal background shows through in
// transparent mode. Intentional highlight backgrounds, such as inline-code
// chips, headings, diff insert/delete tints, badges, buttons, and
// selections, are preserved.
func (s Styles) WithTransparentBackground() Styles {
	s.Background = nil

	// Thinking panels and quiet markdown (also used for markdown tool output).
	s.Messages.ThinkingBox = s.Messages.ThinkingBox.UnsetBackground()
	s.QuietMarkdown = clearQuietMarkdownBackgrounds(s.QuietMarkdown)

	// Tool output panels.
	s.Tool.ContentLine = s.Tool.ContentLine.UnsetBackground()
	s.Tool.ContentTruncation = s.Tool.ContentTruncation.UnsetBackground()
	s.Tool.ContentCodeLine = s.Tool.ContentCodeLine.UnsetBackground()
	s.Tool.ContentCodeTruncation = s.Tool.ContentCodeTruncation.UnsetBackground()
	s.Tool.ContentCodeBg = nil
	s.Tool.ContentBg = s.Tool.ContentBg.UnsetBackground()
	s.Tool.ContentLineNumber = s.Tool.ContentLineNumber.UnsetBackground()
	s.Tool.DiffTruncation = s.Tool.DiffTruncation.UnsetBackground()

	// Neutral diff surfaces (insert/delete lines keep their tint).
	s.Diff.DividerLine.LineNumber = s.Diff.DividerLine.LineNumber.UnsetBackground()
	s.Diff.DividerLine.Code = s.Diff.DividerLine.Code.UnsetBackground()
	s.Diff.MissingLine.LineNumber = s.Diff.MissingLine.LineNumber.UnsetBackground()
	s.Diff.MissingLine.Code = s.Diff.MissingLine.Code.UnsetBackground()
	s.Diff.EqualLine.LineNumber = s.Diff.EqualLine.LineNumber.UnsetBackground()
	s.Diff.EqualLine.Code = s.Diff.EqualLine.Code.UnsetBackground()
	s.Diff.Filename.LineNumber = s.Diff.Filename.LineNumber.UnsetBackground()
	s.Diff.Filename.Code = s.Diff.Filename.Code.UnsetBackground()

	return s
}

// clearQuietMarkdownBackgrounds removes the uniform panel background from
// every quiet-markdown element while keeping inline-code chips intact.
func clearQuietMarkdownBackgrounds(cfg ansi.StyleConfig) ansi.StyleConfig {
	cfg.Document.BackgroundColor = nil
	cfg.BlockQuote.BackgroundColor = nil
	cfg.Paragraph.BackgroundColor = nil
	cfg.List.BackgroundColor = nil
	cfg.Heading.BackgroundColor = nil
	cfg.H1.BackgroundColor = nil
	cfg.H2.BackgroundColor = nil
	cfg.H3.BackgroundColor = nil
	cfg.H4.BackgroundColor = nil
	cfg.H5.BackgroundColor = nil
	cfg.H6.BackgroundColor = nil
	cfg.Text.BackgroundColor = nil
	cfg.Strikethrough.BackgroundColor = nil
	cfg.Emph.BackgroundColor = nil
	cfg.Strong.BackgroundColor = nil
	cfg.HorizontalRule.BackgroundColor = nil
	cfg.Item.BackgroundColor = nil
	cfg.Enumeration.BackgroundColor = nil
	cfg.Task.BackgroundColor = nil
	cfg.Link.BackgroundColor = nil
	cfg.LinkText.BackgroundColor = nil
	cfg.Image.BackgroundColor = nil
	cfg.ImageText.BackgroundColor = nil
	cfg.CodeBlock.BackgroundColor = nil
	cfg.Table.BackgroundColor = nil
	cfg.DefinitionList.BackgroundColor = nil
	cfg.DefinitionTerm.BackgroundColor = nil
	cfg.DefinitionDescription.BackgroundColor = nil
	cfg.HTMLBlock.BackgroundColor = nil
	cfg.HTMLSpan.BackgroundColor = nil
	return cfg
}

// cloneStyleConfig deep-copies an ansi.StyleConfig by JSON round-tripping.
//
// NOTE: This assumes ansi.StyleConfig remains fully JSON-round-trippable.
// If the glamour library adds non-serializable fields, this approach will
// need to be replaced with a reflect-based deep copy.
func cloneStyleConfig(src ansi.StyleConfig) ansi.StyleConfig {
	data, err := json.Marshal(src)
	if err != nil {
		slog.Error("Failed to marshal markdown styles for theme preview", "error", err)
		return src
	}
	var dst ansi.StyleConfig
	if err := json.Unmarshal(data, &dst); err != nil {
		slog.Error("Failed to unmarshal markdown styles for theme preview", "error", err)
		return src
	}
	return dst
}

// hex returns a pointer to the "#rrggbb" representation of c. It's used to
// satisfy glamour's string-pointer API when configuring markdown colors
// from the theme palette.
func hex(c color.Color) *string {
	r, g, b, _ := c.RGBA()
	s := fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
	return &s
}

func chromaStyle(style ansi.StylePrimitive) string {
	var s strings.Builder

	if style.Color != nil {
		s.WriteString(*style.Color)
	}
	if style.BackgroundColor != nil {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("bg:")
		s.WriteString(*style.BackgroundColor)
	}
	if style.Italic != nil && *style.Italic {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("italic")
	}
	if style.Bold != nil && *style.Bold {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("bold")
	}
	if style.Underline != nil && *style.Underline {
		if s.Len() > 0 {
			s.WriteString(" ")
		}
		s.WriteString("underline")
	}

	return s.String()
}
