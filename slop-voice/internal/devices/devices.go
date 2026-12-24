// Package devices finds this machine's graphics cards and decides which one
// a profile's device setting means.
package devices

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

var (
	// ErrNone means the card asked for isn't there.
	ErrNone = errors.New("devices: there is no such graphics card")
	// ErrUnclear means plain "gpu" could be more than one card.
	ErrUnclear = errors.New("devices: can't tell which graphics card is the largest: name one, as gpu:<number>")
)

// Card is a graphics card. Its number follows the PCI address, which, unlike
// the kernel's card numbers, doesn't change from one boot to the next.
type Card struct {
	Number int `json:"number"`
	// Address is the PCI address, such as 0000:03:00.0. Engines number
	// cards in ways of their own, so this is what they are given.
	Address string `json:"address"`
	Vendor  string `json:"vendor"`
	// ID is the PCI vendor and device.
	ID string `json:"id"`
	// Memory is in bytes, 0 where the driver doesn't say.
	Memory int64 `json:"memory"`
	// InUse is how much of it anything is using, nil where the driver
	// doesn't say.
	InUse *int64 `json:"-"`
	// Busy is from 0 to 1, whatever is using it, nil where the driver
	// doesn't say.
	Busy *float64 `json:"-"`
}

// Finder reads the cards from the kernel.
type Finder struct {
	// Sys is where sysfs is mounted. Default /sys.
	Sys string
}

var (
	cardName   = regexp.MustCompile(`^card[0-9]+$`)
	pciAddress = regexp.MustCompile(`^[0-9a-f]{4,8}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)
	vendors    = map[string]string{"1002": "AMD", "10de": "NVIDIA", "8086": "Intel"}
)

// Cards are the cards that can compute, by number.
func (f *Finder) Cards() ([]*Card, error) {
	sys := f.Sys
	if sys == "" {
		sys = "/sys"
	}
	class := filepath.Join(sys, "class", "drm")
	entries, err := os.ReadDir(class)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // no graphics driver at all
	}
	if err != nil {
		return nil, err
	}
	var cards []*Card
	for _, e := range entries {
		if !cardName.MatchString(e.Name()) {
			continue
		}
		if c := read(filepath.Join(class, e.Name(), "device")); c != nil {
			cards = append(cards, c)
		}
	}
	slices.SortFunc(cards, func(a, b *Card) int { return strings.Compare(a.Address, b.Address) })
	for i, c := range cards {
		c.Number = i
	}
	return cards, nil
}

// read is the card at dir, or nil for one that isn't on PCI or can only
// drive a display, as a server's management chip does.
func read(dir string) *Card {
	at, err := filepath.EvalSymlinks(dir)
	if err != nil || !pciAddress.MatchString(filepath.Base(at)) {
		return nil
	}
	if nodes, err := filepath.Glob(filepath.Join(at, "drm", "renderD*")); err != nil || len(nodes) == 0 {
		return nil
	}
	vendor, device := value(at, "vendor"), value(at, "device")
	c := &Card{Address: filepath.Base(at), ID: vendor + ":" + device, Vendor: vendors[vendor]}
	if c.Vendor == "" {
		c.Vendor = "unknown"
	}
	c.Memory, _ = strconv.ParseInt(value(at, "mem_info_vram_total"), 10, 64) // only amdgpu has these
	if n, err := strconv.ParseInt(value(at, "mem_info_vram_used"), 10, 64); err == nil {
		c.InUse = &n
	}
	if n, err := strconv.ParseFloat(value(at, "gpu_busy_percent"), 64); err == nil {
		busy := n / 100
		c.Busy = &busy
	}
	return c
}

func value(dir, name string) string {
	raw, _ := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- a fixed name in sysfs
	return strings.TrimPrefix(strings.TrimSpace(string(raw)), "0x")
}

// Find is the card d means, or nil for the CPU. Plain gpu is the card with
// the most memory: often there is a small one in the processor as well.
func (f *Finder) Find(d config.Device) (*Card, error) {
	if !d.GPU() {
		return nil, nil
	}
	cards, err := f.Cards()
	if err != nil {
		return nil, err
	}
	if n, ok := d.Number(); ok {
		if n >= len(cards) {
			return nil, ErrNone
		}
		return cards[n], nil
	}
	if len(cards) == 0 {
		return nil, ErrNone
	}
	if len(cards) == 1 {
		return cards[0], nil
	}
	if slices.ContainsFunc(cards, func(c *Card) bool { return c.Memory == 0 }) {
		return nil, ErrUnclear
	}
	return slices.MaxFunc(cards, func(a, b *Card) int { return int(min(max(a.Memory-b.Memory, -1), 1)) }), nil
}
