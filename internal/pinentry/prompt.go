package pinentry

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/credprompt"
)

// Kind identifies the credential a prompt is asking for.
type Kind string

const (
	// KindPassphrase is a secret key passphrase.
	KindPassphrase Kind = "passphrase"
	// KindPIN is a security key (smartcard) user PIN.
	KindPIN Kind = "pin"
	// KindTouch is a security key that waits to be touched. The touch is the
	// approval, so clients only show it until it is over; no answer is sent.
	KindTouch Kind = "touch"
)

// Key describes the key a credential prompt concerns, parsed from GPG's
// status output. Every field is optional: GPG reports only what it knows
// for the operation at hand.
type Key struct {
	// CardNumber is the smartcard serial number, when GPG reported one.
	CardNumber string `json:"card_number,omitempty"`
	// KeyID is the long key ID in hex, when GPG reported one.
	KeyID string `json:"key_id,omitempty"`
	// Fingerprint is the key fingerprint, when GPG reported one.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Holder is the user ID (name and email), when GPG reported one.
	Holder string `json:"holder,omitempty"`
}

// Lines returns the key details as labeled rows, mirroring the card
// block a terminal pinentry shows. Empty when GPG reported nothing.
func (k Key) Lines() []string {
	var lines []string
	if k.CardNumber != "" {
		lines = append(lines, "Number: "+k.CardNumber)
	}
	if id := k.KeyID; id != "" {
		lines = append(lines, "Key: "+id)
	} else if k.Fingerprint != "" {
		lines = append(lines, "Key: "+k.Fingerprint)
	}
	if k.Holder != "" {
		lines = append(lines, "Holder: "+k.Holder)
	}
	return lines
}

// PromptRequest describes a GPG credential the user must provide. It is
// published over pubsub and rendered by the UI as a masked-input dialog, or
// shown as a touch warning.
// The resolved secret is never carried on this type.
type PromptRequest struct {
	// ID identifies the request; used to correlate the response.
	ID string `json:"id"`
	// SessionID is the session that triggered the GPG operation, when known.
	SessionID string `json:"session_id,omitempty"`
	// Prompt is the human-readable description of what is being unlocked.
	Prompt string `json:"prompt"`
	// Key identifies the key being unlocked, as far as GPG reported it.
	Key Key `json:"key,omitempty"`
	// Kind reports whether this is a passphrase, or a security key's PIN or
	// touch.
	Kind Kind `json:"kind"`
	// RetryCount is the number of previous bad attempts for this operation.
	RetryCount int `json:"retry_count,omitempty"`
	// Error describes why the previous attempt failed, if any.
	Error string `json:"error,omitempty"`
}

// GetID returns the request's ID.
func (r PromptRequest) GetID() string { return r.ID }

// WithDefaults fills in the ID, when unset, and the kind.
func (r PromptRequest) WithDefaults(id string) PromptRequest {
	if r.ID == "" {
		r.ID = id
	}
	if r.Kind == "" {
		r.Kind = KindPassphrase
	}
	return r
}

// cacheKey is "kind:identity", or "" (never cache) when GPG named no key.
func (req PromptRequest) cacheKey() string {
	k := req.Key
	// Fingerprint first: GPG 2.1+ omits USERID_HINT for fd passphrases.
	id := cmp.Or(k.Fingerprint, k.KeyID, k.Holder, k.CardNumber)
	if req.Kind == KindPIN {
		// A PIN belongs to the card: one key on two cards has two PINs.
		id = cmp.Or(k.CardNumber, id)
	}
	if id == "" {
		return ""
	}
	return string(req.Kind) + ":" + id
}

// Notification is published when a prompt is resolved (or abandoned by
// its GPG command) so that clients can dismiss the matching dialog.
type Notification = credprompt.Notification[PromptRequest]

// Prompts is the GPG credential prompt service.
type Prompts = credprompt.Service[PromptRequest]

var (
	// ErrCancelled is returned when the user cancelled the prompt.
	ErrCancelled = credprompt.ErrCancelled
	// ErrNoPrompter is returned when no client can answer prompts, so
	// callers fall back to plain GPG execution.
	ErrNoPrompter = credprompt.ErrNoPrompter
)

// NewPrompts creates a new prompt service.
func NewPrompts() *Prompts { return credprompt.New[PromptRequest]() }

var scopes credprompt.Registry[PromptRequest]

// RegisterScope routes the credential requests of commands tagged with
// scope to p until the returned func runs.
func RegisterScope(scope string, p *Prompts) (unregister func()) {
	return scopes.Register(scope, p)
}

// credentialStore records GPG's verdict on a credential, by its
// scopedCacheKey.
type credentialStore interface {
	set(ctx context.Context, key, secret string)
	forget(ctx context.Context, key string)
}

// passphraseCache is the opt-in in-memory cache; entries are zeroed on
// expiry. A nil cache is empty and ignores writes.
type passphraseCache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	ttl     time.Duration
}

type cacheEntry struct {
	secret  []byte
	expires time.Time
}

func newPassphraseCache(ttl time.Duration) *passphraseCache {
	if ttl <= 0 {
		return nil
	}
	return &passphraseCache{
		entries: make(map[string]cacheEntry),
		ttl:     ttl,
	}
}

func (c *passphraseCache) get(key string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if time.Now().After(e.expires) {
		delete(c.entries, key)
		zeroBytes(e.secret)
		return "", false
	}
	return string(e.secret), true
}

func (c *passphraseCache) set(_ context.Context, key, secret string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		zeroBytes(old.secret)
	}
	c.entries[key] = cacheEntry{
		secret:  []byte(secret),
		expires: time.Now().Add(c.ttl),
	}
}

// forget zeroes and drops the entry for key, if any.
func (c *passphraseCache) forget(_ context.Context, key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok {
		zeroBytes(e.secret)
		delete(c.entries, key)
	}
}

func (c *passphraseCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		zeroBytes(e.secret)
		delete(c.entries, k)
	}
}

// zeroBytes best-effort zeroes a secret buffer.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
