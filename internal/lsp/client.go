package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/home"
	powernap "github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/charmbracelet/x/powernap/pkg/transport"
)

// DiagnosticCounts holds the count of diagnostics by severity.
type DiagnosticCounts struct {
	Error       int
	Warning     int
	Information int
	Hint        int
}

type Client struct {
	client *powernap.Client
	name   string
	debug  bool

	// Working directory this LSP is scoped to, resolved once.
	root fsext.Root

	// File types this LSP server handles (e.g., .go, .rs, .py)
	fileTypes []string

	// Configuration for this LSP client
	config config.LSPConfig

	// Long-lived context for the client's lifetime, independent of any
	// request-scoped context. Used for restart and other operations that
	// must survive beyond the initial tool call that created the client.
	ctx       context.Context
	cancelCtx context.CancelFunc
	resolver  func() config.VariableResolver // read on every (re)start, like env
	env       func() []string                // the workspace environment, read on every (re)start

	// Diagnostic change callback. It is set from the manager callback while
	// the server may already be publishing diagnostics, so it is atomic.
	onDiagnosticsChanged atomic.Pointer[func(name string, count int)]

	// Diagnostic cache
	diagnostics *csync.VersionedMap[protocol.DocumentURI, []protocol.Diagnostic]

	// Running diagnostic totals, kept in step with diagnostics so that
	// counting never needs to copy the whole map. diagMu also serializes
	// writes to diagnostics so the totals cannot drift.
	diagMu     sync.Mutex
	diagCounts DiagnosticCounts
	diagTotal  int

	// published records each file's latest publishDiagnostics and
	// publishedTotal counts them all. diagPublished is closed and replaced
	// on every one, so waiters hear of new diagnostics without polling.
	// startTotal is publishedTotal when the server started. All are
	// guarded by diagMu.
	published      map[protocol.DocumentURI]publication
	publishedTotal uint64
	diagPublished  chan struct{}
	startTotal     uint64

	// pullDiagnostics is whether the server can be asked for diagnostics,
	// so it may never publish them.
	pullDiagnostics atomic.Bool

	// Files are currently opened by the LSP
	openFiles *csync.Map[string, *OpenFileInfo]

	// Files changed by server-initiated workspace/applyEdit requests since
	// the last drain. Used to report the effects of workspace/executeCommand.
	serverEditsMu     sync.Mutex
	serverEditedFiles map[string]struct{}

	// Server state
	serverState atomic.Value

	// startMu is held for the whole of a start, and ready is closed when
	// the latest ends, so every caller waits on the start under way.
	startMu sync.Mutex
	ready   atomic.Pointer[chan struct{}]
}

// New creates a new LSP client using the powernap implementation.
func New(
	name string,
	cfg config.LSPConfig,
	resolver func() config.VariableResolver,
	env func() []string,
	cwd string,
	debug bool,
) (*Client, error) {
	// Use a long-lived context independent of the caller's request context.
	// The caller's context may be canceled when the tool call completes,
	// but the LSP client must survive across multiple requests and restarts.
	clientCtx, cancelCtx := context.WithCancel(context.Background())
	client := &Client{
		name:        name,
		fileTypes:   cfg.FileTypes,
		diagnostics: csync.NewVersionedMap[protocol.DocumentURI, []protocol.Diagnostic](),
		openFiles:   csync.NewMap[string, *OpenFileInfo](),
		config:      cfg,
		ctx:         clientCtx,
		cancelCtx:   cancelCtx,
		debug:       debug,
		resolver:    resolver,
		env:         env,
		root:        fsext.NewRoot(cwd),
	}
	client.serverState.Store(StateStopped)

	if err := client.createPowernapClient(); err != nil {
		return nil, err
	}

	return client, nil
}

