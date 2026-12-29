package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/attention"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// agentVerbs is what the agent routes use of the agent manager.
type agentVerbs interface {
	Tell(ctx context.Context, from ident.Principal, to, text string, interrupt bool) (*state.Message, error)
	TellAll(ctx context.Context, from ident.Principal, text string) (int, error)
	IsMergeGoAhead(ctx context.Context, to, text string) bool
	AuthoriseMerge(ctx context.Context, p ident.Principal, to string) ([]string, error)
	Ask(ctx context.Context, p ident.Principal, question string, options []string, recommend string) (*state.Ask, error)
	Discuss(ctx context.Context, p ident.Principal, decision string, options []string, recommend string) error
	ResolveDiscussion(ctx context.Context, p ident.Principal, ticket ident.TicketID, resolution string) error
	AnswerPermission(ctx context.Context, p ident.Principal, askID int64, allow bool, reason string) error
	ReadyToMerge(ctx context.Context, p ident.Principal, pr string) error
	Done(ctx context.Context, p ident.Principal, summary string) error
	SetNote(ctx context.Context, p ident.Principal, note string) error
	Review(ctx context.Context, p ident.Principal, action, pr, note string) error
	Wait(ctx context.Context, p ident.Principal, note string) error
}

// inboxStore is the messages the inbox routes read and mark.
type inboxStore interface {
	Unread(ctx context.Context, to state.Party) ([]state.Message, error)
	AgentInbox(ctx context.Context, agent ident.AgentID) ([]state.Message, error)
	MarkRead(ctx context.Context, to state.Party, ids []int64) (int64, error)
	Log(ctx context.Context, q *state.LogQuery) ([]state.Message, error)
}

type askStore interface {
	OpenAsks(ctx context.Context) ([]*state.Ask, error)
}

type discussionReader interface {
	Discussions(ctx context.Context) ([]*tickets.Ticket, error)
}

type autonomySetting interface {
	Autonomous(ctx context.Context) bool
	set(ctx context.Context, on bool) error
}

type preTooler interface {
	preTool(r *control.Request, in *api.PreTool) (*api.PreToolVerdict, error)
}

// agentRoutes is the agents' verbs, messaging, status and the event log.
type agentAssetStore interface {
	Get(ctx context.Context, id ident.AgentID) (*state.Agent, error)
}

type agentRoutes struct {
	agents   agentVerbs
	history  agentAssetStore
	inbox    inboxStore
	asks     askStore
	tickets  discussionReader
	views    *views
	events   eventLog
	autonomy autonomySetting
	guard    preTooler
	status   *statusReader
}

func (ar *agentRoutes) register(s *control.Server) {
	control.Handle(s, api.TellRoute, ar.tell)
	control.Handle(s, api.InboxRoute, ar.readInbox)
	control.Handle(s, api.InboxAckRoute, ar.ackInbox)
	control.Handle(s, api.InboxLogRoute, ar.inboxLog)
	control.Handle(s, api.AskRoute, ar.ask)
	control.Handle(s, api.AsksRoute, ar.openAsks)
	control.Handle(s, api.PermitRoute, ar.permit)
	control.Handle(s, api.DiscussRoute, ar.discuss)
	control.Handle(s, api.DiscussionsRoute, ar.discussions)
	control.Handle(s, api.ResolveRoute, ar.resolve)
	control.Handle(s, api.ReadyToMergeRoute, ar.readyToMerge)
	control.Handle(s, api.PreToolRoute, ar.guard.preTool)
	control.Handle(s, api.DoneRoute, ar.done)
	control.Handle(s, api.ReviewRoute, ar.review)
	control.Handle(s, api.WaitRoute, ar.wait)
	control.Handle(s, api.NoteRoute, ar.note)
	control.Handle(s, api.StatusRoute, func(r *control.Request, _ *api.None) (*api.Status, error) { return ar.status.read(r.Context(), r.By) })
	control.HandleStream(s, api.EventsRoute, ar.streamEvents)
	control.Handle(s, api.ActivityRoute, ar.listActivity)
	control.Handle(s, api.AutonomyRoute, ar.getAutonomy)
	control.Handle(s, api.SetAutonomyRoute, ar.setAutonomy)
}

var ok = &api.OK{OK: true}

