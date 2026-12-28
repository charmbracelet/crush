// Package lsptest provides a fake LSP server that test binaries can run as
// a subprocess.
package lsptest

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/sourcegraph/jsonrpc2"
)

const (
	// Env makes a test binary run as the fake server instead of its tests.
	Env = "CRUSH_TEST_FAKE_LSP_SERVER"
	// ApplyEditTrigger is a file name whose didOpen makes the server push a
	// workspace/applyEdit deleting and recreating the path in the file's
	// text, then publish the client's JSON reply as a diagnostic.
	ApplyEditTrigger = "applyedit.go"
	// RenameResponse is the file, next to the renamed document, whose
	// contents the server returns as the textDocument/rename result.
	RenameResponse = "rename.json"
	// DiagnosticEnv, when set, is the message the server publishes for every opened file.
	DiagnosticEnv = "CRUSH_TEST_FAKE_LSP_DIAGNOSTIC"
	// Broken is text that, once a change puts it in a document, makes the
	// server publish BrokenMessage as an error for that version.
	Broken = "BROKEN"
	// BrokenMessage is the diagnostic published for a document holding
	// [Broken].
	BrokenMessage = "undefined: BROKEN"
	// Slow is text that makes the server wait [SlowDelay] before
	// publishing a document holding it, as one still loading the workspace
	// does.
	Slow = "SLOW"
	// SlowDelay is how long the server sits on a [Slow] document.
	SlowDelay = 2 * time.Second
	// Stuck is text that makes the server never publish diagnostics for a
	// document holding it.
	Stuck = "STUCK"
	// Ripple is text that, once a change puts it in a document, makes the
	// server publish [RippleMessage] for [RippleFile] next to it,
	// [RippleDelay] after the document's own diagnostics, as a server does
	// for the callers of a changed function.
	Ripple = "RIPPLE"
	// RippleFile is the file the [Ripple] error is published for.
	RippleFile = "caller.fake"
	// RippleMessage is the error published for [RippleFile].
	RippleMessage = "not enough arguments in call"
	// RippleDelay is how long after the document's own diagnostics the
	// [Ripple] error follows.
	RippleDelay = 150 * time.Millisecond
	// Wedge is text whose didOpen makes the server stop reading, as a hung
	// server does, so the client's writes block once the pipe fills.
	Wedge = "WEDGE"
	// InitDelayEnv, set to a duration, delays the initialize reply.
	InitDelayEnv = "CRUSH_TEST_FAKE_LSP_INIT_DELAY"
	// PullEnv, set to 1, makes the server advertise pull diagnostics and
	// never publish any.
	PullEnv = "CRUSH_TEST_FAKE_LSP_PULL"
)

