package tickets

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Routing: a ticket lists what it needs (Ticket.Needs), a machine what it
// provides (Machine.Provides), both as labels, and a machine may claim a
// ticket only when it provides everything the ticket needs. A label is a
// capability ("gpu") or a host's name behind HostPrefix ("host:den"), which
// a machine provides for itself: needing one pins the ticket to that host.

const (
	// HostPrefix marks a label as a host's name. No capability can contain
	// a colon, so none can be mistaken for a host.
	HostPrefix = "host:"
	// MaxLabels bounds a ticket's needs, and what a machine provides.
	MaxLabels = 16
	// MaxLabelLen bounds a label, its HostPrefix aside: a DNS label's
	// length, so any machine's short hostname fits.
	MaxLabelLen = 63
)

var (
	// ErrUnmetNeeds refuses a claim by a machine that doesn't provide what
	// the ticket needs.
	ErrUnmetNeeds = errors.New("tickets: the machine doesn't provide what the ticket needs")
	// ErrHostPinUserOnly: which of the user's machines work is tied to is
	// the user's call. An agent says what the work needs, not where it runs.
	ErrHostPinUserOnly = fmt.Errorf("%w: only the user may pin a ticket to a host, or lift a pin", ErrNotPermitted)
)

// Machine is a machine claiming a ticket. It says what it provides with
// each claim, so the system judges by what is true now and keeps no
// register of machines that could go stale.
type Machine struct {
	ID ident.MachineID
	// Provides are its labels, its own host label among them.
	Provides []string
}

// Host is the machine's name: that of the host label it provides, blank
// when it provides none.
func (m *Machine) Host() string {
	for _, l := range m.Provides {
		if name, ok := strings.CutPrefix(l, HostPrefix); ok {
			return name
		}
	}
	return ""
}

var labelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// HostLabel is the label a host of that name provides.
func HostLabel(name string) string { return HostPrefix + name }

// CheckCapability refuses a label that isn't a capability's: a host's name
// without its prefix obeys the same rule.
func CheckCapability(label string) error {
	if len(label) > MaxLabelLen || !labelRe.MatchString(label) {
		return fmt.Errorf("%w: label %q: want lowercase letters, digits, '.', '_' or '-', "+
			"a letter or digit first, at most %d characters", ErrInvalid, label, MaxLabelLen)
	}
	return nil
}

// CheckLabels refuses a list with a malformed label, or too many.
func CheckLabels(labels []string) error {
	if len(labels) > MaxLabels {
		return fmt.Errorf("%w: %d labels, at most %d", ErrInvalid, len(labels), MaxLabels)
	}
	for _, l := range labels {
		if err := CheckCapability(strings.TrimPrefix(l, HostPrefix)); err != nil {
			return err
		}
	}
	return nil
}

// NormalLabels is labels as they are stored: a set, so sorted, each once,
// and nil when empty.
func NormalLabels(labels []string) []string {
	if len(labels) == 0 {
		return nil
	}
	return slices.Compact(slices.Sorted(slices.Values(labels)))
}

// Unmet are the needs that provides lacks.
func Unmet(needs, provides []string) []string {
	var out []string
	for _, n := range needs {
		if !slices.Contains(provides, n) {
			out = append(out, n)
		}
	}
	return out
}

// hostPins are the host labels among labels, normalised.
func hostPins(labels []string) []string {
	return NormalLabels(slices.DeleteFunc(slices.Clone(labels), func(l string) bool { return !strings.HasPrefix(l, HostPrefix) }))
}

// checkNeeds judges `by` replacing cur, a ticket's needs, with next. A new
// ticket has none.
func checkNeeds(by ident.Principal, cur, next []string) error {
	if err := CheckLabels(next); err != nil {
		return err
	}
	if !by.IsUser() && !slices.Equal(hostPins(cur), hostPins(next)) {
		return ErrHostPinUserOnly
	}
	return nil
}