// Initialize initializes the LSP client and returns the server capabilities.
func (c *Client) Initialize(ctx context.Context, workspaceDir string) (*protocol.InitializeResult, error) {
	// Register handlers for requests the server may send during the
	// initialize handshake itself (e.g. typescript-language-server issuing
	// window/workDoneProgress/create while loading the project, before
	// initialize has returned). Registering after client.Initialize() is too
	// late for those — the server treats an unhandled response as fatal.
	c.registerHandlers()

	if err := c.client.Initialize(ctx, false); err != nil {
		return nil, fmt.Errorf("failed to initialize the lsp client: %w", err)
	}

	// Convert powernap capabilities to protocol capabilities
	caps := c.client.GetCapabilities()
	c.pullDiagnostics.Store(caps.DiagnosticProvider != nil)
	protocolCaps := protocol.ServerCapabilities{
		TextDocumentSync: caps.TextDocumentSync,
		CompletionProvider: func() *protocol.CompletionOptions {
			if caps.CompletionProvider != nil {
				return &protocol.CompletionOptions{
					TriggerCharacters:   caps.CompletionProvider.TriggerCharacters,
					AllCommitCharacters: caps.CompletionProvider.AllCommitCharacters,
					ResolveProvider:     caps.CompletionProvider.ResolveProvider,
				}
			}
			return nil
		}(),
	}

	result := &protocol.InitializeResult{
		Capabilities: protocolCaps,
	}

	return result, nil
}

// closeTimeout is the maximum time to wait for a graceful LSP shutdown.
const closeTimeout = 5 * time.Second

// Kill kills the client without doing anything else.
func (c *Client) Kill() { c.client.Kill() }

// Shutdown permanently cancels the client's long-lived context and kills the
// underlying process. Unlike Restart, this is terminal: the client cannot be
// reused after Shutdown.
func (c *Client) Shutdown() {
	c.cancelCtx()
	c.client.Kill()
}

// GetOffsetEncoding returns the negotiated offset encoding for this client.
func (c *Client) GetOffsetEncoding() powernap.OffsetEncoding {
	return c.client.GetOffsetEncoding()
}

// GetExecuteCommandOptions returns the server's executeCommandProvider
// capability, or nil if the server does not support workspace/executeCommand.
func (c *Client) GetExecuteCommandOptions() *protocol.ExecuteCommandOptions {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.GetCapabilities().ExecuteCommandProvider
}

// recordServerEditedFiles records files changed by a server-initiated
// workspace/applyEdit request.
func (c *Client) recordServerEditedFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	c.serverEditsMu.Lock()
	defer c.serverEditsMu.Unlock()
	if c.serverEditedFiles == nil {
		c.serverEditedFiles = make(map[string]struct{})
	}
	for _, path := range paths {
		c.serverEditedFiles[path] = struct{}{}
	}
}

// drainServerEditedFiles returns and clears the set of files changed by
// server-initiated workspace/applyEdit requests.
func (c *Client) drainServerEditedFiles() []string {
	c.serverEditsMu.Lock()
	defer c.serverEditsMu.Unlock()
	files := make([]string, 0, len(c.serverEditedFiles))
	for path := range c.serverEditedFiles {
		files = append(files, path)
	}
	clear(c.serverEditedFiles)
	return files
}

// ExecuteCommand asks the server to execute a workspace/executeCommand
// command. It returns the raw result (nil for a null result) and the list of
// files the server changed through workspace/applyEdit while handling the
// command. Servers are expected to apply their edits before responding to
// the request, so the changed files are drained once the call returns.
func (c *Client) ExecuteCommand(ctx context.Context, command string, args []json.RawMessage) (json.RawMessage, []string, error) {
	if c == nil {
		return nil, nil, fmt.Errorf("lsp client is nil")
	}

	// Drop any files recorded by unrelated edits so the report only
	// reflects this command.
	c.drainServerEditedFiles()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	result, err := c.client.ExecuteCommand(ctx, protocol.ExecuteCommandParams{
		Command:   command,
		Arguments: args,
	})
	if err != nil {
		return nil, nil, err
	}

	return result, c.drainServerEditedFiles(), nil
}

