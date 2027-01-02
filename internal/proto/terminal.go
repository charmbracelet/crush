package proto

// Terminal is an interactive terminal the server runs for the agent or the
// user and shows to the clients that opened their event stream with
// terminal_view=1. It is sent as the terminal event when it opens, when the
// keyboard changes hands or it exits, and once more as a deleted event when
// the server forgets it.
type Terminal struct {
	// ID names the terminal in the terminal endpoints. It is also the
	// session ID the agent's terminal tool calls use.
	ID string `json:"id"`
	// SessionID is the chat session the terminal was opened in.
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	Command     string `json:"command"`
	WorkingDir  string `json:"working_dir"`
	Description string `json:"description,omitempty"`
	// Title is what the program last set as the window title.
	Title string `json:"title,omitempty"`
	// UserOpened reports that the user opened the terminal, not the agent.
	UserOpened bool `json:"user_opened"`
	// Private hides a terminal the user opened from the agent and keeps it
	// out of the chat.
	Private bool `json:"private"`
	// UserControlled reports that the user holds the keyboard: input is
	// accepted, and the agent waits until the user hands it back or the
	// program exits.
	UserControlled bool `json:"user_controlled"`
	Exited         bool `json:"exited"`
	ExitCode       int  `json:"exit_code"`
}

// TerminalScreen is what a terminal shows, emulated on the server.
type TerminalScreen struct {
	Terminal Terminal `json:"terminal"`
	// Version increases whenever the screen or the terminal changes. Pass
	// it back as after to wait for the next change.
	Version uint64         `json:"version"`
	Cols    int            `json:"cols"`
	Rows    int            `json:"rows"`
	Cursor  TerminalCursor `json:"cursor"`
	// Mouse is how much of the mouse the program wants to hear of: "wheel"
	// for the wheel alone, "click" for clicks and releases as well, "drag"
	// for movement with a button held too, or "motion" for all movement. It
	// is empty when the program wants none of it, so a client can scroll and
	// select itself.
	Mouse string `json:"mouse,omitempty"`
	// Lines holds one entry per row, each the row's text cut into runs of
	// one style. Trailing blanks are left out.
	Lines [][]TerminalSpan `json:"lines"`
}

// TerminalCursor is the cursor's cell, 0-based.
type TerminalCursor struct {
	X      int  `json:"x"`
	Y      int  `json:"y"`
	Hidden bool `json:"hidden,omitempty"`
}

// TerminalSpan is a run of cells with one style. A color is a palette
// index from "0" to "255", whose first 16 entries are the ANSI colors a
// client draws from its own theme, or "#rrggbb". An empty color is the
// terminal's default.
type TerminalSpan struct {
	Text          string `json:"text"`
	Fg            string `json:"fg,omitempty"`
	Bg            string `json:"bg,omitempty"`
	Bold          bool   `json:"bold,omitempty"`
	Faint         bool   `json:"faint,omitempty"`
	Italic        bool   `json:"italic,omitempty"`
	Underline     bool   `json:"underline,omitempty"`
	Reverse       bool   `json:"reverse,omitempty"`
	Strikethrough bool   `json:"strikethrough,omitempty"`
}

// TerminalOpen opens a terminal of the user in a chat session: their shell,
// or Command. Cols and Rows size it, or are 0 for the default of 80 by 24.
type TerminalOpen struct {
	SessionID string `json:"session_id"`
	Command   string `json:"command,omitempty"`
	// Private hides the terminal from the agent and keeps it out of the
	// chat.
	Private bool `json:"private,omitempty"`
	Cols    int  `json:"cols,omitempty"`
	Rows    int  `json:"rows,omitempty"`
}

// TerminalInput is what the user types into a terminal they hold the
// keyboard of: text as typed, then named keys such as "enter", "up" or
// "ctrl+c", then what they do with the mouse. Paste sends the text as a paste
// instead.
type TerminalInput struct {
	Text  string          `json:"text,omitempty"`
	Keys  []string        `json:"keys,omitempty"`
	Paste bool            `json:"paste,omitempty"`
	Mouse []TerminalMouse `json:"mouse,omitempty"`
}

// TerminalMouse is one mouse event for the program in a terminal.
type TerminalMouse struct {
	// Action is "click", "release", "motion" or "wheel".
	Action string `json:"action"`
	// Button is "left", "middle" or "right", or for one step of the wheel
	// "wheelup", "wheeldown", "wheelleft" or "wheelright". It is empty for
	// movement with no button held.
	Button string `json:"button,omitempty"`
	// X and Y are the cell, 0-based like the cursor's. One outside of the
	// screen counts as the nearest cell.
	X     int  `json:"x"`
	Y     int  `json:"y"`
	Shift bool `json:"shift,omitempty"`
	Alt   bool `json:"alt,omitempty"`
	Ctrl  bool `json:"ctrl,omitempty"`
}

// TerminalResize sizes a terminal to the client that shows it.
type TerminalResize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// TerminalControl changes who holds a terminal's keyboard, or ends it.
type TerminalControl struct {
	// Action is "agent" to hand the keyboard back to the agent, "user" to
	// take it from the agent, or "kill" to end the program.
	Action string `json:"action"`
}

// Terminal control actions.
const (
	TerminalControlAgent = "agent"
	TerminalControlUser  = "user"
	TerminalControlKill  = "kill"
)
