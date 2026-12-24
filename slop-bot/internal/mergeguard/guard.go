package mergeguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Tickets is what the guard reads of the ticketing system.
type Tickets interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
}

// Grants is where the user's go-ahead to merge a ticket is recorded
// (state.db's merge_grants).
type Grants interface {
	Lookup(ctx context.Context, ticket ident.TicketID) (*state.MergeGrant, error)
}

// Links is a ticket's review links (state.Reviews).
type Links interface {
	ForTicket(ctx context.Context, ticket ident.TicketID) ([]state.Review, error)
}

// ErrNotTicketsPR is a Prover's answer for a pull request shown not to be
// the ticket's.
var ErrNotTicketsPR = errors.New("not the ticket's pull request")

// Prover links a pull request to a ticket on the spot, when the evidence
// shows it is the ticket's own (reviews.Service.Prove): an agent's second
// pull request is merged before any refresh has linked it. It answers the
// link it made; ErrNotTicketsPR when the pull request isn't the ticket's;
// nil, with no error, when that can't be told.
type Prover interface {
	Prove(ctx context.Context, ticket ident.TicketID, t *Target) (*state.Review, error)
}

// DefaultProveTimeout bounds asking the forge about all of one command's
// pull requests together. The agent's hook waits only so long on the
// daemon before deciding alone, so it must stay below that wait (a test in
// cli holds it there): past it, the agent would be told the wrong thing.
const DefaultProveTimeout = 7 * time.Second

// Options configures a Guard.
type Options struct {
	// RequiredAssignee is slop-bot's user: a ticket assigned to anyone
	// else, or no one, is someone else's work, and no agent merges it,
	// whatever its AutoMerge or a go-ahead says.
	RequiredAssignee tickets.UserID
	// Machine is this host: a ticket another works isn't merged from here.
	Machine    ident.MachineID
	Classifier *Classifier
	Tickets    Tickets
	Grants     Grants
	Links      Links
	// Prover, when set, is asked about a pull request a merge names that
	// isn't linked to the ticket yet.
	Prover Prover
	// ProveTimeout bounds one command's Prover calls together;
	// DefaultProveTimeout when 0.
	ProveTimeout time.Duration
	Logger       *slog.Logger
}

// Guard decides, in the daemon, whether an agent's tool call may run.
type Guard struct {
	opts *Options
}

// New returns a Guard.
func New(opts *Options) *Guard { return &Guard{opts: opts} }

// Verdict is the guard's answer for one tool call.
type Verdict struct {
	Allow bool
	// Finding is the merge the call was found to be; nil for any other
	// call.
	Finding *Finding
	// Reason is what a refused agent is told.
	Reason string
}

// Check is the guard's answer for call, made by p. Anything but an agent's
// merge is allowed; an agent's merge is allowed only on a ticket with
// AutoMerge, or one the user has authorised. A pull request's merge must
// also be of one of the ticket's links shown to be its own, and, on a go-ahead,
// one it named. When the ticket, the grant or the links can't be read the
// merge is refused: the guard fails safe.
func (g *Guard) Check(ctx context.Context, p ident.Principal, call *harness.Call) *Verdict {
	if p.IsUser() {
		// No token: a person's own session, with no ticket to hold it to.
		return &Verdict{Allow: true}
	}
	f := g.opts.Classifier.Classify(ctx, call)
	if f == nil {
		return &Verdict{Allow: true}
	}
	refuse := func(why, reason string) *Verdict {
		g.opts.Logger.Info("mergeguard: refused a merge", "agent", p.Agent, "ticket", p.Ticket, "kind", f.Kind, "detail", f.Detail, "why", why)
		return &Verdict{Finding: f, Reason: reason}
	}
	deny := func(why string) *Verdict { return refuse(why, refusal(p, f, why)) }
	t, err := g.opts.Tickets.Get(ctx, p.Ticket)
	if errors.Is(err, tickets.ErrUnreachable) {
		g.opts.Logger.Info("mergeguard: refused a merge", "agent", p.Agent, "ticket", p.Ticket, "kind", f.Kind, "detail", f.Detail, "err", err)
		return &Verdict{Finding: f, Reason: fmt.Sprintf("slop-bot's merge guard refused this for now: it looks like a merge (%s), "+
			"and the ticket server can't be asked whether ticket %s may merge (%v). Nothing is wrong with the merge itself: "+
			"try again once the server is back, which `slop-bot health` says.", f.Detail, p.Ticket, err)}
	}
	if err != nil {
		return deny(fmt.Sprintf("slop-bot couldn't read ticket %s (%v)", p.Ticket, err))
	}
	if t.Status.Terminal() {
		return deny(fmt.Sprintf("ticket %s is %s", t.ID, t.Status))
	}
	if host := hosts.Other(t, g.opts.Machine); g.opts.Machine != "" && host != "" {
		return deny(fmt.Sprintf("ticket %s is worked on %s now", t.ID, host))
	}
	if user := g.opts.RequiredAssignee; user != "" && t.AssigneeID != user {
		// No go-ahead helps: the work may be someone else's now.
		why := fmt.Sprintf("ticket %s isn't assigned to %s any more", t.ID, user)
		return refuse(why, fmt.Sprintf("slop-bot's merge guard refused this: it looks like a merge (%s), and %s: "+
			"the work may be someone else's now. Don't merge or push it some other way, and don't ask to: end your turn. "+
			"slop-bot carries on with you if the ticket is assigned to %s again.", f.Detail, why, user))
	}
	// The go-ahead first: an agent that has none is told to ask for one,
	// whichever pull request it tried.
	grant, why := g.goAhead(ctx, t)
	if why != "" {
		return deny(why)
	}
	prs, held := g.targets(ctx, t.ID, f)
	if held != nil {
		return refuse(held.why, held.refusal(f, t))
	}
	if why := notNamed(t.ID, grant, prs); why != "" {
		return deny(why)
	}
	return &Verdict{Allow: true, Finding: f}
}

