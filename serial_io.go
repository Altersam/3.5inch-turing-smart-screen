//go:build windows

package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	createEvent         = kernel.NewProc("CreateEventW")
	getOverlappedResult = kernel.NewProc("GetOverlappedResult")
)

// One serial goroutine owns this handle and event. Keep the buffer and
// OVERLAPPED alive until Windows completes the request, including cancellation.
type serialIO struct {
	h, event syscall.Handle
}

func newSerialIO(h syscall.Handle) (serialIO, error) {
	event, _, err := createEvent.Call(0, 1, 0, 0)
	if event == 0 {
		return serialIO{}, err
	}
	return serialIO{h, syscall.Handle(event)}, nil
}

func (s serialIO) close() {
	syscall.CloseHandle(s.h)
	syscall.CloseHandle(s.event)
}

func (s serialIO) transfer(buf []byte, write bool, timeout time.Duration) (int, error) {
	ov := syscall.Overlapped{HEvent: s.event}
	var pins runtime.Pinner
	pins.Pin(&ov)
	pins.Pin(&buf[0])
	defer pins.Unpin()
	var count uint32
	var err error
	if write {
		err = syscall.WriteFile(s.h, buf, &count, &ov)
	} else {
		err = syscall.ReadFile(s.h, buf, &count, &ov)
	}
	if err != syscall.ERROR_IO_PENDING {
		return int(count), err
	}
	result, waitErr := syscall.WaitForSingleObject(s.event, uint32(timeout.Milliseconds()))
	if result != syscall.WAIT_OBJECT_0 || waitErr != nil {
		syscall.CancelIoEx(s.h, &ov)
		// Even a successful CancelIoEx only requested cancellation. Drain
		// completion before closing the port or reusing its event.
		getOverlappedResult.Call(uintptr(s.h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&count)), 1)
		if waitErr != nil {
			return int(count), waitErr
		}
		return int(count), fmt.Errorf("serial I/O after %s: %w", timeout, os.ErrDeadlineExceeded)
	}
	r, _, err := getOverlappedResult.Call(uintptr(s.h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&count)), 0)
	if r == 0 {
		return int(count), err
	}
	return int(count), nil
}
