package pinentry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// socketRequest is what the git wrapper subprocess sends to the Crush
// process hosting the socket.
type socketRequest struct {
	Request PromptRequest `json:"request"`
}

// socketResponse is what the host sends back.
type socketResponse struct {
	Secret    string `json:"secret,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Error     string `json:"error,omitempty"`
}

var (
	sharedMu   sync.Mutex
	sharedRefs int
	sharedStop func()
)

// StartIntegration enables the integrated pinentry for this process:
// it writes the git gpg wrapper script, opens the prompt socket, configures
// the process-wide integration, and starts serving wrapper requests.
//
// The integration is shared and reference counted: in server mode every
// workspace starts it, and it stays up until the last returned cleanup
// runs, so closing one workspace never disables it for the others.
//
// Returns a cleanup function that stops the socket, removes the wrapper,
// and disables integration. It is safe to cancel ctx to stop serving.
func StartIntegration(ctx context.Context, executable string, cacheTimeout time.Duration) (cleanup func(), err error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedRefs == 0 {
		stop, err := startIntegration(ctx, executable, cacheTimeout)
		if err != nil {
			return nil, err
		}
		sharedStop = stop
	}
	sharedRefs++

	var once sync.Once
	return func() {
		once.Do(func() {
			sharedMu.Lock()
			defer sharedMu.Unlock()
			if sharedRefs--; sharedRefs == 0 {
				sharedStop()
				sharedStop = nil
			}
		})
	}, nil
}

func startIntegration(ctx context.Context, executable string, cacheTimeout time.Duration) (cleanup func(), err error) {
	// The host process is long-lived while every git signing operation
	// spawns a fresh __pinentry-gpg child, so the credential cache only
	// helps when it lives here, serving the socket the children ask.
	var cache *passphraseCache
	if cacheTimeout > 0 {
		cache = newPassphraseCache(cacheTimeout)
	}

	// The socket dir must have no spaces (git's gpg program is exec'd
	// as a path); os.TempDir on macOS can contain none, but create a
	// dedicated random dir to be certain.
	wrapperPath, wrapperCleanup, err := WriteGPGWrapper(executable)
	if err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp("", "crush-pinentry-sock-*")
	if err != nil {
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}
	socketPath := filepath.Join(dir, "pinentry.sock")

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", socketPath)
	if err != nil {
		_ = os.RemoveAll(dir)
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}

	ConfigureIntegration(IntegrationConfig{
		Prompter: func(ctx context.Context, req PromptRequest) (string, error) {
			return defaultPrompts.Prompt(ctx, req)
		},
		CacheTimeout: cacheTimeout,
		WrapperPath:  wrapperPath,
		SocketPath:   socketPath,
	})

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		serveConnections(ctx, ln, cache)
	}()

	var once bool
	cleanup = func() {
		if once {
			return
		}
		once = true
		_ = ln.Close()
		<-serveDone
		_ = os.RemoveAll(dir)
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		if wrapperPath != "" {
			DisableIntegration()
		}
	}
	return cleanup, nil
}

// serveConnections accepts and handles wrapper connections until the
// listener closes.
func serveConnections(ctx context.Context, ln net.Listener, cache *passphraseCache) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleConnection(ctx, conn, cache)
	}
}

// requestCacheKey is the cache identity for a prompt request: the same
// key-identity rule the GPG runner uses, plus the credential kind so a
// passphrase is never replayed as a security key PIN.
// requestKeyIdentity reports the key-identity part of the cache key, or
// "" when the request carries no key information. An empty identity is
// never cached: the credential could not be tied to a specific key.
func requestKeyIdentity(req PromptRequest) string {
	return cmp.Or(req.Key.Fingerprint, req.Key.KeyID, req.Key.Holder, req.Key.CardNumber)
}

func requestCacheKey(req PromptRequest) string {
	return string(req.Kind) + ":" + requestKeyIdentity(req)
}

// handleConnection services a single git wrapper request: block on the
// prompt service until the user answers (or the context dies), then
// return the secret over the socket. When a credential cache is
// configured, the first attempt for a key is served from it and a user
// answer is stored in it; a retry (the wrapper reports the previous
// attempt failed) drops the stale entry and always re-prompts.
func handleConnection(ctx context.Context, conn net.Conn, cache *passphraseCache) {
	defer conn.Close()

	var req socketRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}

	// Bound the wait so a stuck gpg cannot hold the socket forever.
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// The wrapper sends nothing after its request, so a read only
	// returns once it hangs up: its GPG command was cancelled. Drop the
	// prompt then, rather than leaving a stale dialog that holds up the
	// next one.
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := conn.Read(buf); err != nil {
				cancel()
				return
			}
		}
	}()

	respond := func(resp socketResponse) {
		_ = json.NewEncoder(conn).Encode(resp)
	}

	if cache != nil && requestKeyIdentity(req.Request) != "" {
		key := requestCacheKey(req.Request)
		if req.Request.RetryCount > 0 || req.Request.Error != "" {
			// The wrapper re-prompted after GPG rejected the value: it
			// is stale, so never replay it again.
			cache.forget(key)
		} else if secret, ok := cache.get(key); ok {
			respond(socketResponse{Secret: secret})
			return
		}
	}

	secret, err := defaultPrompts.Prompt(reqCtx, req.Request)

	if err == nil && secret != "" && cache != nil && requestKeyIdentity(req.Request) != "" {
		cache.set(requestCacheKey(req.Request), secret)
	}

	resp := socketResponse{Secret: secret, Cancelled: errors.Is(err, ErrCancelled)}
	if err != nil && !errors.Is(err, ErrCancelled) {
		resp.Error = err.Error()
	}
	respond(resp)
}

// SocketPrompter returns a Prompter that asks the Crush process hosting
// the given unix socket for the credential. Used by the git gpg wrapper
// subcommand, which runs as the child of git and cannot talk to the
// in-process prompt service directly.
func SocketPrompter(socketPath string) Prompter {
	return func(ctx context.Context, req PromptRequest) (string, error) {
		return AskCredentialOverSocket(ctx, socketPath, req)
	}
}

// AskCredentialOverSocket sends a single prompt request to the host
// socket and returns the secret.
func AskCredentialOverSocket(ctx context.Context, socketPath string, req PromptRequest) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return "", fmt.Errorf("pinentry: connect to host socket: %w", err)
	}
	defer conn.Close()

	if req.ID == "" {
		req.ID = uuid.New().String()
	}
	enc := json.NewEncoder(conn)
	if err := enc.Encode(socketRequest{Request: req}); err != nil {
		return "", fmt.Errorf("pinentry: write request: %w", err)
	}

	type result struct {
		resp socketResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		var resp socketResponse
		err := json.NewDecoder(conn).Decode(&resp)
		ch <- result{resp: resp, err: err}
	}()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return "", fmt.Errorf("pinentry: read response: %w", r.err)
		}
		switch {
		case r.resp.Cancelled:
			return "", ErrCancelled
		case r.resp.Error != "":
			return "", errors.New(r.resp.Error)
		default:
			return r.resp.Secret, nil
		}
	}
}
