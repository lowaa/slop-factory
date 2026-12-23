package githubwatch

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// burst is the least time between two reads of a repo: what is delivered
// meanwhile is read together.
const burst = time.Minute

// announcing are the kinds of webhook event about something a read may tell
// of. A push or a check isn't.
var announcing = []string{"issues", "issue_comment", "pull_request", "pull_request_review", "pull_request_review_comment"}

// hearing is when each watched project is next to be read, going by its
// webhook deliveries. A delivery only says that there is something to read.
type hearing struct {
	webhook bool
	wake    chan struct{}

	mu       sync.Mutex
	projects map[string]*heard
}

type heard struct {
	state.GitHubHeard
	// read is the last read's start, or zero.
	read time.Time
	// caughtUp is set once a read succeeded: the first after a start may
	// find what came while slop-bot was away, which no webhook could bring.
	caughtUp bool
	// unread is set by a delivery until a read; again, from that read until
	// the next, as GitHub's lists can lag behind its deliveries.
	unread, again bool
	// unsaved is set while Delivered isn't in the store.
	unsaved bool
}

func newHearing(webhook bool) *hearing {
	return &hearing{webhook: webhook, wake: make(chan struct{}, 1), projects: map[string]*heard{}}
}

// Delivered tells of a webhook delivery: an event of that kind in project,
// which may be one that isn't watched. It returns at once; the reading is
// Poll's, which Wake asks for.
func (w *Watcher) Delivered(project, kind string) {
	if slices.Contains(announcing, kind) {
		w.hearing.delivered(project, w.o.Clock.Now())
	}
}

// Wake receives when a delivery has given Poll something to do.
func (w *Watcher) Wake() <-chan struct{} { return w.hearing.wake }

// Tick is how often to call Poll besides: often enough that what a burst of
// deliveries put off isn't left long.
func (w *Watcher) Tick() time.Duration {
	if w.o.Webhook {
		return burst
	}
	return Every
}

// Working reports whether the webhook of a project heard of as h can be
// relied on: it delivered, and no poll since found what it hadn't announced.
func Working(h *state.GitHubHeard) bool { return h.Delivered.After(h.Missed) }

// keep forgets every project but those of watches.
func (h *hearing) keep(watches []state.GitHubWatch) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := map[string]*heard{}
	for _, w := range watches {
		if w.Project == "" {
			continue
		}
		key := strings.ToLower(w.Project)
		if kept[key] = h.projects[key]; kept[key] == nil {
			kept[key] = &heard{}
		}
	}
	h.projects = kept
}

func (h *hearing) delivered(project string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	if p == nil {
		return
	}
	p.Delivered, p.unread, p.unsaved = now, true, true
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *hearing) due(project string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	wait := Every
	switch {
	case p.read.IsZero():
		return true
	case p.unread:
		wait = burst
	case h.webhook && !p.again && Working(&p.GitHubHeard):
		wait = Backstop
	}
	return !now.Before(p.read.Add(wait))
}

// begin is a read of project starting. It reports whether a delivery
// announced what the read may find.
func (h *hearing) begin(project string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	announced := p.unread || p.again
	p.again, p.unread = p.unread, false
	return announced
}

// recall takes up what the store has of project, before the first read.
func (h *hearing) recall(project string, stored *state.GitHubHeard) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	if p.caughtUp {
		return
	}
	if !p.unsaved {
		p.Delivered = stored.Delivered
	}
	p.Missed = stored.Missed
}

// failed is the read begun at now failing: what announced it is still to be
// read.
func (h *hearing) failed(project string, announced bool, now time.Time, refused bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	p.again = p.again || announced
	if refused {
		p.read = now
	}
}

// done is the read begun at now having ended. It returns what to store, if
// anything changed, and whether the read found what the webhook had missed.
func (h *hearing) done(project string, announced bool, now time.Time, found bool) (*state.GitHubHeard, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.projects[strings.ToLower(project)]
	// A delivery that came during the read may be of what it found.
	missed := h.webhook && found && p.caughtUp && !announced && !p.unread && Working(&p.GitHubHeard)
	p.read, p.caughtUp = now, true
	if missed {
		p.Missed = now
	}
	if !missed && !p.unsaved {
		return nil, false
	}
	p.unsaved = false
	out := p.GitHubHeard
	return &out, missed
}
