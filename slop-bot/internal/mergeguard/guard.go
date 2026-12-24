package mergeguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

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
	Logger     *slog.Logger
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
	prs, why := g.targets(ctx, t.ID, f)
	if why != "" {
		return refuse(why, prRefusal(f, why))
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
	if grant == nil || !grant.Named {
		return ""
	}
	for _, pr := range prs {
		if !namesPR(grant.PRs, pr) {
			return fmt.Sprintf("the user's go-ahead for ticket %s isn't for %s (it was for %s)", ticket, pr, prsText(grant.PRs))
		}
	}
	return ""
}

// targets are the links of ticket that the pull request merges in f are
// of; why says why they may not go ahead. A ticket with no link proven its
// own (slop-bot couldn't link its pull request, or it has none yet) has
// nothing to hold a merge to, so the go-ahead alone decides, as it did
// before links were proven: only a merge clearly of something else than
// the ticket's own pull request is refused.
func (g *Guard) targets(ctx context.Context, ticket ident.TicketID, f *Finding) (prs []string, why string) {
	if len(f.Targets) == 0 && f.Kind != KindPRMerge && f.Kind != KindAPIMerge {
		return nil, ""
	}
	if g.opts.Links == nil {
		return nil, "slop-bot can't read ticket " + string(ticket) + "'s pull requests"
	}
	links, err := g.opts.Links.ForTicket(ctx, ticket)
	if err != nil {
		return nil, fmt.Sprintf("slop-bot couldn't read ticket %s's pull requests (%v)", ticket, err)
	}
	links = slices.DeleteFunc(links, func(l state.Review) bool { return !l.Verified })
	if len(links) == 0 {
		return nil, ""
	}
	if len(f.Targets) == 0 {
		return nil, "the guard can't tell which pull request it merges"
	}
	for _, t := range f.Targets {
		if t.Unknown != "" {
			return nil, "the guard can't tell which pull request it merges: " + t.Unknown
		}
		i := slices.IndexFunc(links, func(l state.Review) bool { return t.matches(&l) })
		if i < 0 {
			return nil, fmt.Sprintf("it merges a pull request slop-bot doesn't link to ticket %s on evidence that this ticket made it", ticket)
		}
		prs = append(prs, links[i].URL)
	}
	return prs, ""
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

// prRefusal is what an agent whose pull request merge wasn't of one of its
// ticket's own reads.
func prRefusal(f *Finding, why string) string {
	return fmt.Sprintf("slop-bot's merge guard refused this: it looks like a pull request merge (%s), and %s. "+
		"Merge only your ticket's own pull request, named by its URL (`gh pr merge <url>`). If it is yours and "+
		"slop-bot doesn't link it, link it with `slop-bot ready-to-merge --pr <url>`; a pull request another "+
		"slop-bot's ticket of the same number opened isn't yours to merge.", f.Detail, why)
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
