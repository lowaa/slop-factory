// Package memcap keeps a run from taking more memory than it may, so that a
// runaway one is killed and not the machine it shares.
package memcap

import "os"

// Scope is a control group of gate's own, which a run's is made in.
type Scope struct{ Dir string }

// Group is the control group a run is started in.
type Group struct {
	// Dir is the open directory, for the start of the run.
	Dir *os.File
}

// Close lets go of the group. What the run left behind stays in it, limit
// included, until it ends.
func (g *Group) Close() error { return g.Dir.Close() }