// goAhead is t's go-ahead to merge, nil for an AutoMerge ticket, which
// needs none; why says why there is none to merge on.
func (g *Guard) goAhead(ctx context.Context, t *tickets.Ticket) (grant *state.MergeGrant, why string) {
	if t.AutoMerge {
		return nil, ""
	}
	grant, err := g.opts.Grants.Lookup(ctx, t.ID)
	switch {
	case err != nil:
		return nil, fmt.Sprintf("slop-bot couldn't read whether the user authorised it (%v)", err)
	case grant == nil:
		return nil, fmt.Sprintf("ticket %s has no AutoMerge, and the user hasn't authorised a merge", t.ID)
	}
	return grant, ""
}

// notNamed says which of prs a go-ahead that named its pull requests
// didn't; "" when it named them all, or there is no such go-ahead.
func notNamed(ticket ident.TicketID, grant *state.MergeGrant, prs []string) string {
	// One that named none was given before any pull request was linked:
	// it is for the ticket's own work, whichever pull request is proven
	// its own, as a go-ahead from before go-aheads named theirs.
	if grant == nil || !grant.Named || len(grant.PRs) == 0 {
		return ""
	}
	for _, pr := range prs {
		if !namesPR(grant.PRs, pr) {
			return fmt.Sprintf("the user's go-ahead for ticket %s isn't for %s (it was for %s)", ticket, pr, prsText(grant.PRs))
		}
	}
	return ""
}

// held is why a pull request merge may not go ahead, and so what the
// agent can do about it.
type held struct {
	why string
	// unknown: the guard can't tell which pull request it merges.
	unknown bool
	// unasked: whether it is the ticket's couldn't be told now.
	unasked bool
}

