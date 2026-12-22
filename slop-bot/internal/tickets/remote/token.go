package remote

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"syscall"
)

// token is this machine's credential. It prints as nothing worth having,
// whatever it is formatted or logged with.
type token string

func (token) String() string       { return "[redacted]" }
func (token) GoString() string     { return "[redacted]" }
func (token) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// ErrTokenFile is a token file that can't be used as it is.
var ErrTokenFile = errors.New("the token")

// maxToken is more than any token's length: a file longer than this isn't one.
const maxToken = 4096

// readToken reads the token at path, and refuses a file that someone else
// may have read or written.
func readToken(path string) (token, error) {
	// NONBLOCK, or opening a FIFO would wait for its writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- the user's own ticketing.token_file
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTokenFile, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTokenFile, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%w: %s isn't a regular file", ErrTokenFile, path)
	case !ok || int(st.Uid) != os.Getuid():
		return "", fmt.Errorf("%w: %s belongs to another user", ErrTokenFile, path)
	case info.Mode().Perm()&0o077 != 0:
		return "", fmt.Errorf("%w: %s can be read by others: chmod 600 it, and replace the token if anyone may have", ErrTokenFile, path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxToken+1))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTokenFile, err)
	}
	t := strings.TrimSpace(string(raw))
	if t == "" || len(raw) > maxToken || strings.ContainsFunc(t, func(r rune) bool { return r <= ' ' || r > '~' }) {
		// What is there isn't quoted: it may be a token with something added.
		return "", fmt.Errorf("%w: %s doesn't hold one token and nothing else", ErrTokenFile, path)
	}
	return token(t), nil
}