func (ar *agentRoutes) tell(r *control.Request, in *api.Tell) (*api.Told, error) {
	if in.All && in.Interrupt {
		return nil, fmt.Errorf("%w: --interrupt can't be combined with --all: a broadcast never interrupts", control.ErrBadRequest)
	}
	if in.Merge || (r.By.IsUser() && !in.All && ar.agents.IsMergeGoAhead(r.Context(), in.To, in.Text)) {
		text, err := ar.authoriseMerge(r, in)
		if err != nil {
			return nil, err
		}
		in.Text = text
	}
	if in.All {
		n, err := ar.agents.TellAll(r.Context(), r.By, in.Text)
		if err != nil {
			return nil, err
		}
		return &api.Told{Recipients: n}, nil
	}
	if _, err := ar.agents.Tell(r.Context(), r.By, in.To, in.Text, in.Interrupt); err != nil {
		return nil, err
	}
	return &api.Told{Recipients: 1}, nil
}

// authoriseMerge is tell's --merge: the user's go-ahead, recorded before
// the message is delivered, so the agent that reads it can merge at once.
// It returns the text to deliver: the go-ahead, then the user's own words,
// so the agent can't miss that it is authorised.
func (ar *agentRoutes) authoriseMerge(r *control.Request, in *api.Tell) (string, error) {
	if in.All {
		return "", fmt.Errorf("%w: a merge is authorised for one agent's ticket, not --all", control.ErrBadRequest)
	}
	prs, err := ar.agents.AuthoriseMerge(r.Context(), r.By, in.To)
	if err != nil {
		return "", err
	}
	if in.Text == "" || agents.SaysMerge(in.Text) {
		return agents.MergeGoAhead(prs), nil
	}
	return agents.MergeGoAhead(prs) + "\n\n" + in.Text, nil
}

// readInbox is the caller's unread messages, left unread until the reader
// acknowledges them (ackInbox): an answer lost on the way is read again,
// not lost. An agent's are those not yet pushed to it, and those a pointer
// sent it here for: replaying what was pushed into its conversation would
// repeat old instructions.
func (ar *agentRoutes) readInbox(r *control.Request, _ *api.None) (*[]api.Message, error) {
	var msgs []state.Message
	var err error
	if r.By.IsUser() {
		msgs, err = ar.inbox.Unread(r.Context(), state.UserParty)
	} else {
		msgs, err = ar.inbox.AgentInbox(r.Context(), r.By.Agent)
	}
	if err != nil {
		return nil, err
	}
	out := apiMessages(msgs)
	ar.addMessageTickets(r.Context(), msgs, out)
	return &out, nil
}

// ackInbox marks messages the reader has shown read. Ids that aren't the
// caller's are skipped.
func (ar *agentRoutes) ackInbox(r *control.Request, in *api.InboxAck) (*api.InboxAcked, error) {
	n, err := ar.inbox.MarkRead(r.Context(), state.PartyOf(r.By), in.IDs)
	if err != nil {
		return nil, err
	}
	return &api.InboxAcked{Read: n}, nil
}

// inboxLog is the message history, of one agent with ?target.
func (ar *agentRoutes) inboxLog(r *control.Request, _ *api.None) (*[]api.Message, error) {
	q := &state.LogQuery{}
	if t := r.URL.Query().Get("target"); t != "" {
		q.Party = state.Party(t)
	}
	log, err := ar.inbox.Log(r.Context(), q)
	if err != nil {
		return nil, err
	}
	out := apiMessages(log)
	ar.addMessageTickets(r.Context(), log, out)
	return &out, nil
}

// addMessageTickets resolves each message's agent peer to its ticket so a
// reply to a finished session can fall back to a ticket comment.
func (ar *agentRoutes) addMessageTickets(ctx context.Context, msgs []state.Message, out []api.Message) {
	if ar.history == nil {
		return
	}
	type link struct {
		ticket     string
		answerable bool
	}
	byAgent := map[ident.AgentID]link{}
	lookup := func(id ident.AgentID) link {
		if id == "" {
			return link{}
		}
		if cached, ok := byAgent[id]; ok {
			return cached
		}
		found := link{}
		if a, err := ar.history.Get(ctx, id); err == nil && a != nil {
			found = link{ticket: string(a.Ticket), answerable: a.EndedAt == nil}
		}
		byAgent[id] = found
		return found
	}
	for i, m := range msgs {
		if i >= len(out) {
			break
		}
		peer := ""
		if m.From != state.UserParty {
			peer = string(m.From)
		} else if m.To != state.UserParty {
			peer = string(m.To)
		}
		if peer == "" {
			continue
		}
		found := lookup(ident.AgentID(peer))
		out[i].Ticket = found.ticket
		out[i].Answerable = found.answerable
	}
}

func (ar *agentRoutes) ask(r *control.Request, in *api.NewAsk) (*api.Ask, error) {
	a, err := ar.agents.Ask(r.Context(), r.By, in.Question, in.Options, in.Recommend)
	if err != nil {
		return nil, err
	}
	return apiAsk(a), nil
}

