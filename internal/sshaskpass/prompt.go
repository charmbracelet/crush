// Package sshaskpass renders OpenSSH credential and confirmation
// prompts as native Crush dialogs. Commands Crush spawns (ssh, scp,
// sftp, ssh-add, or anything that shells out to OpenSSH such as
// git-over-ssh or rsync) run with SSH_ASKPASS pointed at a hidden Crush
// subcommand that forwards the prompt over a Unix socket to the Crush
// process that owns the terminal; the UI shows a masked password dialog,
// a confirm dialog for decisions (host key acceptance, ssh-add key use),
// or a status warning while a security key waits for a touch.
package sshaskpass

import "github.com/charmbracelet/crush/internal/credprompt"

// Kind identifies the kind of askpass question.
type Kind string

const (
	// KindPassword is an SSH authentication password or private key
	// passphrase, collected in a masked input.
	KindPassword Kind = "password"
	// KindConfirm is a decision question that must not be answered
	// automatically: a host key acceptance or an ssh-add key use
	// confirmation. The dialog submits "yes" to confirm and cancels to
	// decline.
	KindConfirm Kind = "confirm"
	// KindTouch is a passive security key touch (FIDO user presence, a
	// "touch your device" instruction). The physical touch is the
	// approval, so the UI just surfaces a warning until it lands; no
	// input is collected and no answer is sent.
	KindTouch Kind = "touch"
)

// PromptRequest describes a credential or confirmation the user must
// provide. It is published over pubsub and rendered by the UI as a
// masked-input or confirm dialog, or shown as a touch warning.
// The resolved secret is never carried on this type.
type PromptRequest struct {
	// ID identifies the request; used to correlate the response.
	ID string `json:"id"`
	// Prompt is the phrasing OpenSSH used (e.g. "user@host's
	// password: " or "Confirm user presence for key ...").
	Prompt string `json:"prompt"`
	// KeyInfo is a short hint identifying the account or key path, when
	// it can be parsed from the prompt.
	KeyInfo string `json:"key_info,omitempty"`
	// Kind reports whether this is a password or a confirmation.
	Kind Kind `json:"kind"`
	// Title is a short, friendly heading for the dialog, e.g. "SSH
	// Passphrase". Parsed from the raw prompt.
	Title string `json:"title,omitempty"`
	// Message is a friendly one-line description of what OpenSSH is
	// asking for, shown in place of the raw prompt text.
	Message string `json:"message,omitempty"`
}

// GetID returns the request's ID.
func (r PromptRequest) GetID() string { return r.ID }

// WithDefaults fills in the ID, when unset, and the kind.
func (r PromptRequest) WithDefaults(id string) PromptRequest {
	if r.ID == "" {
		r.ID = id
	}
	if r.Kind == "" {
		r.Kind = KindPassword
	}
	return r
}

// Notification is published when a prompt is resolved so that clients
// which did not answer it can dismiss their open dialogs.
type Notification = credprompt.Notification[PromptRequest]

// Prompts is the ssh credential prompt service; touch notices go
// through its Notice.
type Prompts = credprompt.Service[PromptRequest]

var (
	// ErrCancelled is returned when the user cancelled the prompt.
	ErrCancelled = credprompt.ErrCancelled
	// ErrNoPrompter is returned when no client can answer prompts.
	ErrNoPrompter = credprompt.ErrNoPrompter
)

// NewPrompts creates a new prompt service.
func NewPrompts() *Prompts { return credprompt.New[PromptRequest]() }

var scopes credprompt.Registry[PromptRequest]

// RegisterScope routes the askpass requests of commands tagged with scope
// to p until the returned func runs.
func RegisterScope(scope string, p *Prompts) (unregister func()) {
	return scopes.Register(scope, p)
}
