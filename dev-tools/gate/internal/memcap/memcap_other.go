//go:build !linux

package memcap

import "errors"

// Host is where control groups are had from: only Linux has them.
type Host struct{}

// System is this machine.
func System() *Host { return &Host{} }

// Available says why runs can't be limited here.
func (*Host) Available() error { return errors.New("only Linux can limit a run") }

// Enter is no scope.
func (*Host) Enter() (*Scope, error) { return nil, nil }

// Limit is never reached, as there is no scope.
func (*Scope) Limit(float64) (*Group, error) { return nil, errors.ErrUnsupported }

// Exceeded is never reached, as there is no group.
func (*Group) Exceeded() bool { return false }
