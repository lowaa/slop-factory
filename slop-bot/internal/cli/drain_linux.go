//go:build linux

package cli

import "golang.org/x/sys/unix"

// drainTerminal is tcdrain(3): TCSBRK with a non-zero argument.
func drainTerminal(fd int) error { return unix.IoctlSetInt(fd, unix.TCSBRK, 1) }
