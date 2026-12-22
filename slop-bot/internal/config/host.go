package config

import (
	"os"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Host is what this machine is to the tickets it may work: one is started
// here only when the host provides every label it needs.
type Host struct {
	// Name is the host's, which a ticket pins itself to as host:<name>.
	// Blank means the machine's hostname (DefaultHostName).
	Name string `yaml:"name"`
	// Provides are the host's capabilities, such as gpu.
	Provides []string `yaml:"provides"`
}

// EffectiveName is the host's name, given or its machine's; "" when it has
// none (DefaultHostName).
func (h *Host) EffectiveName() string {
	if h.Name != "" {
		return h.Name
	}
	return DefaultHostName()
}

// Labels are what the host provides: its capabilities, and its own name's
// label.
func (h *Host) Labels() []string {
	name := h.EffectiveName()
	labels := append([]string{}, h.Provides...)
	if name != "" {
		labels = append(labels, tickets.HostLabel(name))
	}
	return tickets.NormalLabels(labels)
}

// DefaultHostName is the machine's hostname as a host's name: lowercase, up
// to its first dot, since the rest is whichever network it is on. Blank
// when the machine has none that would do, which leaves the host without a
// name to pin a ticket to rather than stopping the daemon.
func DefaultHostName() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	return hostNameOf(host)
}

func hostNameOf(host string) string {
	name, _, _ := strings.Cut(strings.ToLower(host), ".")
	if tickets.CheckCapability(name) != nil {
		return ""
	}
	return name
}

func (c *Config) validateHost(v *validation) {
	if c.Host.Name != "" {
		if err := tickets.CheckCapability(c.Host.Name); err != nil {
			v.add("host.name: %v", err)
		}
	}
	// One place is the host's own label's.
	if n := len(c.Host.Provides); n >= tickets.MaxLabels {
		v.add("host.provides: %d labels, at most %d", n, tickets.MaxLabels-1)
	}
	for i, l := range c.Host.Provides {
		// Not CheckLabels: a host: label here would claim another's name.
		if err := tickets.CheckCapability(l); err != nil {
			v.add("host.provides[%d]: %v", i, err)
		}
	}
}
