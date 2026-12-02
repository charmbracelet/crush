// Package codemode provides the JavaScript sandbox behind the execute tool.
//
// A Runtime evaluates a short async JavaScript program with no imports, files,
// or timers. It exposes exactly two globals: a `fetch` function for HTTP
// requests and a `tools` catalog wrapping the agent's other tools. Tool calls
// and fetches run synchronously under the hood; `await` still works because
// awaiting a non-promise yields the value unchanged.
package codemode

import (
	"context"
	"net/http"
	"time"
)

// Defaults applied to zero-valued Options.
const (
	DefaultTimeout          = 30 * time.Second
	DefaultMaxOutput        = 100_000 // bytes of text returned to the model
	DefaultMaxResponseBytes = 1 << 20 // bytes read from one fetch response
)

// Tool is a single callable exposed under the `tools` object. Run receives the
// arguments the sandbox passed and returns the tool's textual output. A
// non-nil error, or a Result with IsError set, is surfaced to sandbox code as
// a thrown JavaScript Error carrying the output text.
type Tool struct {
	Name        string
	Description string
	Run         func(ctx context.Context, args map[string]any) (Result, error)
}

// Namespace groups tools (and nested namespaces) under one property of the
// `tools` object, so `tools.foo.bar(...)` maps to Namespace "foo" / Tool
// "bar".
type Namespace struct {
	Name        string
	Description string
	Tools       []Tool
	Namespaces  []Namespace
}

// Catalog is the tree of tools the sandbox exposes. Top-level Tools are
// reachable as tools.<name>; Namespaces nest below them.
type Catalog struct {
	Tools      []Tool
	Namespaces []Namespace
}

// Result is what a Tool returns to sandbox code.
type Result struct {
	// Output is the text handed back to the program.
	Output string
	// Metadata is opaque structured data carried out to the execute tool's
	// response. It is never exposed to sandbox code.
	Metadata map[string]any
	// IsError marks a failure that should throw in sandbox code.
	IsError bool
	// Files lists files the call touched, for the execute tool's metadata.
	Files []string
}

// ToolCall records one tool invocation made by a program.
type ToolCall struct {
	Name    string
	Args    map[string]any
	IsError bool
}

// Execution is the outcome of running a program.
type Execution struct {
	// Output is the console text followed by the program's return value.
	Output string
	// Metadata is the merged metadata of every tool call, when non-empty.
	Metadata map[string]any
	// ToolCalls lists every tool call the program made, in order.
	ToolCalls []ToolCall
	// Files lists every file touched by tool calls, de-duplicated.
	Files []string
}

// Options configures a Runtime. Zero values select the package defaults.
type Options struct {
	// Timeout bounds a whole Execute call, including fetch and tool calls.
	Timeout time.Duration
	// MaxOutput bounds the text returned to the model. Longer output is
	// truncated with a marker.
	MaxOutput int
	// MaxResponseBytes bounds the body read from a single fetch response.
	MaxResponseBytes int64
	// HTTPClient serves fetch. nil uses http.DefaultClient.
	HTTPClient *http.Client
	// UserAgent, when set, is sent as the fetch User-Agent.
	UserAgent string
}

func (o Options) withDefaults() Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxOutput <= 0 {
		o.MaxOutput = DefaultMaxOutput
	}
	if o.MaxResponseBytes <= 0 {
		o.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if o.HTTPClient == nil {
		o.HTTPClient = http.DefaultClient
	}
	return o
}
