// Package socketdir makes directories for the sockets that engines listen on.
package socketdir

import "os"

// Dir is a directory that only this account can open.
type Dir string

// New makes one, in the account's runtime directory if there is one.
func New() (Dir, error) {
	path, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "slop-voice-")
	return Dir(path), err
}

// Close removes it, with any socket still in it.
func (d Dir) Close() error { return os.RemoveAll(string(d)) }
