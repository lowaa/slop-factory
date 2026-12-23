package daemon

import (
	"context"
	"fmt"
	"strconv"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// eventLog is the event log the streams read.
type eventLog interface {
	Retained(ctx context.Context, after, through int64, limit int) ([]state.Event, error)
	ReadAfter(ctx context.Context, after int64, limit int) ([]state.Event, error)
	Follow(ctx context.Context, after int64, limit int) ([]state.Event, error)
	Recent(ctx context.Context, limit int, types ...state.EventType) ([]state.Event, error)
	Latest(ctx context.Context) (int64, error)
}

// eventPage is how many events a stream reads at a time.
const eventPage = 500

// eventTail reads the log after a seq, a batch at a time, to each: what is
// there, or with follow, also what comes, until ctx ends or each fails.
// Every stream of the log (events, watch, a followed transcript) reads it
// this way.
func eventTail(ctx context.Context, log eventLog, after int64, follow bool, each func([]state.Event) error) error {
	if after == 0 {
		last, err := log.Latest(ctx)
		if err != nil {
			return err
		}
		if err := retainedHistory(ctx, log, last, each); err != nil || !follow {
			return err
		}
		after = last
	}
	read := log.ReadAfter
	if follow {
		read = log.Follow
	}
	for {
		evs, err := read(ctx, after, eventPage)
		if err != nil {
			return err
		}
		if len(evs) > 0 {
			after = evs[len(evs)-1].Seq
		}
		if err := each(evs); err != nil {
			return err
		}
		if !follow && len(evs) < eventPage {
			return nil
		}
	}
}

func retainedHistory(ctx context.Context, log eventLog, last int64, each func([]state.Event) error) error {
	for after := int64(0); after < last; {
		page, err := log.Retained(ctx, after, last, eventPage)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		if err := each(page); err != nil {
			return err
		}
		after = page[len(page)-1].Seq
	}
	return nil
}

// parseAfter reads an ?after=: a seq, "now" for the log's latest, or
// nothing for the start.
func parseAfter(ctx context.Context, log eventLog, v string) (int64, error) {
	switch v {
	case "":
		return 0, nil
	case "now":
		return log.Latest(ctx)
	}
	after, err := strconv.ParseInt(v, 10, 64)
	if err != nil || after < 0 {
		return 0, fmt.Errorf("%w: %w: %q", control.ErrBadRequest, errBadAfter, v)
	}
	return after, nil
}

// fromCursor is the seq a stream starts after, checked before the stream
// begins: once it has, an error can only cut it, which the reader takes for
// a lost stream and resumes, from the same pruned cursor, for ever. Refused
// first, it is a 410 (state.ErrCursorPruned) the reader gives up on.
func fromCursor(ctx context.Context, log eventLog, v string) (int64, error) {
	after, err := parseAfter(ctx, log, v)
	if err != nil {
		return 0, err
	}
	if _, err := log.ReadAfter(ctx, after, 1); err != nil {
		return 0, err
	}
	return after, nil
}

// agentVisible are the events an agent sees of other agents': that they
// happened, without their payloads, which carry what the other agent
// asked, was told or said. An agent follows the log for its own inbox
// (`inbox --follow`), and has no need to read another's conversation
// (`watch` and `transcript` are the user's). Anything not listed, an event
// type added later included, it doesn't see at all.
var agentVisible = map[api.EventType]bool{
	api.EventSpawned: true, api.EventResumed: true, api.EventState: true, api.EventFinished: true,
	api.EventReleased: true, api.EventParked: true, api.EventNudged: true,
	api.EventQueued: true, api.EventDelivered: true, api.EventUserTold: true, api.EventAsked: true,
	api.EventAttached: true, api.EventHandedBack: true,
}

// visibleTo is e as by may see it, or nil: the user sees everything, and
// an agent its own events whole.
func visibleTo(by ident.Principal, e *state.Event) *api.Event {
	out := apiEvent(e)
	if by.IsUser() || (e.Agent != "" && e.Agent == by.Agent) {
		return out
	}
	if !agentVisible[out.Type] {
		return nil
	}
	out.Payload = nil
	return out
}
