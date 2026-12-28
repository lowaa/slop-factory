package devices

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// used is the graphics memory that shows a model is there: any program that only
// looks at a card takes a little.
const used = 32 << 20

// Holding is the address of the card that a process has its model on, or "" for none.
// An engine can fall back to the CPU without a word that can be relied on, but the
// kernel knows whose memory is where. proc is where procfs is mounted, /proc if blank.
func Holding(proc string, pid int) string {
	if proc == "" {
		proc = "/proc"
	}
	files, _ := filepath.Glob(fmt.Sprintf("%s/%d/fdinfo/*", proc, pid)) // the pattern is fine
	for _, f := range files {
		info, err := os.ReadFile(f) // #nosec G304 -- the kernel's
		if err != nil {
			continue // closed meanwhile
		}
		if card, held := graphicsMemory(info); held >= used {
			return card
		}
	}
	return ""
}

// graphicsMemory reads the kernel's drm-usage-stats: whose memory a file
// descriptor of a graphics card holds, and how many bytes.
func graphicsMemory(info []byte) (card string, held int64) {
	lines := bufio.NewScanner(bytes.NewReader(info))
	for lines.Scan() {
		key, value, _ := strings.Cut(lines.Text(), ":")
		value = strings.TrimSpace(value)
		switch {
		case key == "drm-pdev":
			card = value
		case strings.HasPrefix(key, "drm-resident-"), strings.HasPrefix(key, "drm-memory-"):
			number, unit, _ := strings.Cut(value, " ")
			n, err := strconv.ParseInt(number, 10, 64)
			if err != nil {
				continue
			}
			switch unit {
			case "KiB":
				n <<= 10
			case "MiB":
				n <<= 20
			}
			held = max(held, n)
		}
	}
	return card, held
}
