package keepawake

import (
	"context"
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

func acquireHost(context.Context) (lease, error) {
	const continuous = 0x80000000
	const systemRequired = 0x00000001
	ready := make(chan bool)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		result, _, _ := setThreadExecutionState.Call(continuous | systemRequired)
		ready <- result != 0
		if result == 0 {
			runtime.UnlockOSThread()
			return
		}
		<-stop
		cleared, _, _ := setThreadExecutionState.Call(continuous)
		if cleared != 0 {
			runtime.UnlockOSThread()
		}
		// If clearing fails, exiting locked retires the thread and its state.
	}()
	if !<-ready {
		return lease{}, errors.New("SetThreadExecutionState failed")
	}
	return lease{release: func() { close(stop); <-done }}, nil
}
