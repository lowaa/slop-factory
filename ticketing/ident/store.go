package ident

import (
	"fmt"
	"regexp"
)

// StoreID names one ticket store for good: the tickets one database or one
// issue tracker numbers. Two stores both have a ticket 3, so whatever is
// published under a ticket's name (its branches) carries the store's id as
// well. It is opaque and safe to publish: never a user, machine or project
// name.
//
// It never starts with 't', so a branch under slop-bot/<store>/ can't be
// read as one from before stores had ids, slop-bot/t<ticket>/.
type StoreID string

var storeIDRe = regexp.MustCompile(`^[a-su-z][a-z0-9]{5,23}$`)

// CheckStoreID refuses an id that isn't 6 to 24 lowercase letters and
// digits, starting with a letter other than 't'.
func CheckStoreID(id StoreID) error {
	if !storeIDRe.MatchString(string(id)) {
		return fmt.Errorf("%w: store id %q: want 6 to 24 lowercase letters and digits, starting with a letter other than 't'",
			ErrInvalidID, id)
	}
	return nil
}
