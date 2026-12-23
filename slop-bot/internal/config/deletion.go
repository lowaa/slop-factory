package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// The safe deletion settings: live keys, which a reload applies, and which
// the user may override at run time from the management page's Settings.
const (
	KeySafeLinkedDeletion = "ticketing.safe_linked_ticket_deletion"
	KeySafeGitHubDeletion = "ticketing.safe_github_backed_ticket_deletion"
)

// DeletionKeys is every safe deletion setting, in Effective's order.
var DeletionKeys = []string{KeySafeLinkedDeletion, KeySafeGitHubDeletion}

// ErrInvalidDeletionOverride is an override of a key that isn't a safe
// deletion setting.
var ErrInvalidDeletionOverride = errors.New("invalid safe deletion override")

// SafeLinkedDeletion is whether deleting a ticket others wait on is refused.
func (c *Config) SafeLinkedDeletion() bool { return *c.Ticketing.SafeLinkedTicketDeletion }

// SafeGitHubDeletion is whether deleting a GitHub-backed ticket is refused.
func (c *Config) SafeGitHubDeletion() bool { return *c.Ticketing.SafeGitHubBackedTicketDeletion }

// FileDeletion is key's value in the config file, whatever overrides it.
func (c *Config) FileDeletion(key string) bool { return *c.fileConfig().deletionField(key) }

// WithDeletionOverrides is c with overrides (a value by key) in place of
// its safe deletion settings. The result is a copy: c is unchanged, and
// its Effective names each overridden value's source as Override.
func (c *Config) WithDeletionOverrides(overrides map[string]bool) (*Config, error) {
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		if !slices.Contains(DeletionKeys, key) {
			return nil, fmt.Errorf("%w: %s isn't one (have: %v)", ErrInvalidDeletionOverride, key, DeletionKeys)
		}
	}
	out := *c
	out.file = c.fileConfig()
	out.Ticketing.SafeLinkedTicketDeletion = ptr(*c.Ticketing.SafeLinkedTicketDeletion)
	out.Ticketing.SafeGitHubBackedTicketDeletion = ptr(*c.Ticketing.SafeGitHubBackedTicketDeletion)
	out.deletionOverrides = maps.Clone(overrides)
	for key, v := range overrides {
		*out.deletionField(key) = v
	}
	return &out, nil
}

func (c *Config) deletionField(key string) *bool {
	switch key {
	case KeySafeLinkedDeletion:
		return c.Ticketing.SafeLinkedTicketDeletion
	case KeySafeGitHubDeletion:
		return c.Ticketing.SafeGitHubBackedTicketDeletion
	}
	panic("config: no safe deletion setting " + strconv.Quote(key))
}

// deletionNote says what a safe deletion setting's value does.
func deletionNote(key string, on bool) string {
	switch {
	case key == KeySafeLinkedDeletion && on:
		return "deleting a ticket others wait on is refused"
	case key == KeySafeLinkedDeletion:
		return "deleting a ticket others wait on unblocks them"
	case on:
		return "deleting a GitHub issue's ticket is refused: close the issue on GitHub"
	default:
		return "deleting a GitHub issue's ticket deletes slop-bot's copy only"
	}
}
