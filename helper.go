// SPDX-License-Identifier: LGPL-2.0-or-later

package flame

import (
	"runtime"
	"sync/atomic"
)

// helper runs parts of the work of the solver on a second goroutine. A nil
// helper is valid and leaves all the work to the caller.
type helper struct {
	work chan func()
	done chan struct{}
	// running means that the caller has not waited for the last task.
	running bool
}

const (
	// encoderProcs is the number of processors that a parallel encoder uses
	// with a helper. They run the caller, two builders, the solver and the
	// helper.
	encoderProcs = 5
	// helperPolls limits how often each side polls a channel before it
	// blocks. It takes several microseconds to wake a goroutine, which is
	// as long as some of the tasks. The limit is about 60 microseconds on an
	// Apple M-series processor, which is less than half of the time that the
	// solver needs for a frame.
	helperPolls = 24000
)

// parallelEncoders counts the running parallel encoders of the program.
var parallelEncoders atomic.Int32

// crowded reports whether the encoders need more processors than there are.
// The extra work of a helper then makes the program slower.
func crowded() bool {
	return int(parallelEncoders.Load())*encoderProcs > runtime.GOMAXPROCS(0)
}

func startHelper() *helper {
	parallelEncoders.Add(1)
	h := &helper{work: make(chan func(), 1), done: make(chan struct{}, 1)}
	go func() {
		defer parallelEncoders.Add(-1)
		for {
			run, ok := pollReceive(h.work)
			if !ok {
				return
			}
			run()
			h.done <- struct{}{}
		}
	}()
	return h
}

func (h *helper) stop() {
	if h != nil {
		close(h.work)
	}
}

// start runs a function on the helper. The caller must call wait before it
// uses the results or starts another function.
func (h *helper) start(run func()) {
	h.running = true
	h.work <- run
}

// wait returns when the helper has no work.
func (h *helper) wait() {
	if h != nil && h.running {
		pollReceive(h.done)
		h.running = false
	}
}

// split calls a function for two halves of n independent units, and returns
// when both calls are complete.
func (h *helper) split(n int, run func(start, end int)) {
	if h == nil || crowded() {
		run(0, n)
		return
	}
	h.start(func() { run(n/2, n) })
	run(0, n/2)
	h.wait()
}

func pollReceive[T any](c <-chan T) (T, bool) {
	polls := helperPolls
	if crowded() {
		polls = 0
	}
	for range polls {
		select {
		case v, ok := <-c:
			return v, ok
		default:
		}
	}
	v, ok := <-c
	return v, ok
}
