//go:build !nojs

package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/dop251/goja"
)

const (
	truncatedOutputMarker   = "\n\n[output truncated]"
	truncatedResponseMarker = "\n\n[response truncated]"
)

// Runtime evaluates JavaScript programs against a fixed tool catalog. It is
// safe for concurrent Execute calls: each call builds its own goja runtime.
type Runtime struct {
	catalog Catalog
	opts    Options
}

// New constructs a Runtime for catalog, applying defaults to zero-valued
// options.
func New(catalog Catalog, opts Options) *Runtime {
	return &Runtime{
		catalog: catalog,
		opts:    opts.withDefaults(),
	}
}

// Execute compiles and runs code as an async IIFE and returns its output. The
// program has access to the `fetch` and `tools` globals only.
func (r *Runtime) Execute(ctx context.Context, code string) (Execution, error) {
	exec := Execution{}

	runCtx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()

	vm := goja.New()

	var (
		rejectMu    sync.Mutex
		rejected    bool
		rejectValue goja.Value
	)
	vm.SetPromiseRejectionTracker(func(p *goja.Promise, op goja.PromiseRejectionOperation) {
		if op != goja.PromiseRejectionReject {
			return
		}
		rejectMu.Lock()
		defer rejectMu.Unlock()
		if !rejected {
			rejected = true
			rejectValue = p.Result()
		}
	})

	var consoleLines []string
	installConsole(vm, &consoleLines)
	installFetch(vm, runCtx, r.opts)
	installTools(vm, runCtx, r.catalog, &exec)

	prog, err := compileProgram(code)
	if err != nil {
		return exec, err
	}

	done := make(chan struct{})
	exited := make(chan struct{})
	var closeOnce sync.Once
	stopWatcher := func() {
		closeOnce.Do(func() {
			close(done)
		})
		<-exited
	}
	defer stopWatcher()

	go func() {
		defer close(exited)
		select {
		case <-runCtx.Done():
			vm.Interrupt(runCtx.Err())
		case <-done:
		}
	}()

	value, runErr := vm.RunProgram(prog)
	stopWatcher()

	if runErr != nil {
		if ctxErr := runCtx.Err(); ctxErr != nil {
			return exec, fmt.Errorf("codemode: execution stopped: %w", ctxErr)
		}
		var interrupted *goja.InterruptedError
		if errors.As(runErr, &interrupted) {
			if e, ok := interrupted.Value().(error); ok {
				return exec, fmt.Errorf("codemode: execution interrupted: %w", e)
			}
			return exec, fmt.Errorf("codemode: execution interrupted: %v", interrupted.Value())
		}
		return exec, fmt.Errorf("codemode: %w", runErr)
	}

	result, err := promiseResult(value)
	if err != nil {
		return exec, err
	}

	rejectMu.Lock()
	wasRejected := rejected
	reason := rejectValue
	rejectMu.Unlock()

	if wasRejected {
		return exec, fmt.Errorf("codemode: unhandled rejection: %s", valueText(reason))
	}

	resultOut := formatResult(result)
	output := joinOutput(strings.Join(consoleLines, "\n"), resultOut)
	exec.Output = truncateOutput(output, r.opts.MaxOutput)
	return exec, nil
}

func compileProgram(code string) (*goja.Program, error) {
	// A lone expression is returned automatically. Trim a trailing semicolon
	// so the common "expression;" form still compiles as a concise body.
	expr := strings.TrimSpace(code)
	expr = strings.TrimSpace(strings.TrimSuffix(expr, ";"))
	concise := "(async () => (\n" + expr + "\n))()"
	prog, err := goja.Compile("execute.js", concise, false)
	if err == nil {
		return prog, nil
	}
	block := "(async () => {\n" + code + "\n})()"
	prog, err = goja.Compile("execute.js", block, false)
	if err != nil {
		return nil, fmt.Errorf("codemode: compile: %w", err)
	}
	return prog, nil
}

