package agents

import (
	"errors"
	"log/slog"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// stillWaitingAfter is how long a retry wait goes on before it says once
// that it is still waiting.
const stillWaitingAfter = 10 * time.Second

// retryLog records one run of failed retries: the log says so once when
// the wait starts, once more if it goes on, and only at debug on the retries
// after that. A wait for an agent that is finishing is expected, so it is
// debug-only throughout.
type retryLog struct {
	active    bool
	finishing bool
	warned    bool
	still     bool
	since     time.Time
}

// finishingWait reports whether err is the agent or its session going away,
// which a retry waits out rather than treating as a failure to warn about.
func finishingWait(err error) bool {
	return errors.Is(err, agentfsm.ErrFinishing) ||
		errors.Is(err, agentfsm.ErrStopping) ||
		errors.Is(err, harness.ErrStopping)
}

func (r *retryLog) fail(logger *slog.Logger, now time.Time, what string, id ident.AgentID, err error) {
	finishing := finishingWait(err)
	if !r.active || r.finishing != finishing {
		*r = retryLog{active: true, finishing: finishing, since: now}
	}
	attrs := []any{"agent", id, "err", err}
	switch {
	case finishing:
		logger.Debug("agents: "+what+"; tried again later", attrs...)
	case !r.warned:
		r.warned = true
		logger.Warn("agents: "+what+"; tried again later", attrs...)
	case !r.still && now.Sub(r.since) >= stillWaitingAfter:
		r.still = true
		logger.Warn("agents: "+what+"; still waiting", attrs...)
	default:
		logger.Debug("agents: "+what+"; tried again later", attrs...)
	}
}

func (r *retryLog) done() { *r = retryLog{} }
