// Package secretfile reads a key that the config names by its file.
package secretfile

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

const maxSize = 16 << 10

// Read refuses a file that other accounts can read: whoever can may already
// have the key. Its errors never quote what the file holds.
func Read(path string) (content.Text, error) {
	f, err := os.Open(path) // #nosec G304 -- the user names their own key file
	if err != nil {
		return content.Text{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return content.Text{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return content.Text{}, errors.New("secretfile: the file isn't private to its owner (chmod 600)")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize))
	if err != nil {
		return content.Text{}, err
	}
	key := strings.TrimSpace(string(raw))
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return content.Text{}, errors.New("secretfile: the file doesn't hold one key")
	}
	return content.NewText(key), nil
}
