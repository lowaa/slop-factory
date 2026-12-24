package reviews

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// verdict is whether a review is a ticket's, on the evidence.
type verdict int

const (
	// untold: the evidence there is can't say. A review isn't linked on it,
	// and one linked before is kept, unverified.
	untold verdict = iota
	// ours: this store's ticket made it.
	ours
	// notOurs: it merges a branch that isn't the ticket's.
	notOurs
)

// judgement is a verdict and, for any but ours, why.
type judgement struct {
	verdict verdict
	why     string
}

// judge says whether rv, a review on repo's project, is ticket's. A number
// or a branch name that matches is never enough on its own: two stores
// both have a ticket 3, and before store ids both named its branches
// slop-bot/t3/.... A review the ticket's workflow row names is evidence, as
// is a branch under the ticket's store-named prefix, since no other store
// names a branch so. Any other branch must be one the ticket is recorded as
// having, and the review's head one of its own commits (byCommits).
func (s *Service) judge(ctx context.Context, ticket ident.TicketID, r *repo, rv *forge.Review, linked []state.Review, byWorkflow bool) judgement {
	// Proven once, it stays the ticket's: a merge commit takes the head onto
	// the default branch, after which nothing could prove it again.
	if slices.ContainsFunc(linked, func(l state.Review) bool { return l.Repo == r.name && l.URL == rv.URL && l.Verified }) {
		return judgement{verdict: ours}
	}
	// The workflow row is this store's own: the PR its agent or lead named.
	named, asked := false, true
	if byWorkflow {
		named, asked = s.workflowNames(ctx, ticket, r, rv)
	}
	if named {
		return judgement{verdict: ours}
	}
	j := s.byBranch(ctx, ticket, r, rv)
	if j.verdict == notOurs && !asked {
		// The row might have named it: a lookup that failed refuses nothing.
		return judgement{untold, j.why + ", and the ticket's workflow couldn't be asked whether it names it"}
	}
	return j
}

// byBranch judges rv by the branch it merges.
func (s *Service) byBranch(ctx context.Context, ticket ident.TicketID, r *repo, rv *forge.Review) judgement {
	if rv.Branch == "" {
		return judgement{notOurs, "it merges no branch"}
	}
	b, err := s.o.Names.Branches(ctx, ticket, r.name)
	if err != nil {
		return judgement{untold, "ticket " + string(ticket) + "'s branches couldn't be read: " + err.Error()}
	}
	if b.Named && strings.HasPrefix(rv.Branch, b.Prefix) {
		return judgement{verdict: ours}
	}
	if !b.Has(rv.Branch) {
		return judgement{notOurs, "it merges " + rv.Branch + ", which isn't one of ticket " + string(ticket) + "'s branches"}
	}
	if b.Others(rv.Branch) {
		// The ticket's worktree was on it, so it is recorded, and its commits
		// are in this clone: that is another ticket's work, not this one's.
		return judgement{notOurs, "it merges " + rv.Branch + ", another ticket's branch"}
	}
	return s.byCommits(ctx, r, rv)
}

// byCommits judges a review of one of the ticket's branches whose name
// another store may share. Its head must be one of this clone's own commits
// on the branch: on the branch now, or before a rebase or a reset (its
// reflog, which only this clone writes), and past where the branch was cut,
// since every store's branch of that name starts from the default branch.
func (s *Service) byCommits(ctx context.Context, r *repo, rv *forge.Review) judgement {
	head := rv.Head
	if head == "" || strings.Trim(head, "0123456789abcdef") != "" {
		return judgement{untold, "the forge gave no head commit for it"}
	}
	ref := "refs/heads/" + rv.Branch
	tip, err := s.o.Git.Run(ctx, r.path, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return judgement{untold, "this clone has no branch " + rv.Branch + " to compare it with"}
	}
	tips := []string{strings.TrimSpace(tip)}
	// Newest first; none when the clone keeps no reflog for it.
	reflog := s.reflog(ctx, r.path, ref)
	tips = append(tips, reflog...)
	if !slices.ContainsFunc(tips, func(t string) bool { in, err := s.ancestor(ctx, r.path, head, t); return err == nil && in }) {
		return judgement{untold, "its head " + short(head) + " isn't on this clone's " + rv.Branch + ", now or before"}
	}
	base, why := "refs/remotes/origin/HEAD", "it is on the default branch, so it can't be told from a review that landed before the branch was cut"
	if len(reflog) > 0 {
		base, why = reflog[len(reflog)-1], "it is where this clone's "+rv.Branch+" was cut from"
	}
	if on, err := s.ancestor(ctx, r.path, head, base); err != nil || on {
		return judgement{untold, "its head " + short(head) + ": " + why}
	}
	return judgement{verdict: ours}
}

// maxReflog bounds how far back a branch's reflog is read.
const maxReflog = 200

// reflog is the commits ref has pointed at in this clone, newest first.
func (s *Service) reflog(ctx context.Context, dir, ref string) []string {
	out, err := s.o.Git.Run(ctx, dir, "reflog", "show", "--format=%H", "-n", strconv.Itoa(maxReflog), ref, "--")
	if err != nil {
		return nil
	}
	var oids []string
	for _, l := range strings.Fields(out) {
		if len(oids) == 0 || oids[len(oids)-1] != l {
			oids = append(oids, l)
		}
	}
	return oids
}

