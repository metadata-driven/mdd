package mdd

import (
	"bytes"
	"reflect"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
)

var runtimeContexts = struct {
	sync.Mutex
	next   uint64
	active map[uint64]*Context
}{active: make(map[uint64]*Context)}

var runtimeContextFrame = []byte(runtime.FuncForPC(reflect.ValueOf(callRuntimeContext).Pointer()).Name() + "(")

func execMDDContext(core *Context, fn func()) {
	runtimeContexts.Lock()
	runtimeContexts.next++
	id := runtimeContexts.next
	runtimeContexts.active[id] = core
	runtimeContexts.Unlock()
	defer func() {
		runtimeContexts.Lock()
		delete(runtimeContexts.active, id)
		runtimeContexts.Unlock()
	}()
	callRuntimeContext([2]uint64{id, 0}, fn)
}

// A two-element array is passed on the stack by the Go compiler's internal ABI.
// Keep the frame so the traceback can report the ID while fn is running.
//
//go:noinline
func callRuntimeContext(_ [2]uint64, fn func()) {
	fn()
}

// getRuntimeContext returns the innermost MDD execution context on the calling
// goroutine's stack. It returns nil outside an execution or when the traceback
// does not expose the nearest execution frame and its ID.
//
// This is a best-effort lookup that depends on the Go compiler's traceback format.
func getRuntimeContext() *Context {
	for line := range bytes.Lines(debug.Stack()) {
		if bytes.HasPrefix(line, []byte("...")) || bytes.HasPrefix(line, []byte("[originating from goroutine ")) {
			return nil
		}
		args, ok := bytes.CutPrefix(line, runtimeContextFrame)
		if !ok {
			continue
		}
		hexID, rest, ok := bytes.Cut(args, []byte(", "))
		if !ok || !bytes.HasPrefix(rest, []byte("0x0},")) {
			return nil
		}
		hexID, ok = bytes.CutPrefix(hexID, []byte("{0x"))
		if !ok {
			return nil
		}
		id, err := strconv.ParseUint(string(hexID), 16, 64)
		if err != nil {
			return nil
		}
		runtimeContexts.Lock()
		ctx := runtimeContexts.active[id]
		runtimeContexts.Unlock()
		return ctx
	}
	return nil
}
