//go:build !linux && !windows && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package main

import "os"

// Unsupported platforms do not guess terminal status from a character device.
func isTerminalFile(_ *os.File) bool {
	return false
}
