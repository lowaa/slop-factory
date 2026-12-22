package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// settleAfter is when a followed transcript is read once more after the
// last event: a harness may append its file a moment after it reports the
// event, and without a later event nothing would read the tail.
const settleAfter = time.Second

// agentLookup finds the agent a target names.
type agentLookup interface {
	Get(ctx context.Context, id ident.AgentID) (*state.Agent, error)
	LatestForTicket(ctx context.Context, ticket ident.TicketID) (*state.Agent, error)
}

type transcriptReader interface {
	Read(ctx context.Context, a *state.Agent) ([]transcript.Entry, error)
	Follow(a *state.Agent) *store.Follower
}

// observeRoutes are the user's views of what an agent is doing: its
// transcript, and its live conversation events. Agents may not use them:
// transcripts hold whatever the agent saw, secrets included.
type observeRoutes struct {
	agents      agentLookup
	events      eventLog
	transcripts transcriptReader
	clock       clock.Clock
	// elsewhere is why a ticket with no agent here has none, when another
	// host works it.
	elsewhere func(ctx context.Context, ticket ident.TicketID) error
}

func (o *observeRoutes) register(s *control.Server) {
	control.HandleStream(s, api.TranscriptRoute, o.transcript)
	control.HandleStream(s, api.WatchRoute, o.watch)
}

// target is the agent an id names: an agent's own id, else the newest agent
// of the ticket with that id, ended or not.
func (o *observeRoutes) target(ctx context.Context, id string) (*state.Agent, error) {
	if a, err := o.agents.Get(ctx, ident.AgentID(id)); err == nil {
		return a, nil
	}
	if a, err := o.agents.LatestForTicket(ctx, ident.TicketID(id)); err == nil {
		return a, nil
	}
	if err := o.elsewhere(ctx, ident.TicketID(id)); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %q", errNoAgent, id)
}

// from is the event seq to follow from, and the target as it was then: the
// given ?after=, or the log's latest. The seq is taken first: an agent that
// ends after it is read has its ending events after the seq, so a follower
// sees them, where the other order could read a live agent and miss its end.
func (o *observeRoutes) from(r *control.Request) (int64, *state.Agent, error) {
	seq, err := o.events.Latest(r.Context())
	if err != nil {
		return 0, nil, err
	}
	if v := r.URL.Query().Get("after"); v != "" {
		if seq, err = fromCursor(r.Context(), o.events, v); err != nil {
			return 0, nil, err
		}
	}
	a, err := o.target(r.Context(), r.PathValue("target"))
	return seq, a, err
}

// ended reports whether a's conversation can still grow.
func ended(a *state.Agent) bool { return a.EndedAt != nil || a.State.Ends() }

type transcriptQuery struct {
	tail   int
	since  time.Time
	full   bool
	follow bool
	// after resumes a follow: only entries past this position are sent.
	after int
	// before pages backwards: only entries before this position are sent.
	before int
}

func parseTranscriptQuery(r *control.Request) (*transcriptQuery, error) {
	q := r.URL.Query()
	tq := &transcriptQuery{}
	_, tq.full = q["full"]
	_, tq.follow = q["follow"]
	var err error
	for _, n := range []struct {
		name string
		to   *int
	}{{"tail", &tq.tail}, {"after", &tq.after}, {"before", &tq.before}} {
		if v := q.Get(n.name); v != "" {
			if *n.to, err = strconv.Atoi(v); err != nil || *n.to < 0 {
				return nil, fmt.Errorf("%w: %s: %q isn't a count", control.ErrBadRequest, n.name, v)
			}
		}
	}
	if v := q.Get("since"); v != "" {
		if tq.since, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return nil, fmt.Errorf("%w: since: %q isn't an RFC 3339 time", control.ErrBadRequest, v)
		}
	}
	return tq, nil
}

// view numbers entries from the transcript's position first (from 1), and
// applies the query's filters; tail only to a first read, as `tail -f`
// does, and never to a resumed one.
func (tq *transcriptQuery) view(entries []transcript.Entry, first int, initial bool) []api.TranscriptEntry {
	out := make([]api.TranscriptEntry, 0, len(entries))
	for i, e := range entries {
		if pos := first + i; pos > tq.after && (tq.before == 0 || pos < tq.before) {
			out = append(out, api.TranscriptEntry{Pos: pos, Entry: e})
		}
	}
	if !tq.since.IsZero() {
		// Entries with no time are kept, so a harness that doesn't stamp
		// some never loses them.
		out = slices.DeleteFunc(out, func(e api.TranscriptEntry) bool { return !e.At.IsZero() && e.At.Before(tq.since) })
	}
	if initial && tq.after == 0 && tq.tail > 0 && tq.tail < len(out) {
		out = out[len(out)-tq.tail:]
	}
	if !tq.full {
		for i := range out {
			out[i].Entry = transcript.Truncate([]transcript.Entry{out[i].Entry}, transcript.DefaultTruncate)[0]
		}
	}
	return out
}