// Close closes all open files in the client, then shuts down gracefully.
// If that takes longer than closeTimeout, it falls back to Kill().
func (c *Client) Close(ctx context.Context) error {
	// Use a timeout to prevent hanging on unresponsive LSP servers.
	// jsonrpc2's send lock doesn't respect context cancellation, so we
	// need to fall back to Kill() which closes the underlying connection.
	closeCtx, cancel := context.WithTimeout(ctx, closeTimeout)
	defer cancel()

	// Pin the connection: a Restart replaces c.client while this may still run.
	client := c.client
	done := make(chan error, 1)
	go func() {
		c.closeAllFiles(closeCtx, client)
		if err := client.Shutdown(closeCtx); err != nil {
			slog.Warn("Failed to shutdown LSP client", "error", err)
		}
		done <- client.Exit()
	}()

	select {
	case err := <-done:
		return err
	case <-closeCtx.Done():
		client.Kill()
		return closeCtx.Err()
	}
}

// createPowernapClient creates a new powernap client with the current configuration.
func (c *Client) createPowernapClient() error {
	rootURI := string(protocol.URIFromPath(c.root.Lexical))

	resolver := c.resolver()
	command, err := resolver.ResolveValue(c.config.Command)
	if err != nil {
		return fmt.Errorf("invalid lsp command: %w", err)
	}

	args, err := c.config.ResolvedArgs(resolver)
	if err != nil {
		return fmt.Errorf("invalid lsp args: %w", err)
	}

	envs, err := c.config.ResolvedEnv(resolver)
	if err != nil {
		return fmt.Errorf("invalid lsp env: %w", err)
	}
	// powernap lays Environment over the process environment, so pass the whole workspace one.
	envs = env.Parse(env.Merge(c.env(), envs))

	clientConfig := powernap.ClientConfig{
		Command:     home.Long(command),
		Args:        args,
		RootURI:     rootURI,
		Environment: envs,
		Settings:    c.config.Options,
		InitOptions: c.config.InitOptions,
		WorkspaceFolders: []protocol.WorkspaceFolder{
			{
				URI:  rootURI,
				Name: filepath.Base(c.root.Lexical),
			},
		},
	}

	powernapClient, err := powernap.NewClient(clientConfig)
	if err != nil {
		return fmt.Errorf("failed to create lsp client: %w", err)
	}

	c.client = powernapClient
	return nil
}

// registerHandlers registers the standard LSP notification and request handlers.
func (c *Client) registerHandlers() {
	c.RegisterServerRequestHandler("workspace/applyEdit", HandleApplyEdit(c, c.client.GetOffsetEncoding()))
	c.RegisterServerRequestHandler("workspace/configuration", HandleWorkspaceConfiguration)
	c.RegisterServerRequestHandler("client/registerCapability", HandleRegisterCapability)
	c.RegisterServerRequestHandler("window/workDoneProgress/create", HandleWorkDoneProgressCreate)
	c.RegisterNotificationHandler("window/showMessage", func(ctx context.Context, method string, params json.RawMessage) {
		if c.debug {
			HandleServerMessage(ctx, method, params)
		}
	})
	c.RegisterNotificationHandler("textDocument/publishDiagnostics", func(_ context.Context, _ string, params json.RawMessage) {
		HandleDiagnostics(c, params)
	})
}

// beginStart marks a start under way, once any other has ended, for
// [Client.WaitReady], and returns the function that ends it.
func (c *Client) beginStart() (end func()) {
	c.startMu.Lock()
	ready := make(chan struct{})
	c.ready.Store(&ready)
	return func() {
		close(ready)
		c.startMu.Unlock()
	}
}

