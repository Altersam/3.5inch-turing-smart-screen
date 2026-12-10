//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	procCreateMutexW    = kernel.NewProc("CreateMutexW")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
)

const (
	hkeyCurrentUser     = 0x80000001
	keyWrite            = 0x0001 | 0x0002 // KEY_QUERY_VALUE | KEY_SET_VALUE
	errorAlreadyExists  = 183
	autostartValueName  = "Turing35Neon"
	autostartRunSubKey  = `Software\Microsoft\Windows\CurrentVersion\Run`
	instanceMutexHandle = uintptr(0)
)

var instanceMutex = instanceMutexHandle

// acquireSingleInstance keeps a single copy of the program running. The earlier
// build killed other processes by name; a mutex does the same job without
// touching anything else on the machine.
func acquireSingleInstance() bool {
	name, err := syscall.UTF16PtrFromString(`Local\Turing35NeonSingleInstance`)
	if err != nil {
		return true
	}
	h, _, e := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		// An existing copy running elevated can deny access to its mutex.
		return false
	}
	if errno, ok := e.(syscall.Errno); ok && errno == errorAlreadyExists {
		procClose.Call(h)
		return false
	}
	instanceMutex = h
	return true
}

// ensureAutostart writes the Run entry only when it is missing or points at
// another file, and does it through the registry API instead of starting
// reg.exe on every launch.
func ensureAutostart() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	value := `"` + exe + `"`
	path, err := syscall.UTF16PtrFromString(autostartRunSubKey)
	if err != nil {
		return
	}
	var h uintptr
	r, _, _ := procRegCreateKeyExW.Call(uintptr(hkeyCurrentUser), uintptr(unsafe.Pointer(path)), 0, 0, 0, keyWrite, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return
	}
	defer regClose(h)
	if current, ok := regString(h, autostartValueName); ok && current == value {
		return
	}
	name, err := syscall.UTF16PtrFromString(autostartValueName)
	if err != nil {
		return
	}
	data, err := syscall.UTF16FromString(value)
	if err != nil || len(data) == 0 {
		return
	}
	procRegSetValueExW.Call(h, uintptr(unsafe.Pointer(name)), 0, regSz, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
}
