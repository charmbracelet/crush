package sshaskpass

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/tempdir"
	"github.com/google/uuid"
)

// RequestTimeout bounds how long the prompt server holds a request, so a
// stuck ssh cannot hold the socket forever.
const RequestTimeout = 10 * time.Minute

// socketRequest is what the askpass wrapper subprocess sends to the
// Crush process hosting the socket.
type socketRequest struct {
	Request PromptRequest `json:"request"`
	// Scope is the wrapper's credprompt.ScopeEnv, naming the asking app.
	Scope string `json:"scope,omitempty"`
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

// StartIntegration enables the integrated ssh askpass for this process:
// it writes the SSH_ASKPASS wrapper script, opens the prompt socket,
// configures the process-wide integration, and starts serving wrapper
// requests.
//
// The integration is shared and reference counted: in server mode every
// workspace starts it, and it stays up until the last returned cleanup
// runs, so closing one workspace never disables it for the others.
//
// Returns a cleanup function that stops the socket, removes the
// wrapper, and disables integration. It is safe to cancel ctx to stop
// serving.
func StartIntegration(ctx context.Context, executable string) (cleanup func(), err error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedRefs == 0 {
		stop, err := startIntegration(ctx, executable)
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

func startIntegration(ctx context.Context, executable string) (cleanup func(), err error) {
	wrapperPath := ""
	var wrapperCleanup func()
	if runtime.GOOS != "windows" {
		wrapperPath, wrapperCleanup, err = WriteAskpassWrapper(executable)
		if err != nil {
			return nil, err
		}
	}

	dir, removeDir, err := tempdir.Make("crush-sshaskpass-sock-")
	if err != nil {
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}
	socketPath := filepath.Join(dir, "ssh.sock")

	// Owner-only permissions keep the credential socket unreadable to
	// other local users.
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", socketPath)
	if err != nil {
		removeDir()
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = ln.Close()
		removeDir()
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		return nil, err
	}

	ConfigureIntegration(IntegrationConfig{
		AskpassPath: wrapperPath,
		SocketPath:  socketPath,
	})

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		serveConnections(ctx, ln)
	}()

	cleanup = func() {
		_ = ln.Close()
		<-serveDone
		removeDir()
		if wrapperCleanup != nil {
			wrapperCleanup()
		}
		DisableIntegration()
	}
	return cleanup, nil
}

// serveConnections accepts and handles wrapper connections until the
// listener closes.
func serveConnections(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleConnection(ctx, conn)
	}
}

// handleConnection services a single askpass wrapper request: block on
// the prompt service until the user answers (or the context dies), then
// return the secret over the socket.
func handleConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	var req socketRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	// The wrapper sends nothing after its request, so a read only
	// returns once it hangs up: its ssh command was cancelled. Drop the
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

	prompts, ok := scopes.For(req.Scope)

	// A touch notice is never answered: ssh ignores the helper's output
	// and kills it when the touch lands, ending reqCtx above.
	if req.Request.Kind == KindTouch {
		if ok {
			prompts.Notice(reqCtx, req.Request)
		}
		return
	}

	secret, err := "", ErrNoPrompter
	if ok {
		secret, err = prompts.Prompt(reqCtx, req.Request)
	}

	resp := socketResponse{Secret: secret, Cancelled: errors.Is(err, ErrCancelled)}
	if err != nil && !errors.Is(err, ErrCancelled) {
		resp.Error = err.Error()
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

// AskCredentialOverSocket sends a single prompt request, tagged with the
// asking command's scope, to the host socket and returns the secret.
// Used by the ssh askpass subcommand, which runs as the child of ssh and
// cannot talk to the in-process prompt service directly.
func AskCredentialOverSocket(ctx context.Context, socketPath, scope string, req PromptRequest) (string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return "", fmt.Errorf("sshaskpass: connect to host socket: %w", err)
	}
	defer conn.Close()

	if req.ID == "" {
		req.ID = uuid.New().String()
	}
	enc := json.NewEncoder(conn)
	if err := enc.Encode(socketRequest{Request: req, Scope: scope}); err != nil {
		return "", fmt.Errorf("sshaskpass: write request: %w", err)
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
			return "", fmt.Errorf("sshaskpass: read response: %w", r.err)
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
