package tools

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
)

// Host is the editor a session runs in, when it can do some of the tools'
// work: read the files it has open, with the changes the user has not
// saved, write them so it shows the change, and run commands in its own
// terminals. A front end that speaks the Agent Client Protocol is one.
type Host interface {
	// Can reports whether the host does op.
	Can(op HostOp) bool
	ReadTextFile(ctx context.Context, path string) (string, error)
	WriteTextFile(ctx context.Context, path, content string) error
	RunCommand(ctx context.Context, req CommandRequest) (CommandResult, error)
}

// HostOp is something a [Host] may do.
type HostOp string

const (
	HostRead  HostOp = "read"
	HostWrite HostOp = "write"
	// HostShell runs [HostedShellCommand] in a terminal. It was "run", for
	// which hosts ran the command in the system's shell, unlike the check.
	HostShell HostOp = "shell"
)

// CommandRequest asks a [Host] to run [HostedShellCommand] in one of its
// terminals. Env carries the command to it; Command is only for showing.
type CommandRequest struct {
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	Command    string `json:"command"`
	WorkingDir string `json:"working_dir"`
	// Env holds the "KEY=value" entries to lay over the environment the
	// host gives its terminals.
	Env []string `json:"env,omitempty"`
	// OutputLimit is the most output, in bytes, to keep: the end of it.
	OutputLimit int `json:"output_limit,omitempty"`
	// Output, when set, gets the command's output as it comes, for a
	// background job.
	Output io.Writer `json:"-"`
}

// CommandResult is how a command a [Host] ran ended.
type CommandResult struct {
	Output    string `json:"output"`
	Truncated bool   `json:"truncated,omitempty"`
	// ExitCode is nil when a signal ended the command.
	ExitCode *int   `json:"exit_code,omitempty"`
	Signal   string `json:"signal,omitempty"`
}

var hosts sync.Map // session ID -> Host

// SetHost makes host the host of the session, or none when host is nil.
// ponytail: hosts are process-wide by session ID, which is unique; a host
// per coordinator would need the backend to reach the agents it builds.
func SetHost(sessionID string, host Host) {
	if old, ok := hosts.Load(sessionID); ok && old != host {
		hostReads.Delete(old)
	}
	if host == nil {
		hosts.Delete(sessionID)
		return
	}
	hosts.Store(sessionID, host)
}

// HostOf returns the host of the session, if it has one.
func HostOf(sessionID string) Host {
	h, _ := hosts.Load(sessionID)
	host, _ := h.(Host)
	return host
}

type hostContextKey struct{}

// WithHost runs the tools under ctx in host, when it is not nil.
func WithHost(ctx context.Context, host Host) context.Context {
	if host == nil {
		return ctx
	}
	return context.WithValue(ctx, hostContextKey{}, host)
}

// hostFor returns the host of the tools run under ctx that does op.
func hostFor(ctx context.Context, op HostOp) Host {
	h, _ := ctx.Value(hostContextKey{}).(Host)
	if h == nil || !h.Can(op) {
		return nil
	}
	return h
}

// readFile reads path through the session's host when it reads files, so
// changes the user has not saved are seen, and from disk otherwise.
func readFile(ctx context.Context, path string) ([]byte, error) {
	content, ok, err := readHost(ctx, path)
	if ok || err != nil {
		return []byte(content), err
	}
	return os.ReadFile(path)
}

// readHost reads path through the session's host. It reports false when the
// file is to be read from disk: no host reads files, or this one refused
// (see [diskInstead]).
func readHost(ctx context.Context, path string) (content string, ok bool, err error) {
	h := hostFor(ctx, HostRead)
	if h == nil {
		return "", false, nil
	}
	content, err = h.ReadTextFile(ctx, path)
	if err == nil {
		noteRead(h, path)
		return content, true, nil
	}
	if !diskInstead(ctx, h, path) {
		return "", false, err
	}
	slog.Debug("Host did not read a file, reading it from disk", "path", path, "error", err)
	return "", false, nil
}

// diskInstead reports whether the disk may stand in for h after it failed
// to read or write path, as editors refuse files outside the project they
// have open. A host that read the file before may hold unsaved changes to
// it, which the disk would miss and a write to it clash with.
func diskInstead(ctx context.Context, h Host, path string) bool {
	return ctx.Err() == nil && !slices.Contains(readThrough(h), path)
}

// writeHost writes path through the session's host, so it shows the change.
// It reports false when the file is to be written to disk: no host writes
// files, or this one refused (see [diskInstead]).
func writeHost(ctx context.Context, path, content string) (ok bool, err error) {
	h := hostFor(ctx, HostWrite)
	if h == nil {
		return false, nil
	}
	err = h.WriteTextFile(ctx, path, content)
	if err == nil || !diskInstead(ctx, h, path) {
		return true, err
	}
	slog.Debug("Host did not write a file, writing it to disk", "path", path, "error", err)
	return false, nil
}

// textSource is a file to read as text, from the start or at an offset.
type textSource interface {
	io.Reader
	io.ReaderAt
}

// openText opens a file for reading as text: through the session's host, by
// path, when it reads the file, and from disk, by realPath, otherwise. They
// differ when path goes through links, as an editor knows its buffers by
// the path it opened.
func openText(ctx context.Context, path, realPath string) (textSource, func() error, error) {
	content, ok, err := readHost(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	if ok {
		return strings.NewReader(content), func() error { return nil }, nil
	}
	f, err := os.Open(realPath)
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

// hostReads holds the files each host read, by host. grep searches them
// through their host too: changes the user has not saved there may match
// where the disk does not.
var hostReads sync.Map // Host -> *readSet

type readSet struct {
	mu    sync.Mutex
	paths []string
}

func noteRead(h Host, path string) {
	v, _ := hostReads.LoadOrStore(h, &readSet{})
	rs := v.(*readSet)
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !slices.Contains(rs.paths, path) {
		rs.paths = append(rs.paths, path)
	}
}

// readThrough lists the files h read, first read first.
func readThrough(h Host) []string {
	v, ok := hostReads.Load(h)
	if !ok {
		return nil
	}
	rs := v.(*readSet)
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return slices.Clone(rs.paths)
}
