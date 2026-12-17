//go:build windows

package main

import (
	"os"
	"syscall"
)

func isTerminalFile(file *os.File) bool {
	if file == nil {
		return false
	}
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(file.Fd()), &mode) == nil
}
