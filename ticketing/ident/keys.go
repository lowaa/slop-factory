package ident

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ErrInvalidID is an id outside its charset, or too long.
var ErrInvalidID = errors.New("ident: invalid id")

// MaxTicketIDLen bounds a ticket id, its namespace included: a system's own
// ids must fit once qualified, or a client can't use them.
const MaxTicketIDLen = 64

// MaxPathSafeLen bounds an id's PathSafe spelling, which can be up to three
// times as long: a worktree's directory (t<ticket>-<repo>, with a repo name
// of up to 100 characters, and its ".t<ticket>-<repo>.resume" sibling) must
// fit a filesystem's 255-byte name. Ids that keep to lowercase, digits and
// a few separators (a UUID, "acme:42") are far inside it.
const MaxPathSafeLen = 144

// MaxNamespaceLen bounds a Namespace, leaving most of MaxTicketIDLen to the
// system's own id.
const MaxNamespaceLen = 24

var (
	// The unreserved characters of RFC 3986, which systems' own ids keep to
	// (PROJ-123, UUIDs, integers), and the ':' a namespace is joined on.
	ticketIDRe  = regexp.MustCompile(`^[A-Za-z0-9._~:-]+$`)
	namespaceRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// CheckTicketID refuses an id that is blank, too long (as itself or as
// PathSafe spells it) or outside the charset. Within it, ids are opaque and
// case-sensitive.
func CheckTicketID(id TicketID) error {
	if len(id) > MaxTicketIDLen || !ticketIDRe.MatchString(string(id)) {
		return fmt.Errorf("%w: ticket id %q: want 1 to %d of letters, digits and \"._~:-\"",
			ErrInvalidID, id, MaxTicketIDLen)
	}
	if n := len(PathSafe(id)); n > MaxPathSafeLen {
		return fmt.Errorf("%w: ticket id %q is %d characters once path-safe, over %d",
			ErrInvalidID, id, n, MaxPathSafeLen)
	}
	return nil
}

// Namespace says which system, and which tenant of it, issued a ticket id.
// The zero Namespace is the default, local mode's, whose ids stand as they
// are, so local tickets keep their look (42, a worktree t42-repo). Any
// other namespace's ids are qualified as "<namespace>:<id>": two systems'
// or tenants' ticket 42 are then different tickets to every map, table,
// directory and branch keyed on them, and what one system left in state
// can't be taken for another's after the config switches.
type Namespace string

// CheckNamespace refuses a namespace that isn't lowercase letters and
// digits in '-'-separated runs, or is longer than MaxNamespaceLen. The
// default namespace is valid.
func CheckNamespace(ns Namespace) error {
	if ns == "" {
		return nil
	}
	if len(ns) > MaxNamespaceLen || !namespaceRe.MatchString(string(ns)) {
		return fmt.Errorf("%w: namespace %q: want lowercase letters and digits, '-' between runs, at most %d",
			ErrInvalidID, ns, MaxNamespaceLen)
	}
	return nil
}

// Qualify is native, an id ns's system issued, as a client keys on it.
func (ns Namespace) Qualify(native TicketID) TicketID {
	if ns == "" {
		return native
	}
	return TicketID(string(ns) + ":" + string(native))
}

// Native is id as ns's system issued it, and false when id is another
// namespace's. A namespace has no ':', so the first one ends it; a
// default-namespace id has none at all.
func (ns Namespace) Native(id TicketID) (TicketID, bool) {
	prefix, rest, qualified := strings.Cut(string(id), ":")
	switch {
	case ns == "":
		return id, !qualified
	case !qualified || Namespace(prefix) != ns || rest == "":
		return "", false
	}
	return TicketID(rest), true
}

// PathSafe is id spelled for a directory name or a git ref component: each
// lowercase letter and digit as it is, every other byte as '_' and two
// lowercase hex digits. Local ids (42) keep their look, and no id can break
// out of the name it is put in.
//
// Uppercase is escaped too because macOS's default filesystem folds case,
// as git's loose refs on it do: PROJ-1 and proj-1 would otherwise share a
// worktree and a branch. '-' is escaped because it separates the ticket
// from the repo in a worktree's directory name.
func PathSafe(id TicketID) string {
	var b strings.Builder
	for i := range len(id) {
		c := id[i]
		if isPlain(c) {
			b.WriteByte(c)
			continue
		}
		_, _ = fmt.Fprintf(&b, "_%02x", c)
	}
	return b.String()
}

// ParsePathSafe is PathSafe backwards. It refuses any spelling PathSafe
// never writes (an escaped letter, uppercase hex), so one ticket has one.
func ParsePathSafe(s string) (TicketID, error) {
	bad := fmt.Errorf("%w: %q isn't a path-safe ticket id", ErrInvalidID, s)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isPlain(c) {
			b.WriteByte(c)
			continue
		}
		if c != '_' || i+2 >= len(s) {
			return "", bad
		}
		hex := s[i+1 : i+3]
		n, err := strconv.ParseUint(hex, 16, 8)
		if err != nil || strings.ToLower(hex) != hex || isPlain(byte(n)) {
			return "", bad
		}
		b.WriteByte(byte(n))
		i += 2
	}
	id := TicketID(b.String())
	if err := CheckTicketID(id); err != nil {
		return "", err
	}
	return id, nil
}

func isPlain(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }
