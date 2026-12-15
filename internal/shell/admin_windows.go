//go:build windows

package shell

import (
	"os"
	"syscall"
	"unsafe"
)

func isAdmin() bool {
	f, err := os.Open("\\\\.\\PHYSICALDRIVE0")
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// EnableVT turns on ANSI escape processing and UTF-8 output in the Windows console.
func EnableVT() {
	k32 := syscall.NewLazyDLL("kernel32.dll")
	getMode := k32.NewProc("GetConsoleMode")
	setMode := k32.NewProc("SetConsoleMode")
	setCP := k32.NewProc("SetConsoleOutputCP")
	setCP.Call(65001)
	for _, h := range []syscall.Handle{syscall.Stdout, syscall.Stderr} {
		var mode uint32
		if r, _, _ := getMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode))); r != 0 {
			setMode.Call(uintptr(h), uintptr(mode|0x0004|0x0001))
		}
	}
}
