package reviews

import (
	"context"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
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
// slop-bot/t3/.... A branch under the ticket's store-named prefix is
// evidence, since no other store names a branch so. Any other branch must
// be one the ticket is recorded as having, and the review's head one of its
// own commits: on the ticket's branch in this clone, and not on the default
// branch, where every ticket's branch starts from.
func (s *Service) judge(ctx context.Context, ticket ident.TicketID, r *repo, rv *forge.Review, linked []state.Review) judgement {
	if rv.Branch == "" {
		return judgement{notOurs, "it merges no branch"}
	}
	// Proven once, it stays the ticket's: a merge commit takes the head onto
	// the default branch, after which nothing could prove it again.
	if slices.ContainsFunc(linked, func(l state.Review) bool { return l.Repo == r.name && l.URL == rv.URL && l.Verified }) {
		return judgement{verdict: ours}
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
	return s.byCommits(ctx, r, rv)
}

// byCommits judges a review of one of the ticket's branches whose name
// another store may share.
func (s *Service) byCommits(ctx context.Context, r *repo, rv *forge.Review) judgement {
	head := rv.Head
	if head == "" || strings.Trim(head, "0123456789abcdef") != "" {
		return judgement{untold, "the forge gave no head commit for it"}
	}
	tip, err := s.o.Git.Run(ctx, r.path, "rev-parse", "--verify", "--quiet", "refs/heads/"+rv.Branch+"^{commit}")
	if err != nil {
		return judgement{untold, "this clone has no branch " + rv.Branch + " to compare it with"}
	}
	if in, err := s.ancestor(ctx, r.path, head, strings.TrimSpace(tip)); err != nil || !in {
		return judgement{untold, "its head " + short(head) + " isn't on this clone's " + rv.Branch}
	}
	if on, err := s.ancestor(ctx, r.path, head, "refs/remotes/origin/HEAD"); err != nil || on {
		return judgement{untold, "its head " + short(head) + " is on the default branch, so it can't be told from a review that landed before the branch was cut"}
	}
	return judgement{verdict: ours}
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

// Dropper forgets a review link that isn't its ticket's (state.Reviews).
type Dropper interface {
	Unverified(ctx context.Context) ([]state.Review, error)
	Drop(ctx context.Context, r *state.Review, why string) (bool, error)
}

// Recheck judges every review linked before there was evidence to link on,
// of the tickets live says are live: one shown to be its ticket's is marked
// verified, one that merges none of its ticket's branches is dropped, and
// one the evidence can't settle is kept, unverified, which nothing acts on.
// A finished ticket's are history, and left alone. What the forge or git
// couldn't be asked is kept, to be checked again next time.
func (s *Service) Recheck(ctx context.Context, d Dropper, live func(ident.TicketID) bool) ([]Rechecked, error) {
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
			row.Verified = true
			if err := s.o.Store.Put(ctx, &row); err != nil {
				return out, err
			}
			res.Outcome = OutcomeVerified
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
	return s.judge(ctx, row.Ticket, r, rv, nil)
}