func (ar *agentRoutes) openAsks(r *control.Request, _ *api.None) (*[]api.Ask, error) {
	open, err := ar.asks.OpenAsks(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]api.Ask, 0, len(open))
	for _, a := range open {
		out = append(out, *apiAsk(a))
	}
	return &out, nil
}

func (ar *agentRoutes) discuss(r *control.Request, in *api.Discuss) (*api.OK, error) {
	return ok, ar.agents.Discuss(r.Context(), r.By, in.Decision, in.Options, in.Recommend)
}

func (ar *agentRoutes) discussions(r *control.Request, _ *api.None) (*[]api.Discussion, error) {
	ts, err := ar.tickets.Discussions(r.Context())
	if err != nil {
		return nil, err
	}
	out := make([]api.Discussion, 0, len(ts))
	for _, t := range ts {
		out = append(out, api.Discussion{Ticket: *ar.views.ticket(t), Decision: agents.DiscussionDecision(t.Comments)})
	}
	return &out, nil
}

func (ar *agentRoutes) permit(r *control.Request, in *api.Permit) (*api.OK, error) {
	id, err := strconv.ParseInt(r.PathValue("ask"), 10, 64)
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("%w: %q isn't an ask id", errBadAskID, r.PathValue("ask"))
	}
	return ok, ar.agents.AnswerPermission(r.Context(), r.By, id, in.Allow, in.Reason)
}

func (ar *agentRoutes) resolve(r *control.Request, in *api.Resolve) (*api.OK, error) {
	return ok, ar.agents.ResolveDiscussion(r.Context(), r.By, ident.TicketID(r.PathValue("ticket")), in.Resolution)
}

func (ar *agentRoutes) readyToMerge(r *control.Request, in *api.ReadyToMerge) (*api.OK, error) {
	return ok, ar.agents.ReadyToMerge(r.Context(), r.By, in.PR)
}

func (ar *agentRoutes) wait(r *control.Request, in *api.Note) (*api.OK, error) {
	if err := ar.agents.Wait(r.Context(), r.By, in.Note); err != nil {
		return nil, err
	}
	return ok, nil
}

func (ar *agentRoutes) review(r *control.Request, in *api.ReviewCommand) (*api.OK, error) {
	if err := ar.agents.Review(r.Context(), r.By, in.Action, in.PR, in.Note); err != nil {
		return nil, err
	}
	return ok, nil
}

func (ar *agentRoutes) done(r *control.Request, in *api.Done) (*api.OK, error) {
	return ok, ar.agents.Done(r.Context(), r.By, in.Summary)
}

func (ar *agentRoutes) note(r *control.Request, in *api.Note) (*api.OK, error) {
	return ok, ar.agents.SetNote(r.Context(), r.By, in.Note)
}

// streamEvents streams the event log from ?after=<seq> (or "now"); with
// ?follow it keeps the stream open for new events. An agent sees others'
// events redacted (visibleTo).
func (ar *agentRoutes) streamEvents(r *control.Request, _ *api.None, out *control.Stream[api.Event]) error {
	after, err := fromCursor(r.Context(), ar.events, r.URL.Query().Get("after"))
	if err != nil {
		return err
	}
	_, follow := r.URL.Query()["follow"]
	// Send the headers now: a follower that has this response knows its
	// starting point is fixed, even if no event comes for a while.
	out.Flush()
	return eventTail(r.Context(), ar.events, after, follow, func(evs []state.Event) error {
		for i := range evs {
			if e := visibleTo(r.By, &evs[i]); e != nil {
				if err := out.Send(e); err != nil {
					return err
				}
			}
		}
		out.Flush()
		return nil
	})
}

// activityTypes are the events that say how work is going, which are what the
// activity list holds.
var activityTypes = eventTypes(
	api.EventSpawned, api.EventResumed, api.EventState, api.EventNudged, api.EventAsked,
	api.EventFinished, api.EventReleased, api.EventSpawnFailed, api.EventMisconfigure, api.EventHeld,
	api.EventUnassigned, api.EventReassigned, api.EventMoved, api.EventMovedOffHost, api.EventStaysOnHost, api.EventParked,
	api.EventParkRefused, api.EventMergeAuthorised,
	api.EventMergeRefused, api.EventAttached, api.EventHandedBack, api.EventTicketCreated, api.EventTicketUpdated,
	api.EventTicketAssigned, api.EventTicketCommented, api.EventTicketBlockersChanged, api.EventTicketUnblocked,
)

