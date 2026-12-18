package pinentry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/tempdir"
	"github.com/google/uuid"
)

// socketOp selects what a socket request does; the zero value prompts.
type socketOp string

const (
	opPrompt socketOp = ""
	opSet    socketOp = "set"
	opForget socketOp = "forget"
)

// socketRequest is what the git wrapper subprocess sends to the Crush
// process hosting the socket.
type socketRequest struct {
	Op      socketOp      `json:"op,omitempty"`
	Request PromptRequest `json:"request"`
	// Scope is the wrapper's credprompt.ScopeEnv, naming the asking app.
	Scope string `json:"scope,omitempty"`
	// Key and Secret carry GPG's verdict on a credential. Key is the
	// runner's scopedCacheKey, so verdicts stay within the asking app.
	Key    string `json:"key,omitempty"`
	Secret string `json:"secret,omitempty"`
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
	// The socket dir must have no spaces (git's gpg program is exec'd
	// as a path); os.TempDir on macOS can contain none, but create a
	// dedicated random dir to be certain.
	wrapperPath, wrapperCleanup, err := WriteGPGWrapper(executable)
	if err != nil {
		return nil, err
	}

	dir, removeDir, err := tempdir.Make("crush-pinentry-sock-")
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
		CacheTimeout: cacheTimeout,
		WrapperPath:  wrapperPath,
		SocketPath:   socketPath,
	})

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		serveConnections(ctx, ln)
	}()

	var once bool
	cleanup = func() {
		if once {
			return
		}
		once = true
		_ = ln.Close()
		<-serveDone
		removeDir()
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
func serveConnections(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleConnection(ctx, conn)
	}
}

// handleConnection services a single git wrapper request.
func handleConnection(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	var req socketRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}

	var resp socketResponse
	switch req.Op {
	case opSet:
		hostCache().set(ctx, req.Key, req.Secret)
	case opForget:
		hostCache().forget(ctx, req.Key)
	case opPrompt:
		resp = servePrompt(ctx, conn, req.Scope, req.Request)
	default:
		resp.Error = fmt.Sprintf("pinentry: unknown socket op %q", req.Op)
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

// servePrompt blocks on scope's prompt service until the user answers
// or the wrapper hangs up.
func servePrompt(ctx context.Context, conn net.Conn, scope string, req PromptRequest) socketResponse {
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

	secret, err := hostPrompt(reqCtx, scope, req)

	resp := socketResponse{Secret: secret, Cancelled: errors.Is(err, ErrCancelled)}
	if err != nil && !errors.Is(err, ErrCancelled) {
		resp.Error = err.Error()
	}
	return resp
}

// socketPrompter asks the Crush process hosting socketPath for the
// credential; the git gpg wrapper cannot reach the prompt service.
func socketPrompter(socketPath string) Prompter {
	return func(ctx context.Context, scope string, req PromptRequest) (string, error) {
		return AskCredentialOverSocket(ctx, socketPath, scope, req)
	}
}

// AskCredentialOverSocket sends a single prompt request, tagged with the
// GPG command's scope, to the host socket and returns the secret.
func AskCredentialOverSocket(ctx context.Context, socketPath, scope string, req PromptRequest) (string, error) {
	if req.ID == "" {
		req.ID = uuid.New().String()
	}
	resp, err := roundTrip(ctx, socketPath, socketRequest{Request: req, Scope: scope})
	switch {
	case err != nil:
		return "", err
	case resp.Cancelled:
		return "", ErrCancelled
	default:
		return resp.Secret, nil
	}
}

// socketStore reports GPG's verdicts to the host cache; it never reads.
type socketStore string

func (s socketStore) set(ctx context.Context, key, secret string) {
	s.send(ctx, socketRequest{Op: opSet, Key: key, Secret: secret})
}

func (s socketStore) forget(ctx context.Context, key string) {
	s.send(ctx, socketRequest{Op: opForget, Key: key})
}

func (s socketStore) send(ctx context.Context, req socketRequest) {
	if req.Key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = roundTrip(ctx, string(s), req)
}

// roundTrip sends one request to the host socket and reads its reply.
func roundTrip(ctx context.Context, socketPath string, req socketRequest) (socketResponse, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return socketResponse{}, fmt.Errorf("pinentry: connect to host socket: %w", err)
	}
	defer conn.Close()

	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return socketResponse{}, fmt.Errorf("pinentry: write request: %w", err)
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
		return socketResponse{}, ctx.Err()
	case r := <-ch:
		switch {
		case r.err != nil:
			return socketResponse{}, fmt.Errorf("pinentry: read response: %w", r.err)
		case r.resp.Error != "":
			return r.resp, errors.New(r.resp.Error)
		default:
			return r.resp, nil
		}
	}
}
