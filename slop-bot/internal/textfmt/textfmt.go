// Package textfmt is how slop-bot's text output writes the things every
// command shows: tables, missing values, ages.
package textfmt

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

// Dash stands in for an empty cell, so a table's columns still read.
func Dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Duration is d for a person, to the largest unit that matters: 42s, 5m,
// 3h20m, 2d.
func Duration(d time.Duration) string {
	d = max(d, 0).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// Table writes rows as columns two spaces apart, each line after indent,
// with no padding after a line's last cell. Rows may differ in length.
// Widths are display widths, so a wide character doesn't skew a column.
func Table(w io.Writer, indent string, rows [][]string) error {
	var widths []int
	for _, r := range rows {
		for i, c := range r {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], runewidth.StringWidth(c))
		}
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(indent)
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-runewidth.StringWidth(c)+2))
			}
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
