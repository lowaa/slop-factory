package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// The switch settings: live keys, which a reload applies, and which the
// user may override at run time from the management page's Settings.
const (
	KeySafeLinkedDeletion = "ticketing.safe_linked_ticket_deletion"
	KeySafeGitHubDeletion = "ticketing.safe_github_backed_ticket_deletion"
	KeyWorkflowEnabled    = "workflow.enabled"
)

// DeletionKeys is every safe deletion setting, in Effective's order.
var DeletionKeys = []string{KeySafeLinkedDeletion, KeySafeGitHubDeletion}

// SwitchKeys is every switch setting, in Effective's order.
var SwitchKeys = append(append([]string{}, DeletionKeys...), KeyWorkflowEnabled)

// ErrInvalidSwitchOverride is an override of a key that isn't a switch setting.
var ErrInvalidSwitchOverride = errors.New("invalid setting override")

// SafeLinkedDeletion is whether deleting a ticket others wait on is refused.
func (c *Config) SafeLinkedDeletion() bool { return *c.Ticketing.SafeLinkedTicketDeletion }

// SafeGitHubDeletion is whether deleting a GitHub-backed ticket is refused.
func (c *Config) SafeGitHubDeletion() bool { return *c.Ticketing.SafeGitHubBackedTicketDeletion }

// FileSwitch is key's value in the config file, whatever overrides it.
func (c *Config) FileSwitch(key string) bool { return *c.fileConfig().switchField(key) }

// WithSwitchOverrides is c with overrides (a value by key) in place of
// its switch settings. The result is a copy: c is unchanged, and
// its Effective names each overridden value's source as Override.
func (c *Config) WithSwitchOverrides(overrides map[string]bool) (*Config, error) {
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		if !slices.Contains(SwitchKeys, key) {
			return nil, fmt.Errorf("%w: %s isn't one (have: %v)", ErrInvalidSwitchOverride, key, SwitchKeys)
		}
	}
	out := *c
	out.file = c.fileConfig()
	out.Ticketing.SafeLinkedTicketDeletion = ptr(*c.Ticketing.SafeLinkedTicketDeletion)
	out.Ticketing.SafeGitHubBackedTicketDeletion = ptr(*c.Ticketing.SafeGitHubBackedTicketDeletion)
	out.switchOverrides = maps.Clone(overrides)
	for key, v := range overrides {
		*out.switchField(key) = v
	}
	return &out, nil
}

// defaultSafeDeletion turns on each safe deletion setting the file leaves
// out.
func (t *Ticketing) defaultSafeDeletion() {
	for _, f := range []**bool{&t.SafeLinkedTicketDeletion, &t.SafeGitHubBackedTicketDeletion} {
		if *f == nil {
			*f = ptr(true)
		}
	}
}

// switchChanges are the switch settings next changes from c, for
// a reload's Applied.
func (c *Config) switchChanges(next *Config) []Change {
	var out []Change
	for _, key := range SwitchKeys {
		if was, is := *c.switchField(key), *next.switchField(key); was != is {
			out = append(out, Change{Key: key, What: Changed, Old: strconv.FormatBool(was), New: strconv.FormatBool(is)})
		}
	}
	return out
}

func (c *Config) switchField(key string) *bool {
	switch key {
	case KeySafeLinkedDeletion:
		return c.Ticketing.SafeLinkedTicketDeletion
	case KeySafeGitHubDeletion:
		return c.Ticketing.SafeGitHubBackedTicketDeletion
	case KeyWorkflowEnabled:
		return &c.Workflow.Enabled
	}
	panic("config: no switch setting " + strconv.Quote(key))
}

// switchNote says what a switch setting turned off does. On, the default,
// needs no note: doctor and install list the settings with notes, and a
// guard in place is nothing to look at.
func switchNote(key string, on bool) string {
	if key == KeyWorkflowEnabled {
		if on {
			return "new tickets the user files start in the team workflow; agent tickets follow the one they were filed from"
		}
		return "new tickets the user files start outside the team workflow; agent tickets follow the one they were filed from"
	}
	switch {
	case on:
		return ""
	case key == KeySafeLinkedDeletion:
		return "deleting a ticket others wait on unblocks them"
	default:
		return "deleting a GitHub issue's ticket deletes slop-bot's copy only"
	}
}