func eventTypes(types ...api.EventType) []state.EventType {
	out := make([]state.EventType, len(types))
	for i, t := range types {
		out[i] = state.EventType(t)
	}
	return out
}

const (
	defaultActivity = 150
	maxActivity     = 500
)

func (ar *agentRoutes) listActivity(r *control.Request, _ *api.None) (*[]api.Event, error) {
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		var err error
		if limit, err = strconv.Atoi(v); err != nil || limit < 0 {
			return nil, fmt.Errorf("%w: limit: %q isn't a count", control.ErrBadRequest, v)
		}
	}
	evs, err := ar.events.Recent(r.Context(), min(cmp.Or(limit, defaultActivity), maxActivity), activityTypes...)
	if err != nil {
		return nil, err
	}
	out := make([]api.Event, 0, len(evs))
	for i := range slices.Backward(evs) {
		out = append(out, *apiEvent(&evs[i]))
	}
	return &out, nil
}

func (ar *agentRoutes) getAutonomy(r *control.Request, _ *api.None) (*api.Autonomy, error) {
	return &api.Autonomy{Enabled: ar.autonomy.Autonomous(r.Context())}, nil
}

func (ar *agentRoutes) setAutonomy(r *control.Request, in *api.Autonomy) (*api.Autonomy, error) {
	if err := ar.autonomy.set(r.Context(), in.Enabled); err != nil {
		return nil, err
	}
	return in, nil
}

// statusReader composes GetStatus: every live agent with its ticket,
// the slots, the plan limits and the autonomy budget; and, for the user
// alone, what needs them.
type statusReader struct {
	// user is slop-bot's user: an agent of a ticket assigned to anyone else
	// is stopped.
	user     tickets.UserID
	triggers interface{ Progress() []api.TriggerProgress }
	agents   interface {
		ListLive(ctx context.Context) ([]*state.Agent, error)
	}
	live interface {
		Limits() []agents.HarnessLimit
		PoolUsage() []agents.PoolUsage
		OutlivesRestart(harness string) bool
		Leaving(ticket ident.TicketID) bool
		hostReader
	}
	tickets interface {
		List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error)
		Outstanding(ctx context.Context) (int, error)
		Unstartable(ctx context.Context) ([]ticketsvc.Unstartable, error)
		OutgrewHost(t *tickets.Ticket) string
	}
	// activity is what each agent last did; nil leaves it out.
	activity interface {
		Activity(ctx context.Context, agents []ident.AgentID) (map[ident.AgentID]state.Activity, error)
	}
	// reviews are the agents' tickets' stored reviews; nil leaves them out.
	reviews reviewStore
	// debt counts the debt log's open items; nil leaves them out.
	debt interface {
		OpenCounts(ctx context.Context) (map[string]int, error)
	}
	autonomy autonomySetting
	// feed is the tickets' feed: whether they can be read.
	feed interface{ Health() tickets.FeedHealth }
	now  func() time.Time
	cfg  *config.Config
	// settings are the effective settings, runtime overrides among them,
	// and the default harness in force.
	settings interface {
		Effective() []config.Setting
		Default() *liveconfig.Default
	}
	// workflow is whether the team workflow is on.
	workflow func() bool
	// attention is what needs the user; nil leaves it out.
	attention *attention.Collector
}

