// Package socketdir makes directories for the sockets that engines listen on.
package socketdir

import (
	"os"

	servicekit "github.com/lowaa/go-service-kit"
)

// Dir is a directory that only this account can open.
type Dir string

// New makes one, in the account's runtime directory if there is one.
func New() (Dir, error) {
	// A relative XDG_RUNTIME_DIR is ignored, falling back to os.TempDir().
	runtime := servicekit.ResolveXDG("XDG_RUNTIME_DIR", os.Getenv, "").Path
	path, err := os.MkdirTemp(runtime, "slop-voice-")
	return Dir(path), err
}

// Close removes it, with any socket still in it.
func (d Dir) Close() error { return os.RemoveAll(string(d)) }
