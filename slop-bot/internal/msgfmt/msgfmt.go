// Package msgfmt formats message text shared by the daemon and the CLI.
package msgfmt

import "strings"

// Quote is a message body as an agent reads it, every line prefixed with
// "> ": a body can't then pass for a header only slop-bot writes, here or
// in `slop-bot inbox`.
func Quote(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	return strings.Join(lines, "\n")
}
