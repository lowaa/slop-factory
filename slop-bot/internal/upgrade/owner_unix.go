//go:build unix

package upgrade

import (
	"os"
	"syscall"
)

// ownerOf is info's owning uid.
func ownerOf(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
