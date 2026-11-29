package agents

// What an agent whose TUI session outlived a daemon restart is told, when
// the restart caught it mid-work: its slop-bot calls failed meanwhile, and
// a turn that ended then went unseen.
const adoptedNote = "slop-bot restarted while you worked. Any slop-bot command that failed in that time " +
	"(done, ask, status set, ...) didn't reach it: run it again, then carry on."

// sessionGoer is a conversation that says when its session has gone (a TUI
// driver's), ahead of its Exited event: a person quitting the harness they
// joined ends their client, and so the hand-back, just as the session goes.
type sessionGoer interface {
	Gone() <-chan struct{}
}
