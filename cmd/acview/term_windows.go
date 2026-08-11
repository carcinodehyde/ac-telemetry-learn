//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode     = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode     = kernel32.NewProc("SetConsoleMode")
	procSetConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	enableVirtualTerminal  = uint32(0x0004)
	codepageUTF8           = uintptr(65001)
)

// enableANSI turns on VT escape processing. Without it, older conhost prints
// the escape sequences literally instead of drawing. Windows Terminal already
// has it on; this makes the plain console work too.
func enableANSI() {
	h, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return
	}
	var mode uint32
	if r, _, _ := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode))); r == 0 {
		return
	}
	procSetConsoleMode.Call(uintptr(h), uintptr(mode|enableVirtualTerminal))
	// The box-drawing characters are UTF-8.
	procSetConsoleOutputCP.Call(codepageUTF8)
}