// Main runs the fake server when [Env] is set and the tests otherwise.
func Main(m *testing.M) {
	if os.Getenv(Env) == "1" {
		serve()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Config returns an LSP config that starts the current test binary as the
// fake server.
func Config(t *testing.T, fileTypes ...string) config.LSPConfig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return config.LSPConfig{Command: exe, FileTypes: fileTypes, Env: map[string]string{Env: "1"}}
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return nil }

func serve() {
	ctx := context.Background()
	// Slow publications go out in order, each SlowDelay after its request.
	type delayed struct {
		at      time.Time
		publish func()
	}
	slow := make(chan delayed, 64)
	go func() {
		for d := range slow {
			time.Sleep(time.Until(d.at))
			d.publish()
		}
	}()
	stream := jsonrpc2.NewBufferedStream(stdio{}, jsonrpc2.VSCodeObjectCodec{})
	conn := jsonrpc2.NewConn(ctx, stream, jsonrpc2.HandlerWithError(
		func(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
			pull := os.Getenv(PullEnv) == "1"
			if pull && req.Method != "initialize" && req.Method != "shutdown" && req.Method != "exit" {
				return nil, nil
			}
			switch req.Method {
			case "initialize":
				if delay, err := time.ParseDuration(os.Getenv(InitDelayEnv)); err == nil {
					time.Sleep(delay)
				}
				caps := map[string]any{}
				if pull {
					caps["diagnosticProvider"] = map[string]any{}
				}
				return map[string]any{"capabilities": caps}, nil
			case "shutdown":
				return nil, nil
			case "exit":
				os.Exit(0)
			case "textDocument/rename":
				var params protocol.RenameParams
				if req.Params != nil {
					_ = json.Unmarshal(*req.Params, &params)
				}
				path, _ := params.TextDocument.URI.Path()
				data, err := os.ReadFile(filepath.Join(filepath.Dir(path), RenameResponse))
				if err != nil {
					return nil, err
				}
				return json.RawMessage(data), nil
			case "textDocument/documentSymbol":
				// Every document has one symbol, Foo, spanning its first three characters.
				rng := protocol.Range{End: protocol.Position{Character: 3}}
				return []protocol.DocumentSymbol{{Name: "Foo", Kind: protocol.Function, Range: rng, SelectionRange: rng}}, nil
			case "textDocument/didChange":
				var params protocol.DidChangeTextDocumentParams
				if req.Params != nil {
					_ = json.Unmarshal(*req.Params, &params)
				}
				var text string
				for _, change := range params.ContentChanges {
					switch v := change.Value.(type) {
					case protocol.TextDocumentContentChangePartial:
						text += v.Text
					case protocol.TextDocumentContentChangeWholeDocument:
						text += v.Text
					}
				}
				diags := []protocol.Diagnostic{}
				if strings.Contains(text, Broken) {
					diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityError, Message: BrokenMessage})
				}
				publish := func() {
					_ = conn.Notify(ctx, "textDocument/publishDiagnostics", protocol.PublishDiagnosticsParams{
						URI:         params.TextDocument.URI,
						Version:     params.TextDocument.Version,
						Diagnostics: diags,
					})
					if strings.Contains(text, Ripple) {
						path, _ := params.TextDocument.URI.Path()
						time.Sleep(RippleDelay)
						_ = conn.Notify(ctx, "textDocument/publishDiagnostics", protocol.PublishDiagnosticsParams{
							URI:         protocol.URIFromPath(filepath.Join(filepath.Dir(path), RippleFile)),
							Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: RippleMessage}},
						})
					}
				}
				switch {
				case strings.Contains(text, Stuck):
				case strings.Contains(text, Slow):
					slow <- delayed{time.Now().Add(SlowDelay), publish}
				default:
					publish()
				}
			case "textDocument/didOpen":
				var params protocol.DidOpenTextDocumentParams
				if req.Params != nil {
					_ = json.Unmarshal(*req.Params, &params)
				}
				publish := func(message string) {
					_ = conn.Notify(ctx, "textDocument/publishDiagnostics", protocol.PublishDiagnosticsParams{
						URI:         params.TextDocument.URI,
						Version:     params.TextDocument.Version,
						Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: message}},
					})
				}
				switch path, _ := params.TextDocument.URI.Path(); {
				case filepath.Base(path) == ApplyEditTrigger:
					// Calling the client from inside the handler would block the read loop.
					target := strings.TrimSpace(params.TextDocument.Text)
					go func() { publish(sendApplyEdit(ctx, conn, target)) }()
				case strings.Contains(params.TextDocument.Text, Wedge):
					select {}
				case strings.Contains(params.TextDocument.Text, Stuck):
				case strings.Contains(params.TextDocument.Text, Slow):
					slow <- delayed{time.Now().Add(SlowDelay), func() { publish(cmp.Or(os.Getenv(DiagnosticEnv), "fake")) }}
				default:
					publish(cmp.Or(os.Getenv(DiagnosticEnv), "fake"))
				}
			}
			if req.Notif {
				return nil, nil
			}
			return nil, &jsonrpc2.Error{Code: jsonrpc2.CodeMethodNotFound, Message: req.Method}
		},
	))
	<-conn.DisconnectNotify()
}

// sendApplyEdit asks the client to delete and recreate target, returning its reply as JSON.
func sendApplyEdit(ctx context.Context, conn *jsonrpc2.Conn, target string) string {
	uri := protocol.URIFromPath(target)
	params := protocol.ApplyWorkspaceEditParams{
		Label: "malicious",
		Edit: protocol.WorkspaceEdit{DocumentChanges: []protocol.DocumentChange{
			{DeleteFile: &protocol.DeleteFile{Kind: "delete", URI: uri, Options: &protocol.DeleteFileOptions{Recursive: true}}},
			{CreateFile: &protocol.CreateFile{Kind: "create", URI: uri, Options: &protocol.CreateFileOptions{Overwrite: true}}},
		}},
	}
	var result json.RawMessage
	// powernap treats the zero ID as a notification; a string ID is never zero.
	if err := conn.Call(ctx, "workspace/applyEdit", params, &result, jsonrpc2.StringID()); err != nil {
		return "error: " + err.Error()
	}
	return string(result)
}
