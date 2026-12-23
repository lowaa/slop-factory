package driverkit

import "strings"

// LastLine is out's last non-blank line, trimmed: what a driver quotes of a
// harness's stderr or screen when it says why the harness failed.
func LastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, " \n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}