func promiseResult(value goja.Value) (goja.Value, error) {
	promise, ok := value.Export().(*goja.Promise)
	if !ok {
		return value, nil
	}
	switch promise.State() {
	case goja.PromiseStateFulfilled:
		return promise.Result(), nil
	case goja.PromiseStateRejected:
		return nil, fmt.Errorf("codemode: unhandled rejection: %s", valueText(promise.Result()))
	default:
		return nil, errors.New("codemode: program did not settle")
	}
}

func installConsole(vm *goja.Runtime, lines *[]string) {
	console := vm.NewObject()
	logger := func(call goja.FunctionCall) goja.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, arg := range call.Arguments {
			parts = append(parts, formatConsoleArg(arg))
		}
		*lines = append(*lines, strings.Join(parts, " "))
		return goja.Undefined()
	}
	for _, name := range []string{"log", "info", "warn", "error", "debug"} {
		console.Set(name, logger)
	}
	_ = vm.Set("console", console)
}

func formatConsoleArg(v goja.Value) string {
	if v == nil {
		return "undefined"
	}
	if _, ok := v.Export().(string); ok {
		return v.String()
	}
	b, err := json.Marshal(v.Export())
	if err != nil {
		return v.String()
	}
	return string(b)
}

func formatResult(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	if _, ok := v.(*goja.Object); ok {
		b, err := json.MarshalIndent(v.Export(), "", "  ")
		if err != nil {
			return v.String()
		}
		return string(b)
	}
	if s, ok := v.Export().(string); ok {
		return s
	}
	return fmt.Sprint(v.Export())
}

func joinOutput(consoleOut, resultOut string) string {
	switch {
	case consoleOut != "" && resultOut != "":
		return consoleOut + "\n" + resultOut
	case consoleOut != "":
		return consoleOut
	default:
		return resultOut
	}
}

func truncateOutput(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	limit := max - len(truncatedOutputMarker)
	if limit < 0 {
		limit = 0
	}
	b := []byte(s)[:limit]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b) + truncatedOutputMarker
}

func valueText(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	return v.String()
}

func throwError(vm *goja.Runtime, msg string) {
	panic(vm.NewGoError(errors.New(msg)))
}

func installTools(vm *goja.Runtime, ctx context.Context, catalog Catalog, exec *Execution) {
	root := vm.NewObject()
	seen := make(map[string]bool)
	installToolList(vm, ctx, root, catalog.Tools, catalog.Namespaces, "", exec, seen)
	_ = vm.Set("tools", root)
}

func installToolList(
	vm *goja.Runtime,
	ctx context.Context,
	target *goja.Object,
	tools []Tool,
	namespaces []Namespace,
	prefix string,
	exec *Execution,
	seen map[string]bool,
) {
	for _, tool := range tools {
		t := tool
		dotted := prefix + t.Name
		fn := func(call goja.FunctionCall) goja.Value {
			return runTool(vm, ctx, exec, seen, dotted, t, call)
		}
		_ = target.Set(t.Name, fn)
	}
	for _, ns := range namespaces {
		child := vm.NewObject()
		installToolList(
			vm,
			ctx,
			child,
			ns.Tools,
			ns.Namespaces,
			prefix+ns.Name+".",
			exec,
			seen,
		)
		_ = target.Set(ns.Name, child)
	}
}

func runTool(
	vm *goja.Runtime,
	ctx context.Context,
	exec *Execution,
	seen map[string]bool,
	name string,
	tool Tool,
	call goja.FunctionCall,
) goja.Value {
	args := exportArgs(call)

	res, err := tool.Run(ctx, args)
	isErr := err != nil || res.IsError
	exec.ToolCalls = append(exec.ToolCalls, ToolCall{
		Name:    name,
		Args:    args,
		IsError: isErr,
	})

	if err != nil {
		throwError(vm, err.Error())
	}
	if res.IsError {
		throwError(vm, res.Output)
	}

	if len(res.Metadata) > 0 {
		if exec.Metadata == nil {
			exec.Metadata = make(map[string]any)
		}
		exec.Metadata[name] = res.Metadata
	}
	for _, file := range res.Files {
		if seen[file] {
			continue
		}
		seen[file] = true
		exec.Files = append(exec.Files, file)
	}

	return vm.ToValue(res.Output)
}

