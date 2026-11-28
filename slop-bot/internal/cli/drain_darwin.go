//go:build darwin

package cli

import "golang.org/x/sys/unix"

// drainTerminal is tcdrain(3): TIOCDRAIN, which takes no argument.
func drainTerminal(fd int) error { return unix.IoctlSetInt(fd, unix.TIOCDRAIN, 0) }