// workflowNames reports whether ticket's workflow row names rv, a review on
// r's project, and asked false when that couldn't be told. A row's URL may
// be spelt another way than the forge's, so one that differs is asked about.
// A PR that is one of the ticket's unproven links isn't named by it.
func (s *Service) workflowNames(ctx context.Context, ticket ident.TicketID, r *repo, rv *forge.Review) (named, asked bool) {
	if s.o.Workflow == nil {
		return false, true
	}
	wf, err := s.o.Workflow.GetWorkflow(ctx, ticket)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		return false, true
	case err != nil:
		s.o.Logger.Warn("reviews: reading a ticket's workflow", "ticket", ticket, "err", err)
		return false, false
	}
	// A slop-bot from before reported every link it had to the row: one of
	// those not shown since to be the ticket's isn't, on the row's word.
	unproven, err := s.o.Store.Unproven(ctx, ticket)
	if err != nil {
		s.o.Logger.Warn("reviews: reading a ticket's unproven links", "ticket", ticket, "err", err)
		return false, false
	}
	if unproven[rv.URL] {
		return false, true
	}
	asked = true
	for _, pr := range wf.Ctx.PRs {
		id := strings.TrimSpace(pr.ID)
		switch {
		case id == "" || unproven[id]:
			continue
		case id == rv.URL:
			return true, true
		}
		got, err := r.forge.Review(ctx, r.project, id)
		switch {
		case err == nil && got != nil && got.URL == rv.URL:
			return true, true
		case err == nil, errors.Is(err, forge.ErrNotThisProject), errors.Is(err, forge.ErrNotFound):
		default:
			s.o.Logger.Warn("reviews: asking the forge about the workflow's PR", "ticket", ticket, "url", id, "err", err)
			asked = false
		}
	}
	return false, asked
}

// ancestor reports whether commit is ref or an ancestor of it.
func (s *Service) ancestor(ctx context.Context, dir, commit, ref string) (bool, error) {
	_, err := s.o.Git.Run(ctx, dir, "merge-base", "--is-ancestor", commit, ref)
	switch {
	case err == nil:
		return true, nil
	case gitx.IsExit(err, 1):
		return false, nil
	}
	return false, err
}

func short(oid string) string { return oid[:min(len(oid), 12)] }

// Rechecked is what Recheck made of one review linked before there was
// evidence to link on.
type Rechecked struct {
	Review state.Review
	// Outcome is "verified", "dropped", or "kept unverified".
	Outcome string
	// Why is the evidence's word, for any but verified.
	Why string
}

const (
	OutcomeVerified = "verified"
	OutcomeDropped  = "dropped"
	OutcomeKept     = "kept unverified"
)

// Unproven is the review links not yet shown to be their tickets'
// (state.Reviews). Verify and Drop change a link only if it is still the
// one read, unverified: false when it changed meanwhile.
type Unproven interface {
	Unverified(ctx context.Context) ([]state.Review, error)
	Verify(ctx context.Context, r *state.Review) (bool, error)
	Drop(ctx context.Context, r *state.Review, why string) (bool, error)
}

// Recheck judges every review linked before there was evidence to link on,
// of the tickets live says are live: one shown to be its ticket's is marked
// verified, one that merges none of its ticket's branches is dropped, and
// one the evidence can't settle is kept, unverified, which nothing acts on.
// A finished ticket's are history, and left alone. What the forge or git
// couldn't be asked is kept, to be checked again next time.
func (s *Service) Recheck(ctx context.Context, d Unproven, live func(ident.TicketID) bool) ([]Rechecked, error) {
	rows, err := d.Unverified(ctx)
	if err != nil {
		return nil, err
	}
	var out []Rechecked
	for i := range rows {
		row := rows[i]
		if !live(row.Ticket) {
			continue
		}
		res := Rechecked{Review: row, Outcome: OutcomeKept}
		j := s.recheckOne(ctx, &row)
		switch j.verdict {
		case ours:
			verified, err := d.Verify(ctx, &row)
			if err != nil {
				return out, err
			}
			if verified {
				res.Outcome = OutcomeVerified
			}
		case notOurs:
			dropped, err := d.Drop(ctx, &row, j.why)
			if err != nil {
				return out, err
			}
			if dropped {
				res.Outcome = OutcomeDropped
			}
			res.Why = j.why
		default:
			res.Why = j.why
		}
		out = append(out, res)
	}
	return out, nil
}

func (s *Service) recheckOne(ctx context.Context, row *state.Review) judgement {
	cfg, f, p, err := s.forge(ctx, row.Repo)
	if err != nil {
		return judgement{untold, "the repo's forge couldn't be told: " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, s.o.Timeout)
	defer cancel()
	rv, err := f.Review(ctx, p, row.URL)
	if err != nil {
		return judgement{untold, "the forge couldn't be asked about it: " + err.Error()}
	}
	r := &repo{name: row.Repo, path: cfg.Path, forge: f, project: p}
	// Not by the workflow row: a slop-bot from before this check reported
	// every linked review to its ticket's row, so the row may name the very
	// link being judged.
	return s.judge(ctx, row.Ticket, r, rv, nil, false)
}
