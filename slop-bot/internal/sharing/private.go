package sharing

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// seenFor is how long GitHub's word that a repo is public or private is
// gone by.
const seenFor = 10 * time.Minute

// visibility is which projects anyone may read.
type visibility struct {
	s *Service

	mu   sync.Mutex
	seen map[string]seen
}

type seen struct {
	public bool
	at     time.Time
}

type repository struct {
	Private  bool `json:"private"`
	Issues   bool `json:"has_issues"`
	Archived bool `json:"archived"`
}

// public asks GitHub. One this login can't see isn't public.
func (v *visibility) public(ctx context.Context, project string) (bool, error) {
	now := v.s.o.Clock.Now()
	v.mu.Lock()
	known, ok := v.seen[project]
	v.mu.Unlock()
	if ok && now.Sub(known.at) < seenFor {
		return known.public, nil
	}
	var r repository
	err := v.s.o.GitHub.Call(ctx, "GET", "repos/"+project, nil, &r)
	if err != nil && !errors.Is(err, githubapi.ErrNotFound) {
		return false, err
	}
	public := err == nil && !r.Private
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seen[project] = seen{public: public, at: now}
	return public, nil
}

// names are what a text for one project may say, and may not.
type names struct {
	// known are the names of public projects.
	known []string
	// private says what each private name is.
	private map[string]string
}

func (n *names) keep(name, what string) {
	if name = strings.ToLower(strings.TrimSpace(name)); name != "" && name != "localhost" {
		n.private[name] = what
	}
}

// names sorts the configured repos, for a text to be read in project. A repo
// is taken for private unless GitHub says that it is public, and not knowing
// is an error: publishing can't be undone.
func (s *Service) names(ctx context.Context, project string, t *tickets.Ticket) (*names, error) {
	cfg := s.o.Config.Current()
	n := &names{known: spellings("", project), private: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed error
	slots := make(chan struct{}, 4)
	for i := range cfg.Repos {
		r := &cfg.Repos[i]
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			public, all, err := s.repoNames(ctx, r, project)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = errors.Join(failed, fmt.Errorf("asking whether %s is public: %w", r.Name, err))
			}
			for _, name := range all {
				if public {
					n.known = append(n.known, name)
				} else {
					n.keep(name, "the private repo "+r.Name)
				}
			}
		})
	}
	wg.Wait()
	if failed != nil {
		return nil, failed
	}
	s.machineNames(n, cfg, t)
	return n, nil
}

func (s *Service) repoNames(ctx context.Context, r *config.Repo, target string) (public bool, all []string, err error) {
	project, err := s.o.Projects.Of(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return false, nil, ctx.Err()
		}
		// Not on GitHub.com: nothing says that it is public.
		return false, []string{r.Name}, nil
	}
	if project == target {
		return true, spellings(r.Name, project), nil
	}
	public, err = s.visible.public(ctx, project)
	return public, spellings(r.Name, project), err
}

// spellings are a project's names, and the one the config gives it.
func spellings(name, project string) []string {
	out := []string{project, path.Base(project)}
	if name != "" {
		out = append(out, name)
	}
	return out
}

// machineNames adds what would tell a reader about this machine, and any
// other that the ticket or the config names.
func (s *Service) machineNames(n *names, cfg *config.Config, t *tickets.Ticket) {
	const machine = "a machine's name"
	if host, err := os.Hostname(); err == nil {
		n.keep(host, machine)
		short, _, _ := strings.Cut(host, ".")
		n.keep(short, machine)
	}
	n.keep(cfg.Host.EffectiveName(), machine)
	n.keep(t.ClaimedHost, machine)
	n.keep(string(s.o.Machine), "this machine's id")
	n.keep(s.o.Home, "this machine's home directory")
	for _, need := range t.Needs {
		if host, ok := strings.CutPrefix(need, tickets.HostPrefix); ok {
			n.keep(host, machine)
		}
	}
	private := []string{cfg.Ticketing.URL, cfg.Web.ExternalOrigin}
	for console, voice := range cfg.Web.Voice {
		private = append(private, console, voice)
	}
	for _, raw := range private {
		if u, err := url.Parse(raw); err == nil {
			n.keep(u.Hostname(), "a private address")
		}
	}
}

// shapes are what is private whatever the config says.
var shapes = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`/(?:home|Users)/[A-Za-z0-9._-]+`), "a home directory"},
	{regexp.MustCompile(`\b(?:10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2}|100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])(?:\.\d{1,3}){2})\b`), "a private address"},
	{regexp.MustCompile(`(?i)\b[a-z0-9-]+\.ts\.net\b`), "a private address"},
	// fc00::/7, Tailscale's among them, and fe80::/10. Loopback says nothing.
	{regexp.MustCompile(`(?i)(?:^|[^0-9a-z:])(?:f[cd][0-9a-f]{2}|fe[89ab][0-9a-f]):[0-9a-f]*:[0-9a-f:]*`), "a private address"},
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|sk-|xox[baprs]-|AKIA|slt_)[A-Za-z0-9_-]{8,}`), "a key"},
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), "a key"},
	{regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`), "an address with a password"},
}

// PrivateError is a text that isn't to be published. It names what was found,
// for the user alone.
type PrivateError struct{ Found []string }

func (e *PrivateError) Error() string {
	return "the text can't be published, as it names " + strings.Join(e.Found, ", ") + ": reword the ticket, then share it"
}

// Is makes every PrivateError ErrPrivate.
func (e *PrivateError) Is(target error) bool { return target == ErrPrivate }

// check refuses texts that say something private.
func (n *names) check(texts ...string) error {
	text := strings.Join(texts, "\n")
	var found []string
	for _, shape := range shapes {
		if m := shape.re.FindString(text); m != "" {
			// A key is shown by its first characters only.
			if shape.what == "a key" || strings.HasSuffix(shape.what, "password") {
				m = m[:min(len(m), 8)] + "…"
			}
			found = append(found, fmt.Sprintf("%s (%q)", shape.what, m))
		}
	}
	found = append(found, n.said(strings.ToLower(text))...)
	if len(found) == 0 {
		return nil
	}
	return &PrivateError{Found: found}
}

// said is the private names in low, a lowercase text. Every name is looked
// for longest first and then blanked, so a public "slop-factory" doesn't say
// a private "slop", nor a public "app" hide a private "my-app". A name that
// is both is public.
func (n *names) said(low string) []string {
	type name struct{ text, what string }
	all := make([]name, 0, len(n.known)+len(n.private))
	for _, k := range n.known {
		all = append(all, name{text: strings.ToLower(k)})
	}
	for _, k := range slices.Sorted(maps.Keys(n.private)) {
		all = append(all, name{text: k, what: n.private[k]})
	}
	slices.SortStableFunc(all, func(a, b name) int { return cmp.Compare(len(b.text), len(a.text)) })
	var found []string
	for _, k := range all {
		re := word(k.text)
		if !re.MatchString(low) {
			continue
		}
		if k.what != "" {
			found = append(found, fmt.Sprintf("%s (%q)", k.what, k.text))
		}
		// Two that share the character between them take two passes.
		low = re.ReplaceAllString(re.ReplaceAllString(low, "$1 $2"), "$1 $2")
	}
	return found
}

// word matches name where it isn't part of a longer word. A hyphen ends a
// word: "secret-ui" gives the repo "secret" away.
func word(name string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^a-z0-9])` + regexp.QuoteMeta(name) + `($|[^a-z0-9])`)
}