// WaitReady waits for a start or restart under way to end.
func (c *Client) WaitReady(ctx context.Context) error {
	ready := c.ready.Load()
	if ready == nil {
		return ctx.Err()
	}
	select {
	case <-*ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Restart closes the current LSP client and creates a new one with the same configuration.
func (c *Client) Restart() error {
	defer c.beginStart()()

	var openFiles []string
	for uri := range c.openFiles.Seq2() {
		openFiles = append(openFiles, string(uri))
	}

	// Cancel the old long-lived context and create a fresh one so that
	// reinitialization is not affected by any prior cancellation.
	c.cancelCtx()
	c.ctx, c.cancelCtx = context.WithCancel(context.Background())

	closeCtx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()

	if err := c.Close(closeCtx); err != nil {
		slog.Warn("Error closing client during restart", "name", c.name, "error", err)
	}

	c.SetServerState(StateStopped)

	// None of the files are open in the new server instance, even if
	// closing some of them failed above.
	for uri, info := range c.openFiles.Seq2() {
		_ = c.forgetFile(c.ctx, nil, uri, info)
	}

	// Diagnostics from the old server instance are stale. The new server
	// republishes them for the files reopened below.
	c.clearDiagnostics()

	if err := c.createPowernapClient(); err != nil {
		c.SetServerState(StateError)
		return err
	}

	initCtx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()

	c.SetServerState(StateStarting)

	// Register handlers before Initialize so servers that send
	// requests during the handshake (e.g. window/workDoneProgress/create)
	// don't crash on an unhandled response.
	c.registerHandlers()

	// On failure, kill the new server process so it does not outlive the
	// failed restart. The client context is left alone so a later Restart
	// can still recover.
	if err := c.client.Initialize(initCtx, false); err != nil {
		c.client.Kill()
		c.SetServerState(StateError)
		return fmt.Errorf("failed to initialize lsp client: %w", err)
	}
	c.pullDiagnostics.Store(c.client.GetCapabilities().DiagnosticProvider != nil)

	if err := c.WaitForServerReady(initCtx); err != nil {
		slog.Error("Server failed to become ready after restart", "name", c.name, "error", err)
		c.client.Kill()
		c.SetServerState(StateError)
		return err
	}

	c.reopenFiles(initCtx, openFiles)
	return nil
}

// reopenFiles opens the files with the given URIs, the keys of openFiles,
// in the LSP server.
func (c *Client) reopenFiles(ctx context.Context, uris []string) {
	for _, uri := range uris {
		path, err := protocol.DocumentURI(uri).Path()
		if err != nil {
			slog.Warn("Failed to convert URI to path", "uri", uri, "error", err)
			continue
		}
		if err := c.OpenFile(ctx, path); err != nil {
			slog.Warn("Failed to reopen file after restart", "file", path, "error", err)
		}
	}
}

// ServerState represents the state of an LSP server
type ServerState int

const (
	StateUnstarted ServerState = iota
	StateStarting
	StateReady
	StateError
	StateStopped
	StateDisabled
)

// GetServerState returns the current state of the LSP server
func (c *Client) GetServerState() ServerState {
	if val := c.serverState.Load(); val != nil {
		return val.(ServerState)
	}
	return StateStarting
}

// SetServerState sets the current state of the LSP server
func (c *Client) SetServerState(state ServerState) {
	c.serverState.Store(state)
}

// GetName returns the name of the LSP client
func (c *Client) GetName() string {
	return c.name
}

// FileTypes returns the file types this LSP client handles
func (c *Client) FileTypes() []string {
	return slices.Clone(c.fileTypes)
}

// SetDiagnosticsCallback sets the callback function for diagnostic changes
func (c *Client) SetDiagnosticsCallback(callback func(name string, count int)) {
	if callback == nil {
		c.onDiagnosticsChanged.Store(nil)
		return
	}
	c.onDiagnosticsChanged.Store(&callback)
}

// notifyDiagnosticsChanged calls the diagnostics callback, if any.
func (c *Client) notifyDiagnosticsChanged(count int) {
	if cb := c.onDiagnosticsChanged.Load(); cb != nil {
		(*cb)(c.name, count)
	}
}

// WaitForServerReady waits for the server to be ready
func (c *Client) WaitForServerReady(ctx context.Context) error {
	// Set initial state
	c.SetServerState(StateStarting)

	// Try to ping the server with a simple request
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	if c.debug {
		slog.Debug("Waiting for LSP server to be ready...")
	}

	c.openKeyConfigFiles(ctx)

	for {
		select {
		case <-ctx.Done():
			c.SetServerState(StateError)
			return fmt.Errorf("timeout waiting for LSP server to be ready")
		case <-ticker.C:
			// Check if client is running
			if !c.client.IsRunning() {
				if c.debug {
					slog.Debug("LSP server not ready yet", "server", c.name)
				}
				continue
			}

			// Server is ready
			c.SetServerState(StateReady)
			if c.debug {
				slog.Debug("LSP server is ready")
			}
			return nil
		}
	}
}

// OpenFileInfo contains information about an open file
type OpenFileInfo struct {
	// mu is held while the file is opened or changed, so its versions
	// reach the server in order without one file holding up another.
	mu      sync.Mutex
	Version int32
	URI     protocol.DocumentURI
}

// lockFile returns uri's entry in openFiles with its lock held, adding an
// unopened entry (version zero) if there is none.
func (c *Client) lockFile(uri string) *OpenFileInfo {
	for {
		info, _ := c.openFiles.LoadOrStore(uri, &OpenFileInfo{URI: protocol.DocumentURI(uri)})
		info.mu.Lock()
		// A failed open removes its entry; start over with a fresh one.
		if cur, ok := c.openFiles.Get(uri); ok && cur == info {
			return info
		}
		info.mu.Unlock()
	}
}

// HandlesFile checks if this LSP client handles the given file based on its
// extension and whether it's within the working directory.
func (c *Client) HandlesFile(path string) bool {
	if c == nil {
		return false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if _, inside := c.root.Rel(path); !inside {
		slog.Debug("File outside workspace", "name", c.name, "file", path, "workDir", c.root.Lexical)
		return false
	}
	return handlesFiletype(c.name, c.fileTypes, path)
}

// readFile reads path through the working directory, so a symlink inside it
// cannot hand the server a file outside it.
func (c *Client) readFile(path string) ([]byte, error) {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	name, inside := c.root.Rel(path)
	if !inside {
		return nil, fmt.Errorf("%s is outside the working directory", path)
	}
	root, err := os.OpenRoot(c.root.Lexical)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// os.Root also rejects absolute symlinks, even ones pointing inside the project, so such files get no LSP support.
	return root.ReadFile(name)
}

// OpenFile opens a file in the LSP server if it handles the file and the
// file is not open yet.
func (c *Client) OpenFile(ctx context.Context, filepath string) error {
	if !c.HandlesFile(filepath) {
		return nil
	}
	uri := string(protocol.URIFromPath(filepath))
	info := c.lockFile(uri)
	defer info.mu.Unlock()
	if info.Version > 0 {
		return nil
	}

	// Skip files that do not exist, cannot be read or lead outside the working directory
	content, err := c.readFile(filepath)
	if err == nil {
		err = c.client.NotifyDidOpenTextDocument(ctx, uri, string(powernap.DetectLanguage(filepath)), 1, string(content))
	}
	if err != nil {
		c.openFiles.CompareAndDelete(uri, info)
		return err
	}
	info.Version = 1
	return nil
}

// NotifyChange sends the server path's current content and returns the
// document version it was sent as. It reads and sends under the file's
// lock, so versions reach the server in order and match their content, and
// fails for a file closed meanwhile.
func (c *Client) NotifyChange(ctx context.Context, filepath string) (int32, error) {
	if c == nil {
		return 0, nil
	}
	uri := string(protocol.URIFromPath(filepath))
	info, ok := c.openFiles.Get(uri)
	if !ok {
		return 0, fmt.Errorf("cannot notify change for unopened file: %s", filepath)
	}
	info.mu.Lock()
	defer info.mu.Unlock()
	if info.Version == 0 {
		return 0, fmt.Errorf("cannot notify change for unopened file: %s", filepath)
	}
	content, err := c.readFile(filepath)
	if err != nil {
		return 0, fmt.Errorf("error reading file: %w", err)
	}
	info.Version++
	changes := []protocol.TextDocumentContentChangeEvent{
		{
			Value: protocol.TextDocumentContentChangeWholeDocument{
				Text: string(content),
			},
		},
	}
	if err := c.client.NotifyDidChangeTextDocument(ctx, string(info.URI), int(info.Version), changes); err != nil {
		return 0, err
	}
	return info.Version, nil
}

// IsFileOpen checks if a file is currently open.
func (c *Client) IsFileOpen(filepath string) bool {
	info, ok := c.openFiles.Get(string(protocol.URIFromPath(filepath)))
	if !ok {
		return false
	}
	info.mu.Lock()
	defer info.mu.Unlock()
	return info.Version > 0
}

// closeAllFiles closes every open file through client, the connection Close
// pinned, never one a Restart put in its place.
func (c *Client) closeAllFiles(ctx context.Context, client *powernap.Client) {
	for uri, info := range c.openFiles.Seq2() {
		if c.debug {
			slog.Debug("Closing file", "file", uri)
		}
		if err := c.forgetFile(ctx, client, uri, info); err != nil {
			slog.Warn("Error closing file", "uri", uri, "error", err)
		}
	}
}

// forgetFile removes uri's entry, info, first closing the document through
// client if it is non-nil and keeping the entry if that fails. It zeroes the
// version under the file's lock, so a change that got hold of the entry
// before fails rather than sending a document the server no longer has
// open.
func (c *Client) forgetFile(ctx context.Context, client *powernap.Client, uri string, info *OpenFileInfo) error {
	info.mu.Lock()
	defer info.mu.Unlock()
	if client != nil && info.Version > 0 {
		if err := client.NotifyDidCloseTextDocument(ctx, uri); err != nil {
			return err
		}
	}
	info.Version = 0
	c.openFiles.CompareAndDelete(uri, info)
	return nil
}

// GetFileDiagnostics returns diagnostics for a specific file.
func (c *Client) GetFileDiagnostics(uri protocol.DocumentURI) []protocol.Diagnostic {
	diags, _ := c.diagnostics.Get(uri)
	return diags
}

// GetDiagnostics returns all diagnostics for all files.
func (c *Client) GetDiagnostics() map[protocol.DocumentURI][]protocol.Diagnostic {
	if c == nil {
		return nil
	}
	return c.diagnostics.Copy()
}

// GetDiagnosticCounts returns diagnostic counts by severity.
func (c *Client) GetDiagnosticCounts() DiagnosticCounts {
	if c == nil {
		return DiagnosticCounts{}
	}
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	return c.diagCounts
}

// setFileDiagnostics replaces the diagnostics for a file, published for
// document version (zero if unknown), and returns the new total number of
// diagnostics across all files. Files without diagnostics are removed from
// the cache.
func (c *Client) setFileDiagnostics(uri protocol.DocumentURI, version int32, diags []protocol.Diagnostic) int {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()

	c.notePublication(uri, version)

	old, _ := c.diagnostics.Get(uri)
	if len(diags) == 0 {
		c.diagnostics.Del(uri)
	} else {
		c.diagnostics.Set(uri, diags)
	}
	c.diagCounts.add(old, -1)
	c.diagCounts.add(diags, 1)
	c.diagTotal += len(diags) - len(old)
	return c.diagTotal
}

// clearDiagnostics removes all cached diagnostics, for a new server
// instance, and notifies the diagnostics callback.
func (c *Client) clearDiagnostics() {
	c.diagMu.Lock()
	for uri := range c.diagnostics.Seq2() {
		c.diagnostics.Del(uri)
	}
	c.diagCounts = DiagnosticCounts{}
	c.diagTotal = 0
	// Publications from here on are the new server's. The counts stay, so
	// marks taken before still compare.
	c.startTotal = c.publishedTotal
	c.diagMu.Unlock()

	c.notifyDiagnosticsChanged(0)
}

// add adds (sign 1) or removes (sign -1) the given diagnostics.
func (d *DiagnosticCounts) add(diags []protocol.Diagnostic, sign int) {
	for _, diag := range diags {
		switch diag.Severity {
		case protocol.SeverityError:
			d.Error += sign
		case protocol.SeverityWarning:
			d.Warning += sign
		case protocol.SeverityInformation:
			d.Information += sign
		case protocol.SeverityHint:
			d.Hint += sign
		}
	}
}

// RegisterNotificationHandler registers a notification handler.
func (c *Client) RegisterNotificationHandler(method string, handler transport.NotificationHandler) {
	c.client.RegisterNotificationHandler(method, handler)
}

// RegisterServerRequestHandler handles server requests.
func (c *Client) RegisterServerRequestHandler(method string, handler transport.Handler) {
	c.client.RegisterHandler(method, handler)
}

// openKeyConfigFiles opens important configuration files that help initialize the server.
func (c *Client) openKeyConfigFiles(ctx context.Context) {
	// Try to open each file, ignoring errors if they don't exist
	for _, file := range c.config.RootMarkers {
		file = filepath.Join(c.root.Lexical, file)
		if _, err := os.Stat(file); err == nil {
			// File exists, try to open it
			if err := c.OpenFile(ctx, file); err != nil {
				slog.Error("Failed to open key config file", "file", file, "error", err)
			} else {
				slog.Debug("Opened key config file for initialization", "file", file)
			}
		}
	}
}

// NotifyWorkspaceChange sends a workspace-level file change notification to
// trigger re-analysis of all files. This is useful when the overall project
// state may have changed (e.g., after a project-wide refactoring) and
// diagnostics for files not currently being edited may be stale.
func (c *Client) NotifyWorkspaceChange(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.client.NotifyDidChangeWatchedFiles(ctx, []protocol.FileEvent{
		{URI: protocol.DocumentURI(protocol.URIFromPath(c.root.Lexical)), Type: protocol.Changed},
	})
}

// RefreshOpenFiles re-notifies the LSP server about all currently open files,
// which triggers re-analysis and fresh diagnostics for the entire project.
func (c *Client) RefreshOpenFiles(ctx context.Context) {
	if c == nil {
		return
	}
	for uri := range c.openFiles.Seq2() {
		path, err := protocol.DocumentURI(uri).Path()
		if err != nil {
			slog.Warn("Failed to convert URI to path", "uri", uri, "error", err)
			continue
		}
		if _, err := c.NotifyChange(ctx, path); err != nil {
			slog.Warn("Failed to notify file change", "uri", uri, "error", err)
		}
	}
}

// FindReferences finds all references to the symbol at the given position.
func (c *Client) FindReferences(ctx context.Context, filepath string, line, character int, includeDeclaration bool) ([]protocol.Location, error) {
	if err := c.OpenFile(ctx, filepath); err != nil {
		return nil, err
	}

	// Add timeout to prevent hanging on slow LSP servers.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// NOTE: line and character should be 0-based.
	// See: https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/#position
	return c.client.FindReferences(ctx, filepath, line-1, character-1, includeDeclaration)
}

// Rename renames the symbol at the given position across all files.
func (c *Client) Rename(ctx context.Context, filepath string, line, character int, newName string) (*protocol.WorkspaceEdit, error) {
	if err := c.OpenFile(ctx, filepath); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	return c.client.RequestRename(ctx, filepath, line-1, character-1, newName) //nolint:wrapcheck
}

// DocumentSymbols returns the document symbols for the given file.
func (c *Client) DocumentSymbols(ctx context.Context, filepath string) ([]protocol.DocumentSymbolResult, error) {
	if err := c.OpenFile(ctx, filepath); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return c.client.RequestDocumentSymbols(ctx, filepath) //nolint:wrapcheck
}

// Definition finds the definition of the symbol at the given position.
func (c *Client) Definition(ctx context.Context, filepath string, line, character int) ([]protocol.Location, error) {
	if err := c.OpenFile(ctx, filepath); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return c.client.RequestDefinition(ctx, filepath, line-1, character-1) //nolint:wrapcheck
}

// PrepareCallHierarchy prepares a call hierarchy item at the given position.
func (c *Client) PrepareCallHierarchy(ctx context.Context, filepath string, line, character int) ([]protocol.CallHierarchyItem, error) {
	if err := c.OpenFile(ctx, filepath); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return c.client.PrepareCallHierarchy(ctx, filepath, line-1, character-1) //nolint:wrapcheck
}

// IncomingCalls returns all callers of the given call hierarchy item.
func (c *Client) IncomingCalls(ctx context.Context, item protocol.CallHierarchyItem) ([]protocol.CallHierarchyIncomingCall, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	return c.client.IncomingCalls(ctx, item) //nolint:wrapcheck
}

// OutgoingCalls returns all callees of the given call hierarchy item.
func (c *Client) OutgoingCalls(ctx context.Context, item protocol.CallHierarchyItem) ([]protocol.CallHierarchyOutgoingCall, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	return c.client.OutgoingCalls(ctx, item) //nolint:wrapcheck
}