// transcript streams an agent's normalised transcript. With ?follow it keeps
// streaming as it grows, re-reading on the agent's conversation events
// rather than polling, until the agent ends.
func (o *observeRoutes) transcript(r *control.Request, _ *api.None, out *control.Stream[api.TranscriptEntry]) error {
	ctx := r.Context()
	tq, err := parseTranscriptQuery(r)
	if err != nil {
		return err
	}
	seq, a, err := o.from(r)
	if err != nil {
		return err
	}
	follow := tq.follow && !ended(a)
	read := func() ([]transcript.Entry, error) { return o.transcripts.Read(ctx, a) }
	var tail *store.Follower
	if follow {
		// The first read is the follow's own, so the next starts where it ends.
		tail = o.transcripts.Follow(a)
		read = func() ([]transcript.Entry, error) { return tail.Next(ctx) }
	}
	entries, err := read()
	// A live agent may not have written anything yet.
	if errors.Is(err, transcript.ErrNotFound) && !ended(a) {
		entries, err = nil, nil
	}
	if err != nil {
		return err
	}
	if err := emit(out, tq.view(entries, 1, true)); err != nil || !follow {
		return err
	}
	f := &follower{o: o, agent: a, seq: seq, tail: tail, sent: len(entries), q: tq, out: out}
	return f.run(ctx)
}

// entrySink is where a transcript's entries go: the route's stream.
type entrySink interface {
	Send(e *api.TranscriptEntry) error
	Flush()
}

func emit(s entrySink, entries []api.TranscriptEntry) error {
	for i := range entries {
		if err := s.Send(&entries[i]); err != nil {
			return err
		}
	}
	s.Flush()
	return nil
}

// follower tails one agent's transcript for a follow request.
type follower struct {
	o     *observeRoutes
	agent *state.Agent
	seq   int64
	// tail reads what the transcript gains, as it gains it.
	tail *store.Follower
	// sent counts the transcript's entries already read.
	sent int
	q    *transcriptQuery
	out  entrySink
}

// run re-reads the transcript as the agent's events come, until it ends:
// the end is the stream's.
func (f *follower) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	evs := make(chan []state.Event)
	tail := make(chan error, 1)
	go func() {
		defer close(evs)
		tail <- eventTail(ctx, f.o.events, f.seq, true, func(batch []state.Event) error {
			select {
			case evs <- batch:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	var settle <-chan time.Time
	for {
		select {
		case batch, ok := <-evs:
			if !ok {
				return <-tail
			}
			changed, done := f.relevant(batch)
			if done {
				return f.reread(ctx)
			}
			if !changed {
				continue
			}
			settle = f.o.clock.After(settleAfter)
		case <-settle:
			settle = nil
		}
		if err := f.reread(ctx); err != nil {
			return err
		}
	}
}

// relevant reports whether batch may have grown the transcript, and
// whether the agent has ended.
func (f *follower) relevant(batch []state.Event) (changed, done bool) {
	for i := range batch {
		e := &batch[i]
		if e.Agent != f.agent.ID {
			continue
		}
		if endsAgent(e) {
			return true, true
		}
		changed = changed || api.EventType(e.Type).IsHarness()
	}
	return changed, false
}

// reread streams what the transcript has gained since the last read.
func (f *follower) reread(ctx context.Context) error {
	fresh, err := f.tail.Next(ctx)
	if errors.Is(err, transcript.ErrNotFound) {
		return nil
	}
	if err != nil || len(fresh) == 0 {
		return err
	}
	first := f.sent + 1
	f.sent += len(fresh)
	return emit(f.out, f.q.view(fresh, first, false))
}

// watch streams every event about an agent and its ticket, live, from now (or from
// ?after=, to resume), until it ends. The first line says whom it watches.
func (o *observeRoutes) watch(r *control.Request, _ *api.None, out *control.Stream[api.Event]) error {
	seq, a, err := o.from(r)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(api.WatchTarget{State: string(a.State), Ended: ended(a)})
	if err := out.Send(&api.Event{Seq: seq, At: o.clock.Now(), Type: api.EventWatchStarted, Agent: string(a.ID), Ticket: string(a.Ticket), Payload: payload}); err != nil {
		return err
	}
	out.Flush()
	// A watch resumed after the agent ended still gets the end it missed:
	// what the log has past its seq.
	resumed := r.URL.Query().Get("after") != ""
	if ended(a) && !resumed {
		return nil
	}
	errEnded := errors.New("ended")
	err = eventTail(r.Context(), o.events, seq, !ended(a), func(evs []state.Event) error {
		defer out.Flush()
		for i := range evs {
			e := &evs[i]
			if !aboutAgent(a, e) {
				continue
			}
			if err := out.Send(apiEvent(e)); err != nil {
				return err
			}
			if endsAgent(e) {
				return errEnded
			}
		}
		return nil
	})
	if errors.Is(err, errEnded) {
		return nil
	}
	return err
}

// aboutAgent reports whether e is the watched agent's, or its ticket's with
// no agent: a held or misconfigured ticket, a failed sync. Those are what
// explain an agent that isn't there or isn't moving, so a watch shows them
// all, whatever their type: one added later is shown without being listed.
func aboutAgent(a *state.Agent, e *state.Event) bool {
	return e.Agent == a.ID || (e.Agent == "" && e.Ticket == a.Ticket)
}

// endsAgent reports whether e is its agent ending. A release slop-bot
// makes from the record (releaseRecord) logs agent.released, with no
// agent.state.
func endsAgent(e *state.Event) bool {
	switch api.EventType(e.Type) {
	case api.EventFinished, api.EventReleased:
		return true
	case api.EventState:
		var p api.StatePayload
		return json.Unmarshal(e.Payload, &p) == nil && state.AgentState(p.To).Ends()
	}
	return false
}