func exportArgs(call goja.FunctionCall) map[string]any {
	if len(call.Arguments) == 0 {
		return nil
	}
	arg := call.Arguments[0]
	if arg == nil || goja.IsUndefined(arg) || goja.IsNull(arg) {
		return nil
	}
	if _, ok := arg.(*goja.Object); !ok {
		return nil
	}
	if m, ok := arg.Export().(map[string]any); ok {
		return m
	}
	return nil
}

func installFetch(vm *goja.Runtime, ctx context.Context, opts Options) {
	_ = vm.Set("fetch", func(call goja.FunctionCall) goja.Value {
		return runFetch(vm, ctx, opts, call)
	})
}

func runFetch(
	vm *goja.Runtime,
	ctx context.Context,
	opts Options,
	call goja.FunctionCall,
) goja.Value {
	rawURL := fetchURL(call.Argument(0))
	if rawURL == "" {
		throwError(vm, "fetch: missing URL")
	}

	method, headers, body := fetchInit(call.Argument(1))

	req, err := http.NewRequestWithContext(ctx, method, rawURL, strings.NewReader(body))
	if err != nil {
		throwError(vm, err.Error())
	}
	if opts.UserAgent != "" {
		req.Header.Set("User-Agent", opts.UserAgent)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := opts.HTTPClient.Do(req)
	if err != nil {
		throwError(vm, err.Error())
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, opts.MaxResponseBytes+1))
	if err != nil {
		throwError(vm, err.Error())
	}
	truncated := false
	if int64(len(data)) > opts.MaxResponseBytes {
		data = data[:opts.MaxResponseBytes]
		truncated = true
	}
	text := trimUTF8(string(data))
	if truncated {
		text += truncatedResponseMarker
	}

	response := vm.NewObject()
	_ = response.Set("ok", resp.StatusCode >= 200 && resp.StatusCode < 300)
	_ = response.Set("status", resp.StatusCode)
	_ = response.Set("statusText", resp.Status)
	_ = response.Set("url", resp.Request.URL.String())
	_ = response.Set("redirected", resp.Request.Response != nil)
	_ = response.Set("headers", headerObject(vm, resp.Header))
	_ = response.Set("text", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(text)
	})
	_ = response.Set("json", func(goja.FunctionCall) goja.Value {
		var decoded any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			throwError(vm, err.Error())
		}
		return vm.ToValue(decoded)
	})
	return response
}

func fetchURL(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	if obj, ok := v.(*goja.Object); ok {
		url := obj.Get("url")
		if goja.IsUndefined(url) || goja.IsNull(url) {
			url = obj.Get("href")
		}
		if url == nil || goja.IsUndefined(url) || goja.IsNull(url) {
			return ""
		}
		return url.String()
	}
	return v.String()
}

func fetchInit(v goja.Value) (method string, headers map[string]string, body string) {
	method = http.MethodGet
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return method, nil, ""
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return method, nil, ""
	}
	if m := obj.Get("method"); m != nil && !goja.IsUndefined(m) && !goja.IsNull(m) {
		method = m.String()
	}
	if h := obj.Get("headers"); h != nil && !goja.IsUndefined(h) && !goja.IsNull(h) {
		if hObj, ok := h.(*goja.Object); ok {
			headers = make(map[string]string)
			for _, key := range hObj.Keys() {
				headers[key] = hObj.Get(key).String()
			}
		}
	}
	if b := obj.Get("body"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
		body = b.String()
	}
	return method, headers, body
}

func headerObject(vm *goja.Runtime, header http.Header) *goja.Object {
	obj := vm.NewObject()
	for key, values := range header {
		_ = obj.Set(key, strings.Join(values, ", "))
	}
	return obj
}

func trimUTF8(s string) string {
	b := []byte(s)
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}
