package agents

import (
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// lastingSession is what a runner keeps of a conversation whose session
// outlives the daemon (a TUI's, in tmux; Capabilities.OutlivesDaemon): a
// person may be in it, with or without slop-bot's attach, and the daemon may
// let go of it rather than stop it. The runner asks it, not the
// conversation's kind, so nothing generic knows of TUIs or tmux.
type lastingSession struct {
	harness.Lasting

	mu sync.Mutex
	// joined is a person who attached by joining the session as it ran.
	joined bool
	// adopted is a session taken back as it ran after a daemon restart: a
	// person may be in it.
	adopted bool
	// joinedExit and rejoined settle which came first for a joined session:
	// its exit (the hand-back resumes it) or its hand-back (an exit is then
	// a crash).
	joinedExit, rejoined bool
}

// newLastingSession is conv's, or nil for a conversation whose session ends
// with it.
func newLastingSession(conv harness.Conversation, caps harness.Capabilities) *lastingSession {
	l, ok := conv.(harness.Lasting)
	if !caps.OutlivesDaemon || !ok {
		return nil
	}
	return &lastingSession{Lasting: l}
}

// mayHavePerson reports whether stopping the session could end a person's
// work in it: never parked, then.
func (l *lastingSession) mayHavePerson() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.joined || l.adopted
}

// join is a person joining it for an attach.
func (l *lastingSession) join() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.joined, l.joinedExit, l.rejoined = true, false, false
}

func (l *lastingSession) adopt() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.adopted = true
}

// exitedJoined says whether the session's exit was the person quitting the
// harness they joined (attached says the agent still is): the hand-back
// then resumes the conversation. Not once a hand-back has claimed the
// session (claimRejoin): the exit is then a crash like any other.
func (l *lastingSession) exitedJoined(attached bool) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.joinedExit = attached && l.joined && !l.rejoined
	return l.joinedExit
}

// claimRejoin claims a joined session that is still running for its
// hand-back, against its exit (exitedJoined): there is then nothing to
// resume.
func (l *lastingSession) claimRejoin() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Gone, though the runner hasn't read its exit yet: a person quitting
	// the harness they joined ends their client, and so the hand-back,
	// just as the session goes. Asked in the step that claims it.
	if !l.joined || l.joinedExit || l.gone() {
		return false
	}
	l.rejoined = true
	return true
}

// gone reports whether the session says it has gone (Gone), ahead of its
// exit being read.
func (l *lastingSession) gone() bool {
	g, ok := l.Lasting.(sessionGoer)
	if !ok {
		return false
	}
	select {
	case <-g.Gone():
		return true
	default:
		return false
	}
}
