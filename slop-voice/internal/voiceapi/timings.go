package voiceapi

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/lowaa/go-server-kit/web/rpc"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// maxOwed bounds the reports that may still come: a page can close at any
// time, and what is owed for its turns never does.
const maxOwed = 100

// hearsOfItWithin is how long a call's context gets to hear that its
// connection is gone.
const hearsOfItWithin = 100 * time.Millisecond

var (
	inputs = map[listening.Mode]metrics.Input{
		listening.PushToTalk: metrics.PushToTalk, listening.HandsFree: metrics.HandsFree, listening.Dictation: metrics.Dictation,
	}
	openings = map[pb.OpenReason]metrics.Opening{
		pb.OpenReason_OPEN_REASON_RENEWAL: metrics.Renewal, pb.OpenReason_OPEN_REASON_RECOVERY: metrics.Recovery,
	}
	outcomes = map[pb.TurnOutcome]metrics.Outcome{
		pb.TurnOutcome_TURN_OUTCOME_SPOKEN: metrics.Spoken, pb.TurnOutcome_TURN_OUTCOME_AWAITED_USER: metrics.AwaitedUser,
		pb.TurnOutcome_TURN_OUTCOME_AWAITED_SPEECH: metrics.AwaitedSpeech, pb.TurnOutcome_TURN_OUTCOME_NOT_SPOKEN: metrics.NotSpoken,
	}
	endingErrors = []struct {
		err error
		why metrics.Ending
	}{
		{errStreamLimit, metrics.Limit}, {errTooSlow, metrics.TooSlow}, {rpc.ErrTooLarge, metrics.BadMessage}, {rpc.ErrUnreadable, metrics.BadMessage},
		{errBadMessage, metrics.BadMessage}, {errSilent, metrics.Silent}, {rpc.ErrStopping, metrics.Stopping},
		{rpc.ErrUnauthenticated, metrics.Refused}, {rpc.ErrCanceled, metrics.Lost},
	}
)

// endingOf is err as a stream's ending. goodbye: the client closed it.
func endingOf(err error, goodbye bool) metrics.Ending {
	if err == nil || (goodbye && errors.Is(err, rpc.ErrCanceled)) {
		return metrics.Closed
	}
	for _, e := range endingErrors {
		if errors.Is(err, e.err) {
			return e.why
		}
	}
	return metrics.Broken
}

// saidGoodbye tells a WebSocket that a page closed, even by being closed
// itself, from one whose connection went.
func saidGoodbye(err error) bool { return websocket.CloseStatus(err) != -1 }

// reallyWhy is cause, or what the connection itself says if that is why. A
// message that can't be read or sent may only mean that it is gone:
// go-server-kit doesn't pass on how, and can be ahead of ctx, the call's own.
func reallyWhy(ctx context.Context, cause error) error {
	for _, known := range []error{errTooSlow, rpc.ErrStopping, rpc.ErrUnauthenticated, rpc.ErrTooLarge} {
		if errors.Is(cause, known) {
			return cause
		}
	}
	select {
	case <-ctx.Done():
		if gone := context.Cause(ctx); connect.CodeOf(gone) == connect.CodeCanceled {
			return gone
		}
	case <-time.After(hearsOfItWithin):
	}
	return cause
}

// failed counts err, unless somebody only stopped what was being done.
func (c *conversation) failed(stage string, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, content.ErrDiscarded) {
		return
	}
	var known *provider.Error
	if errors.As(err, &known) {
		stage = string(known.Kind)
	}
	c.metrics.Failed(stage, provider.Reason(reasonOf(err)))
}

// owe lets the pages report on one more turn. It only bounds what a page can
// make up: the server can't tell which of the things said became a prompt, and
// a report has all it says in itself.
func (a *API) owe() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.owed = min(a.owed+1, maxOwed)
}

// settleOne reports whether there was a turn to report on. The stream that
// the turn began on may be long gone, so they are counted over all of them.
func (a *API) settleOne() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owed == 0 {
		return false
	}
	a.owed--
	return true
}

func (c *conversation) turnOver(r *pb.TurnReport) {
	if !c.api.settleOne() {
		c.metrics.Distrust()
		return
	}
	// One that can't be true has been counted as that.
	_ = c.metrics.TurnOver(&metrics.Turn{
		Input: inputs[modes[r.GetInput()]], Outcome: outcomes[r.GetOutcome()],
		ToPrompt: lasted(r.SpeechToPromptMs), AgentWait: lasted(r.AgentWaitMs), ToSpeech: lasted(r.ReplyToAudioMs),
	})
}

func lasted(ms *int32) *time.Duration {
	if ms == nil {
		return nil
	}
	d := time.Duration(*ms) * time.Millisecond
	return &d
}

// audibleAfter takes the page's word for when p was heard, once.
func (ps *playbacks) audibleAfter(m *pb.PlaybackAudible) {
	p := ps.get(m.GetPlaybackId())
	if p == nil {
		return // it was stopped meanwhile
	}
	ps.mu.Lock()
	began, first := p.began, !p.told
	p.told = true
	ps.mu.Unlock()
	if began.IsZero() || !first {
		ps.c.metrics.Distrust()
		return
	}
	ps.c.metrics.Audible(time.Duration(m.GetAfterMs())*time.Millisecond - began.Sub(p.at))
}

// synthesising notes when the synthesiser got its text.
func (ps *playbacks) synthesising(p *playback) time.Time {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p.began = time.Now()
	return p.began
}
