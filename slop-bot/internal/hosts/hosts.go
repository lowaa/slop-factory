// Package hosts is what a host sharing its tickets with others works out
// about one of them: whether it can work it, and whether another does. With
// tickets of its own (local mode, GitHub Issues) there is no other host, and
// nothing here applies.
package hosts

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ErrElsewhere refuses what only the host working the ticket can do.
var ErrElsewhere = errors.New("the ticket is worked on another host")

// Other is the name of the host other than machine that works t; "" when
// there is none.
func Other(t *tickets.Ticket, machine ident.MachineID) string {
	if t.ClaimedBy == "" || t.ClaimedBy == machine {
		return ""
	}
	return cmp.Or(t.ClaimedHost, string(t.ClaimedBy))
}

// Elsewhere is ErrElsewhere, saying where, when a host other than machine
// works t.
func Elsewhere(t *tickets.Ticket, machine ident.MachineID) error {
	host := Other(t, machine)
	if host == "" {
		return nil
	}
	return fmt.Errorf("%w: ticket %s is on %s: run this there", ErrElsewhere, t.ID, host)
}

// Lacks is what t needs that a host with cfg hasn't got, which another
// sharing its tickets may; "" when nothing. loaded reports whether a
// harness in cfg can start agents: one whose program is missing can't.
func Lacks(t *tickets.Ticket, cfg *config.Config, loaded func(harness string) bool) string {
	var lacks []string
	provides := cfg.Host.Labels()
	if unmet := tickets.Unmet(t.Needs, provides); len(unmet) > 0 {
		has := "nothing"
		if len(provides) > 0 {
			has = strings.Join(provides, ", ")
		}
		lacks = append(lacks, fmt.Sprintf("needs %s; this host provides %s", strings.Join(unmet, ", "), has))
	}
	if !cfg.Ticketing.Shared() {
		return strings.Join(lacks, "; ")
	}
	var repos []string
	for _, r := range t.Repos {
		if _, ok := cfg.Repo(r); !ok && !slices.Contains(repos, r) {
			repos = append(repos, r)
		}
	}
	if len(repos) > 0 {
		lacks = append(lacks, "this host doesn't have "+strings.Join(repos, ", "))
	}
	if name := agentspec.Resolve(t.Agent, cfg).Harness; cfg.Harnesses[name] == nil || !loaded(name) {
		lacks = append(lacks, "this host doesn't run "+name)
	}
	return strings.Join(lacks, "; ")
}
