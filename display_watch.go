//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32           = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW  = advapi32.NewProc("RegOpenKeyExW")
	procRegEnumKeyExW  = advapi32.NewProc("RegEnumKeyExW")
	procRegQueryValueW = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey    = advapi32.NewProc("RegCloseKey")
	cfgmgr32           = syscall.NewLazyDLL("cfgmgr32.dll")
	locateDevNode      = cfgmgr32.NewProc("CM_Locate_DevNodeW")
	getDevNodeStatus   = cfgmgr32.NewProc("CM_Get_DevNode_Status")
	getDevNodeProperty = cfgmgr32.NewProc("CM_Get_DevNode_PropertyW")
	queryDosDevice     = kernel.NewProc("QueryDosDeviceW")
)

const (
	hkeyLocalMachine      = 0x80000002
	keyRead               = 0x20019
	regSz                 = 1
	errorNoMoreItems      = 259
	displayUSBID          = `USB\VID_1A86&PID_5722`
	usbDisplayRegistryKey = `SYSTEM\CurrentControlSet\Enum\` + displayUSBID
)

func regOpen(path string) (uintptr, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(uintptr(hkeyLocalMachine), uintptr(unsafe.Pointer(p)), 0, keyRead, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return 0, fmt.Errorf("RegOpenKeyEx %s: %d", path, r)
	}
	return h, nil
}

func regClose(h uintptr) { procRegCloseKey.Call(h) }

func regSubKeys(h uintptr) []string {
	var names []string
	buf := make([]uint16, 256)
	class := make([]uint16, 256)
	for i := uint32(0); i < 64; i++ {
		n := uint32(len(buf))
		classLen := uint32(len(class))
		var ft syscall.Filetime
		r, _, _ := procRegEnumKeyExW.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0,
			uintptr(unsafe.Pointer(&class[0])), uintptr(unsafe.Pointer(&classLen)), uintptr(unsafe.Pointer(&ft)))
		if r == errorNoMoreItems {
			break
		}
		if r != 0 {
			continue
		}
		if n > uint32(len(buf)) {
			n = uint32(len(buf))
		}
		names = append(names, syscall.UTF16ToString(buf[:n]))
	}
	return names
}

func regString(h uintptr, name string) (string, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var typ uint32
	buf := make([]uint16, 256)
	size := uint32(len(buf) * 2)
	r, _, _ := procRegQueryValueW.Call(h, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 || typ != regSz {
		return "", false
	}
	n := int(size / 2)
	if n > len(buf) {
		n = len(buf)
	}
	if n > 0 {
		n--
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf[:n])), true
}

type displayEndpoint struct {
	port, instance string
	arrival        uint64
}

// Windows keeps PortName for unplugged devices, even after another device has
// claimed the number. Only take it from a currently started PnP instance.
func presentDisplay(instance string) displayEndpoint {
	id := displayUSBID + `\` + instance
	var node, flags, problem uint32
	cr, _, _ := locateDevNode.Call(uintptr(unsafe.Pointer(&node)), uintptr(unsafe.Pointer(ptr16(id))), 0)
	if cr != 0 {
		return displayEndpoint{}
	}
	cr, _, _ = getDevNodeStatus.Call(uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&problem)), uintptr(node), 0)
	if cr != 0 || flags&8 == 0 || problem != 0 { // DN_STARTED
		return displayEndpoint{}
	}
	params, err := regOpen(usbDisplayRegistryKey + `\` + instance + `\Device Parameters`)
	if err != nil {
		return displayEndpoint{}
	}
	defer regClose(params)
	name, _ := regString(params, "PortName")
	port := strings.ToUpper(name)
	if !validCOM(port) {
		return displayEndpoint{}
	}
	// LastArrivalDate changes even for a quick replug between two polls
	// that reuses both the COM number and the USB instance ID.
	key := struct {
		format guid
		pid    uint32
	}{guid{0x83da6326, 0x97a6, 0x4088, [8]byte{0x94, 0x53, 0xa1, 0x92, 0x3f, 0x57, 0x3b, 0x29}}, 102}
	var arrival uint64
	var typ uint32
	size := uint32(unsafe.Sizeof(arrival))
	cr, _, _ = getDevNodeProperty.Call(uintptr(node), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&arrival)), uintptr(unsafe.Pointer(&size)), 0)
	if cr != 0 || typ != 16 || size != 8 { // DEVPROP_TYPE_FILETIME
		arrival = 0
	}
	return displayEndpoint{port: port, instance: id, arrival: arrival}
}

func validCOM(name string) bool {
	if !strings.HasPrefix(name, "COM") || len(name) < 4 {
		return false
	}
	for _, c := range name[3:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func findDisplay() displayEndpoint {
	override := strings.ToUpper(strings.TrimSpace(os.Getenv("TURING_COM")))
	if root, err := regOpen(usbDisplayRegistryKey); err == nil {
		defer regClose(root)
		for _, instance := range regSubKeys(root) {
			d := presentDisplay(instance)
			if d.port != "" && (override == "" || d.port == override) {
				return d
			}
		}
	}
	if validCOM(override) {
		var target [512]uint16
		n, _, _ := queryDosDevice.Call(uintptr(unsafe.Pointer(ptr16(override))), uintptr(unsafe.Pointer(&target[0])), uintptr(len(target)))
		if n != 0 {
			return displayEndpoint{port: override}
		}
	}
	return displayEndpoint{}
}