// targets are the links of ticket that the pull request merges in f are
// of, or why they may not go ahead. A ticket with no link proven its own
// (slop-bot couldn't link its pull request, or it has none yet) has nothing
// to hold a merge to, so the go-ahead alone decides, as it did before links
// were proven: only a merge clearly of something else than the ticket's own
// pull request is refused. A target no link is of is asked about now (its
// agent may have opened it a moment ago), and linked if it is proven the
// ticket's.
func (g *Guard) targets(ctx context.Context, ticket ident.TicketID, f *Finding) ([]string, *held) {
	if len(f.Targets) == 0 && f.Kind != KindPRMerge && f.Kind != KindAPIMerge {
		return nil, nil
	}
	if g.opts.Links == nil {
		return nil, &held{why: "slop-bot can't read ticket " + string(ticket) + "'s pull requests", unasked: true}
	}
	links, err := g.opts.Links.ForTicket(ctx, ticket)
	if err != nil {
		return nil, &held{why: fmt.Sprintf("slop-bot couldn't read ticket %s's pull requests (%v)", ticket, err), unasked: true}
	}
	links = slices.DeleteFunc(links, func(l state.Review) bool { return !l.Verified })
	if len(links) == 0 {
		return nil, nil
	}
	if len(f.Targets) == 0 {
		return nil, &held{why: "the guard can't tell which pull request it merges", unknown: true}
	}
	timeout := g.opts.ProveTimeout
	if timeout <= 0 {
		timeout = DefaultProveTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var prs []string
	for _, t := range f.Targets {
		if t.Unknown != "" {
			return nil, &held{why: "the guard can't tell which pull request it merges: " + t.Unknown, unknown: true}
		}
		if i := slices.IndexFunc(links, func(l state.Review) bool { return t.matches(&l) }); i >= 0 {
			prs = append(prs, links[i].URL)
			continue
		}
		url, h := g.prove(ctx, ticket, t)
		if h != nil {
			return nil, h
		}
		prs = append(prs, url)
	}
	return prs, nil
}

// prove asks the Prover about t, a pull request no link of ticket's is of,
// within ctx's bound for the whole command.
func (g *Guard) prove(ctx context.Context, ticket ident.TicketID, t *Target) (string, *held) {
	notLinked := fmt.Sprintf("it merges a pull request slop-bot doesn't link to ticket %s", ticket)
	if g.opts.Prover == nil {
		return "", &held{why: notLinked, unasked: true}
	}
	rv, err := g.opts.Prover.Prove(ctx, ticket, t)
	switch {
	case errors.Is(err, ErrNotTicketsPR):
		return "", &held{why: notLinked + ", and the forge shows it isn't this ticket's (" + err.Error() + ")"}
	case err != nil:
		return "", &held{why: notLinked + ", and the forge couldn't be asked whether it is this ticket's (" + err.Error() + ")", unasked: true}
	case rv == nil || !rv.Verified:
		return "", &held{why: notLinked + ", and whether it is this ticket's can't be told now", unasked: true}
	}
	return rv.URL, nil
}

// matches reports whether t is l's pull request.
func (t *Target) matches(l *state.Review) bool {
	pr, ok := ParsePR(l.URL)
	if !ok {
		return t.URL != "" && t.URL == l.URL
	}
	switch {
	case t.URL != "":
		got, ok := ParsePR(t.URL)
		return ok && got.Number == pr.Number && pr.on(got.Host, got.Project)
	case t.Number > 0:
		return t.Number == pr.Number && pr.on(t.Host, t.Project)
	case t.Branch != "":
		return t.Branch == l.Branch && pr.on(t.Host, t.Project)
	}
	return false
}

// namesPR reports whether prs, a go-ahead's, include pr.
func namesPR(prs []string, pr string) bool {
	want, ok := ParsePR(pr)
	for _, p := range prs {
		got, gotOK := ParsePR(p)
		if p == pr || (ok && gotOK && got.Number == want.Number && want.on(got.Host, got.Project)) {
			return true
		}
	}
	return false
}

func prsText(prs []string) string {
	if len(prs) == 0 {
		return "no pull request"
	}
	return strings.Join(prs, ", ")
}

// refusal is what an agent whose pull request merge was held reads: why,
// and what it can do, which for an AutoMerge ticket isn't ready-to-merge
// (that is for a ticket the user merges).
func (h *held) refusal(f *Finding, t *tickets.Ticket) string {
	msg := fmt.Sprintf("slop-bot's merge guard refused this: it looks like a pull request merge (%s), and %s. ", f.Detail, h.why)
	switch {
	case h.unknown:
		msg += "Name the pull request you merge by its URL (`gh pr merge <url>`), one command per merge."
	case h.unasked && t.AutoMerge:
		msg += "If it is your ticket's, try the merge again in a moment, naming it by its URL: slop-bot asks the forge each time."
	case h.unasked:
		msg += "If it is your ticket's, run `slop-bot ready-to-merge --pr <url>` and end your turn: slop-bot checks it, and the user's go-ahead covers it."
	default:
		msg += "Merge only your ticket's own pull request: one another ticket opened, or another slop-bot's ticket of the same number, isn't yours to merge."
	}
	return msg
}

// refusal is what the agent reads in place of the command's output: why,
// and what to do instead.
func refusal(p ident.Principal, f *Finding, why string) string {
	return fmt.Sprintf("slop-bot's merge guard refused this: it looks like a merge (%s), and %s. "+
		"Run `slop-bot ready-to-merge [--pr <url>]` and end your turn; the user authorises the merge with "+
		"`slop-bot tell %s --merge`. If this isn't a merge, rewrite the command so the guard can see that "+
		"(for example, name the branch you push to).", f.Detail, why, p.Agent)
}

// Unreachable is the hook's own answer when the daemon can't be asked:
// refuse the merge, allow everything else.
func Unreachable(ctx context.Context, c *Classifier, call *harness.Call, err error) *Verdict {
	f := c.Classify(ctx, call)
	if f == nil {
		return &Verdict{Allow: true}
	}
	return &Verdict{Finding: f, Reason: fmt.Sprintf("slop-bot's merge guard refused this: it looks like a merge (%s), "+
		"and slop-bot's daemon couldn't be asked whether it's authorised (%v), so merges are refused until it can be.", f.Detail, err)}
}
