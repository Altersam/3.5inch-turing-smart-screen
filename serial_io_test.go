//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Exercise the real Win32 overlapped I/O and cancellation paths without
// requiring a USB device. An open pipe peer that sends nothing stalls a read.
func openTestPipe(t *testing.T) (serialIO, syscall.Handle) {
	t.Helper()
	path := ptr16(fmt.Sprintf(`\\.\pipe\Turing35Neon-test-%d-%d`, os.Getpid(), time.Now().UnixNano()))
	h, _, err := kernel.NewProc("CreateNamedPipeW").Call(uintptr(unsafe.Pointer(path)),
		3|syscall.FILE_FLAG_OVERLAPPED, 0, 1, 4096, 4096, 0, 0)
	if h == invalidHandle {
		t.Fatal(err)
	}
	link, err := newSerialIO(syscall.Handle(h))
	if err != nil {
		syscall.CloseHandle(syscall.Handle(h))
		t.Fatal(err)
	}
	t.Cleanup(link.close)
	client, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.CloseHandle(client) })
	return link, client
}

func TestSerialDeadlineAndHelloOnWindows(t *testing.T) {
	link, client := openTestPipe(t)
	buf := make([]byte, 6)
	if _, err := link.transfer(buf, false, 50*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := link.transfer(make([]byte, 128*1024), true, 50*time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	var n uint32
	if err := syscall.WriteFile(client, bytes.Repeat([]byte{1}, 6), &n, nil); err != nil {
		t.Fatal(err)
	}
	p := port{serialIO: link}
	if ack, err := p.hello(); err != nil || !ack {
		t.Fatal(ack, err)
	}
}

func TestTurzx35WakeAndRectangleOnWindows(t *testing.T) {
	link, client := openTestPipe(t)
	// Sixteen rows distinguish the TURZX path from the eight-row fallback.
	const w, h = 4, 16
	want := []byte{0, 0, 0, 0, 0, 255}
	want = append(want, orientationCommand(2, dispW, dispH)...)
	want = append(want, 0, 0, 0, 0, 0, 109)
	want = append(want, cmd(0, 0, w-1, h-1, 197)...)
	want = append(want, make([]byte, w*h*2)...)
	want = append(want, 0, 0, 0, 0, 0, 255)
	p := port{serialIO: link, turzx35: true}
	if err := p.initScreen(); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if err := p.region(img, 0, 0, w, h); err != nil {
		t.Fatal(err)
	}
	if err := p.probe(img, false); err != nil {
		t.Fatal(err)
	}
	if err := p.probe(img, true); err != nil {
		t.Fatal(err)
	}
	var available uint32
	ok, _, err := kernel.NewProc("PeekNamedPipe").Call(uintptr(client), 0, 0, 0, uintptr(unsafe.Pointer(&available)), 0)
	if ok == 0 || available != uint32(len(want)) {
		t.Fatalf("pipe contains %d bytes, want %d: %v", available, len(want), err)
	}
	got := make([]byte, available)
	var n uint32
	if err := syscall.ReadFile(client, got, &n, nil); err != nil || n != available || !bytes.Equal(got, want) {
		t.Fatalf("TURZX protocol: %x, read=%d error=%v", got, n, err)
	}
}