// read is the status as by may see it: what needs the user is theirs
// (their questions and their unread messages), so an agent's has none.
func (s *statusReader) read(ctx context.Context, by ident.Principal) (*api.Status, error) {
	live, err := s.agents.ListLive(ctx)
	if err != nil {
		return nil, err
	}
	out := &api.Status{Revision: version.Revision(), Agents: []api.AgentStatus{}, Autonomy: s.autonomy.Autonomous(ctx), Budget: s.cfg.AutonomyBudget(), Workflow: s.workflow(),
		Limits: []api.HarnessLimit{}, Settings: apiSettings(s.settings.Effective()), DefaultHarness: apiDefault(s.settings.Default())}
	host, err := s.live.Host(ctx)
	if err != nil {
		return nil, err
	}
	out.Host = outOfService(host)
	draining := drainOf(host)
	if s.triggers != nil {
		out.Triggers = s.triggers.Progress()
	}
	for _, l := range s.live.Limits() {
		out.Limits = append(out.Limits, apiLimit(&l))
	}
	if err := s.readTickets(ctx, out); err != nil {
		return nil, err
	}
	for _, u := range s.live.PoolUsage() {
		out.Pools = append(out.Pools, apiPool(&u))
	}
	// What the agents last did is extra, as their tickets are: a status
	// without it still shows every agent.
	acts := s.activities(ctx, live)
	byID := s.ticketsOf(ctx, live)
	reviews := s.reviewsOf(ctx, live)
	for _, a := range live {
		var act *state.Activity
		if v, ok := acts[a.ID]; ok {
			act = &v
		}
		st := apiAgentStatus(a, byID[a.Ticket], act, reviews[a.Ticket])
		s.markNotAssigned(&st, byID[a.Ticket])
		st.Drain, st.LeavingHost = draining[a.ID], s.live.Leaving(a.Ticket)
		if t := byID[a.Ticket]; t != nil {
			st.OutgrewHost = s.tickets.OutgrewHost(t)
		}
		st.OutlivesRestart = s.live.OutlivesRestart(a.Harness)
		out.Agents = append(out.Agents, st)
	}
	if out.Debt, err = s.debtCounts(ctx); err != nil {
		return nil, err
	}
	if by.IsUser() && s.attention != nil {
		if out.Attention, err = s.attention.Collect(ctx); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// markNotAssigned says so of st, an agent whose ticket t isn't slop-bot's
// user's: it is stopped until it is again.
func (s *statusReader) markNotAssigned(st *api.AgentStatus, t *tickets.Ticket) {
	if t != nil && s.user != "" && t.AssigneeID != s.user {
		st.NotAssigned, st.Assignee = true, string(t.AssigneeID)
	}
}

// readTickets adds what the tickets say, or that they can't be read.
func (s *statusReader) readTickets(ctx context.Context, out *api.Status) error {
	out.TicketFeed = feedProblem(s.feed.Health())
	var err error
	if out.Outstanding, err = s.tickets.Outstanding(ctx); err != nil && !s.away(out, err) {
		return err
	}
	waiting, err := s.tickets.Unstartable(ctx)
	if err != nil && !s.away(out, err) {
		return err
	}
	for _, u := range waiting {
		out.Unstartable = append(out.Unstartable, api.UnstartableTicket{ID: string(u.Ticket.ID), Title: u.Ticket.Title, Why: u.Why})
	}
	return nil
}

// away reports whether err is the tickets being out of reach, and has out
// say so: a status without them still shows every agent, which go on working.
func (s *statusReader) away(out *api.Status, err error) bool {
	if !errors.Is(err, tickets.ErrUnreachable) {
		return false
	}
	if out.TicketFeed == nil { // the feed hasn't found out yet
		out.TicketFeed = &api.FeedProblem{Error: err.Error(), Since: s.now()}
	}
	return true
}

func (s *statusReader) debtCounts(ctx context.Context) (map[string]int, error) {
	if s.debt == nil {
		return nil, nil
	}
	return s.debt.OpenCounts(ctx)
}

func (s *statusReader) activities(ctx context.Context, live []*state.Agent) map[ident.AgentID]state.Activity {
	if s.activity == nil {
		return nil
	}
	ids := make([]ident.AgentID, len(live))
	for i, a := range live {
		ids[i] = a.ID
	}
	acts, err := s.activity.Activity(ctx, ids)
	if err != nil {
		return nil
	}
	return acts
}

// reviewsOf is the live agents' tickets' stored reviews: extra, as their
// tickets are, so a failed read leaves them out. It never asks a forge.
func (s *statusReader) reviewsOf(ctx context.Context, live []*state.Agent) map[ident.TicketID][]state.Review {
	if s.reviews == nil || len(live) == 0 {
		return nil
	}
	ids := make([]ident.TicketID, len(live))
	for i, a := range live {
		ids[i] = a.Ticket
	}
	out, err := s.reviews.ForTickets(ctx, ids)
	if err != nil {
		return nil
	}
	return out
}

// ticketsOf reads the live agents' tickets in one List. An agent is still
// worth showing without its ticket, only its title and status missing, so a
// failed read or a ticket that isn't there leaves it out of the result.
func (s *statusReader) ticketsOf(ctx context.Context, live []*state.Agent) map[ident.TicketID]*tickets.Ticket {
	byID := make(map[ident.TicketID]*tickets.Ticket, len(live))
	if len(live) == 0 {
		return byID
	}
	ids := make([]ident.TicketID, len(live))
	for i, a := range live {
		ids[i] = a.Ticket
	}
	ts, err := s.tickets.List(ctx, &tickets.Query{IDs: ids})
	if err != nil {
		return byID
	}
	for _, t := range ts {
		byID[t.ID] = t
	}
	return byID
}

// errBadAfter is an ?after= that isn't a seq or "now": read as 0, it would
// replay the whole log.
var errBadAfter = errors.New("after: want an event seq or \"now\"")
