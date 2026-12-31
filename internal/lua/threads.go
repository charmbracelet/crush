package lua

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"

	glua "github.com/yuin/gopher-lua"
)

// maxNesting is how many calls of a plugin's functions, protected calls and
// coroutines can run within each other. Each takes a part of Go's stack or
// memory, neither of which gives Lua an error when it runs out: Crush ends.
const maxNesting = 1000

var errOverflow = errors.New("stack overflow")

// nestingKey is the key of how many are running within each other, an
// [atomic.Int32], in the context of a call.
type nestingKey struct{}

// nested returns the context for what runs within ctx. Once that is over leave
// must be called.
func nested(ctx context.Context) (_ context.Context, leave func(), _ error) {
	depth, _ := ctx.Value(nestingKey{}).(*atomic.Int32)
	if depth == nil {
		depth = new(atomic.Int32)
		ctx = context.WithValue(ctx, nestingKey{}, depth)
	}
	leave = func() { depth.Add(-1) }
	if depth.Add(1) > maxNesting {
		leave()
		return nil, nil, errOverflow
	}
	return ctx, leave, nil
}

// adaptThreads replaces the functions of Lua's library that run others on a
// thread, or should. The interpreter's own fall short of the manual:
//
//   - An error closes the variables of all functions of its thread, not just
//     of those that it ends. So after a pcall that failed, the function that
//     made it no longer shares its variables with its closures.
//   - A coroutine has the context of the call that created it, so it can't go
//     on once that has ended.
//   - Nothing notices when a coroutine is resumed while it waits, or when
//     coroutines run each other without end.
//   - A coroutine that coroutine.wrap made carries on after an error.
func (p *Plugin) adaptThreads(L *glua.LState) {
	L.SetGlobal("pcall", L.NewFunction(func(L *glua.LState) int {
		return protectedCall(L, nil)
	}))
	L.SetGlobal("xpcall", L.NewFunction(func(L *glua.LState) int {
		handler := L.CheckFunction(2)
		L.Remove(2)
		return protectedCall(L, handler)
	}))

	lib := L.GetGlobal("coroutine").(*glua.LTable)
	resume := lib.RawGetString("resume").(*glua.LFunction)
	resumeAny := resume.GFunction
	resume.GFunction = func(L *glua.LState) int {
		leave, err := p.enter(L, L.CheckThread(1))
		if err != nil {
			L.Push(glua.LFalse)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		defer leave()
		return resumeAny(L)
	}
	wrap := lib.RawGetString("wrap").(*glua.LFunction)
	wrapAny := wrap.GFunction
	wrap.GFunction = func(L *glua.LState) int {
		results := wrapAny(L)
		fn := L.Get(-1).(*glua.LFunction)
		co := fn.Upvalues[0].Value().(*glua.LState)
		run := fn.GFunction
		fn.GFunction = func(L *glua.LState) int {
			leave, err := p.enter(L, co)
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			defer func() {
				leave()
				if failure := recover(); failure != nil {
					co.Dead = true
					panic(failure)
				}
			}()
			return run(L)
		}
		return results
	}
}

// enter makes a coroutine part of the call that is about to resume it in L.
// leave must be called when it has yielded or ended.
func (p *Plugin) enter(L, co *glua.LState) (leave func(), _ error) {
	if p.resumed[co] {
		return nil, errors.New("this coroutine is still running: it waits for something, or is what resumes itself")
	}
	ctx, done, err := nested(contextOf(L))
	if err != nil {
		return nil, err
	}
	co.SetContext(ctx)
	p.resumed[co] = true
	return func() {
		delete(p.resumed, co)
		done()
	}, nil
}

// contextOf returns the context of a thread. The one that sets the interpreter
// up has none.
func contextOf(L *glua.LState) context.Context {
	if ctx := L.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// protectedCall calls the first argument with the others, for pcall and
// xpcall. That runs on a thread of its own, so that an error can only close
// the variables of functions that it ends.
func protectedCall(L *glua.LState, handler *glua.LFunction) int {
	fn := L.CheckAny(1)
	if fn.Type() != glua.LTFunction && L.GetMetaField(fn, "__call") == glua.LNil {
		L.Push(glua.LFalse)
		L.Push(glua.LString("attempt to call a " + fn.Type().String() + " value"))
		return 2
	}
	ctx, leave, err := nested(contextOf(L))
	if err != nil {
		L.RaiseError("%s", err.Error())
	}
	defer leave()
	thread, stop := L.NewThread()
	if stop != nil {
		stop() // of the context it replaces
	}
	thread.SetContext(ctx)
	arguments := L.GetTop() - 1
	for i := range arguments + 1 {
		thread.Push(L.Get(i + 1))
	}

	// To Lua the coroutine is still the one that made the call. But it is not
	// any more if the function resumed another that failed.
	running := L.G.CurrentThread
	err = protected(thread, arguments, handler)
	L.G.CurrentThread = running
	if err != nil {
		L.Push(glua.LFalse)
		L.Push(errorValue(L, err))
		return 2
	}
	L.Push(glua.LTrue)
	results := thread.GetTop()
	for i := range results {
		L.Push(thread.Get(i + 1))
	}
	return results + 1
}

// protected calls the function that thread has on its stack, below n arguments,
// and runs handler, if there is one, with what it raised. The results stay on
// the thread, which is for this call alone.
//
// The interpreter's own PCall wipes the thread after an error. But closures may
// still share variables with the functions that failed: those are only detached
// if the error was raised on that very thread, not if it came out of a coroutine
// or if the stack overflowed. So this leaves the thread as it is.
func protected(thread *glua.LState, n int, handler *glua.LFunction) (err error) {
	defer func() {
		failure := recover()
		if failure == nil {
			return
		}
		raised := caught(failure)
		if err = raised; handler == nil {
			return
		}
		top := thread.GetTop()
		thread.Push(handler)
		thread.Push(raised.Object)
		if err = protected(thread, 1, nil); err == nil {
			err = &glua.ApiError{Type: glua.ApiErrorError, Object: thread.Get(top + 1)}
		}
	}()
	thread.Call(n, glua.MultRet)
	return nil
}

// caught returns the error for what the interpreter panicked with, which is not
// always one that Lua code raised.
func caught(failure any) *glua.ApiError {
	if err, ok := failure.(*glua.ApiError); ok {
		return err
	}
	return &glua.ApiError{Type: glua.ApiErrorPanic, Object: glua.LString(fmt.Sprint(failure)), StackTrace: string(debug.Stack())}
}

// errorValue returns what a function that failed raised, for the caller in L.
func errorValue(L *glua.LState, err error) glua.LValue {
	var api *glua.ApiError
	if !errors.As(err, &api) || api.Object == nil {
		return glua.LString(err.Error())
	}
	// A function that is not written in Lua, such as error itself, does not
	// know its name or where it was called, with nothing else on its thread.
	if text, ok := api.Object.(glua.LString); ok && strings.HasPrefix(string(text), " ") {
		where := L.Where(1) + strings.Replace(string(text), " to main chunk (", " (", 1)
		return glua.LString(strings.TrimSpace(where))
	}
	return api.Object
}

// catchTypos makes it an error to ask the table at path, such as crush.ui, for
// something it does not have. Lua would say no more than that nil can't be
// called.
func catchTypos(L *glua.LState, table *glua.LTable, path string) {
	meta := L.NewTable()
	meta.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		var names []string
		table.ForEach(func(key, _ glua.LValue) { names = append(names, keyString(key)) })
		slices.Sort(names)
		name := keyString(L.Get(2))
		hint := suggest(name, names)
		if hint == "" {
			hint = "; there is " + joinWords(names)
		}
		L.RaiseError("there is no %s.%s%s", path, name, hint)
		return 0
	}))
	L.SetMetatable(table, meta)
}
