package worktree

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// wipMessage is the commit Publish makes of uncommitted work.
const wipMessage = "WIP: uncommitted work, saved by slop-bot to move the ticket to another host"

// Published is what Publish did with one worktree.
type Published struct {
	// Pushed are the ticket's branches this call pushed, by short name.
	Pushed []string
	// Remote are those of the ticket's branches the remote has, for another
	// machine to check out. One that landed and was deleted isn't among them.
	Remote []string
	// Kept is what is still only on this machine, or in the way of pushing
	// it: none when another machine can carry on from the remote.
	Kept []Reason
}

// Publish pushes ticket's branches in wt's repo, so that another machine can
// carry the work on, and says what would still be lost with this one. With
// wip, uncommitted and untracked files (never ignored ones) are committed to
// the branch checked out first; otherwise they are a reason to keep it.
//
// Only the ticket's own branches (Names) are pushed, each to its own
// name, and never forced: a branch an agent named itself could be main, and
// a remote branch that has gone another way holds work of its own. Branches
// that landed aren't pushed again, which would bring back ones the merge
// deleted.
//
// The caller sees to it that nothing works in wt meanwhile. A push that
// can't be made is a reason, not an error: an error is a check that failed.
func (m *Manager) Publish(ctx context.Context, ticket ident.TicketID, wt *Worktree, wip bool) (*Published, error) {
	op, err := m.ownedOp(ctx, ticket, wt)
	if err != nil {
		return nil, err
	}
	out := &Published{}
	if out.Kept, err = m.askRemote(ctx, op, ticket, wt.Repo); err != nil || len(out.Kept) > 0 {
		return out, err
	}
	st, found, err := m.judge(ctx, op, ticket, wt)
	if err != nil {
		return nil, err
	}
	subs, err := m.unpushedSubmodules(ctx, op, st)
	if err != nil {
		return nil, err
	}
	out.Kept = append(found.beyondPushing(wip), subs...)
	if len(out.Kept) > 0 {
		return out, nil
	}
	if found.has(Uncommitted, Untracked) {
		if out.Kept, err = m.commitWIP(ctx, op, st); err != nil || len(out.Kept) > 0 {
			return out, err
		}
		op.fresh()
		if st, err = m.inspect(ctx, op, ticket, wt, false); err != nil {
			return out, err
		}
	}
	if err := m.pushBranches(ctx, op, st, found.Landed, out); err != nil || len(out.Kept) > 0 {
		return out, err
	}
	// Judged afresh, by the check a cleanup makes: a commit on a branch that
	// isn't the ticket's was never pushed.
	op.fresh()
	if st, found, err = m.judge(ctx, op, ticket, wt); err != nil {
		return out, err
	}
	out.Kept = found.Reasons
	out.Remote, err = m.onRemote(ctx, op, st.branches)
	return out, err
}

// askRemote brings what this clone knows of the ticket's branches on the
// remote up to date, those deleted there included. By what it last saw, a
// branch since deleted would look saved, and its only copy go with the
// worktree. Only the ticket's own are asked for: those under its prefix,
// and those recorded as its.
func (m *Manager) askRemote(ctx context.Context, op *repoOp, ticket ident.TicketID, repo string) ([]Reason, error) {
	names, err := m.branches(ctx, ticket, repo, op.repo)
	if err != nil {
		return nil, err
	}
	var specs []string
	if names.Prefix != "" {
		specs = append(specs, "+refs/heads/"+names.Prefix+"*:refs/remotes/"+remote+"/"+names.Prefix+"*")
	}
	recorded, reasons, err := m.recordedSpecs(ctx, op, names)
	if err != nil || len(reasons) > 0 {
		return reasons, err
	}
	specs = append(specs, recorded...)
	if len(specs) == 0 {
		return nil, nil
	}
	args := append([]string{"fetch", "--quiet", "--prune", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", remote}, specs...)
	if _, err := m.git.Run(ctx, op.repo, args...); err != nil {
		return refusal(ctx, Unpushed, "its remote couldn't be asked which branches it has", err)
	}
	return nil, nil
}

// recordedSpecs are the refspecs fetching the branches cut for the ticket
// outside its prefix. A branch named in a refspec of its own that the remote
// lacks fails the fetch, so the remote is asked which it has, and those it
// hasn't are forgotten here, as a prune would.
func (m *Manager) recordedSpecs(ctx context.Context, op *repoOp, names *Branches) ([]string, []Reason, error) {
	var outside []string
	for _, b := range names.Cut {
		if !names.under(b) && names.Owns(b) {
			outside = append(outside, b)
		}
	}
	if len(outside) == 0 {
		return nil, nil, nil
	}
	out, err := m.git.Run(ctx, op.repo, append([]string{"ls-remote", "--heads", remote, "--"}, outside...)...)
	if err != nil {
		reasons, err := refusal(ctx, Unpushed, "its remote couldn't be asked which branches it has", err)
		return nil, reasons, err
	}
	have := map[string]bool{}
	for line := range strings.Lines(out) {
		if _, ref, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			have[strings.TrimPrefix(ref, "refs/heads/")] = true
		}
	}
	var specs []string
	for _, b := range outside {
		if have[b] {
			specs = append(specs, "+refs/heads/"+b+":refs/remotes/"+remote+"/"+b)
			continue
		}
		if _, err := m.git.Run(ctx, op.repo, "update-ref", "-d", "refs/remotes/"+remote+"/"+b); err != nil {
			return nil, nil, err
		}
	}
	return specs, nil, nil
}

// submoduleWork prints the path of each submodule it is run in that has
// something none of its remotes do.
const submoduleWork = `s=$(git status --porcelain) && c=$(git rev-list -n 1 HEAD --branches --not --remotes) && ` +
	`if [ -n "$s$c" ]; then echo "$displaypath"; fi`

// unpushedSubmodules are st's submodules with work of their own that isn't
// pushed. The branch only names their commits, so pushing it leaves another
// machine unable to check them out. Where they are pushed to is for whoever
// made the commits to say.
func (m *Manager) unpushedSubmodules(ctx context.Context, op *repoOp, st *state) ([]Reason, error) {
	if classify(st.reg, st.present) != working {
		return nil, nil
	}
	out, err := op.inWorktree(ctx, st.path, "submodule", "--quiet", "foreach", "--recursive", submoduleWork)
	if err != nil {
		return nil, fmt.Errorf("worktree: looking for work in the submodules of %s: %w", st.path, err)
	}
	var reasons []Reason
	for line := range strings.Lines(out) {
		reasons = append(reasons, Reason{Kind: Unpushed, Detail: "submodule " + strings.TrimSpace(line) + " has work that isn't on its remote; commit and push it there first"})
	}
	return reasons, nil
}

// pushBranches pushes each of st's branches that needs it, and adds to out
// the ones pushed and why any was refused.
func (m *Manager) pushBranches(ctx context.Context, op *repoOp, st *state, landed []Landing, out *Published) error {
	for _, b := range st.branches {
		pushed, why, err := m.pushBranch(ctx, op, b, landed)
		switch {
		case err != nil:
			return err
		case why != nil:
			out.Kept = append(out.Kept, *why)
		case pushed:
			out.Pushed = append(out.Pushed, b.short())
		}
	}
	return nil
}

// onRemote are the short names of those of branches the remote has.
func (m *Manager) onRemote(ctx context.Context, op *repoOp, branches []branchRef) ([]string, error) {
	var on []string
	for _, b := range branches {
		ok, err := m.refExists(ctx, op.repo, "refs/remotes/"+remote+"/"+b.short())
		if err != nil {
			return nil, err
		}
		if ok {
			on = append(on, b.short())
		}
	}
	return on, nil
}

// has reports whether any reason is of one of kinds.
func (f *Findings) has(kinds ...ReasonKind) bool {
	return slices.ContainsFunc(f.Reasons, func(r Reason) bool { return slices.Contains(kinds, r.Kind) })
}

// beyondPushing are the reasons that pushing the ticket's branches, having
// committed what isn't if wip, can't answer.
func (f *Findings) beyondPushing(wip bool) []Reason {
	return slices.DeleteFunc(slices.Clone(f.Reasons), func(r Reason) bool {
		return r.Kind == Unpushed || (wip && (r.Kind == Uncommitted || r.Kind == Untracked))
	})
}

// commitWIP commits everything uncommitted in st's worktree to the ticket
// branch it is on. The repo's hooks run, as for any commit: one that looks
// for secrets must have its say before a push.
func (m *Manager) commitWIP(ctx context.Context, op *repoOp, st *state) ([]Reason, error) {
	if !st.names.Owns(st.reg.branch) {
		on, whose := "a detached HEAD", "which isn't one of the ticket's branches"
		if st.reg.branch != "" {
			on = "branch " + st.reg.branch
		}
		if st.names.Others(st.reg.branch) {
			whose = "which is another ticket's"
		}
		return []Reason{{Kind: Uncommitted, Detail: "uncommitted work is on " + on + ", " + whose}}, nil
	}
	for _, args := range [][]string{{"add", "--all"}, {"commit", "--quiet", "-m", wipMessage}} {
		if _, err := op.inWorktree(ctx, st.path, args...); err != nil {
			return refusal(ctx, Uncommitted, "its uncommitted work couldn't be committed", err)
		}
	}
	return nil, nil
}

// pushBranch pushes b unless the remote has it, or it has nothing of its own
// to push. why is set when git or the remote refused.
func (m *Manager) pushBranch(ctx context.Context, op *repoOp, b branchRef, landed []Landing) (pushed bool, why *Reason, err error) {
	if slices.ContainsFunc(landed, func(l Landing) bool { return l.Commit == b.oid }) {
		return false, nil, nil
	}
	name := b.short()
	needed, err := m.needsPush(ctx, op.repo, name, b.oid)
	if err != nil || !needed {
		return false, nil, err
	}
	// By the commit inspected, so what is pushed is what was checked.
	if _, err := m.git.Run(ctx, op.repo, "push", "--quiet", "--no-follow-tags", remote, b.oid+":"+b.ref); err != nil {
		rs, err := refusal(ctx, Unpushed, "branch "+name+" couldn't be pushed", err)
		if err != nil {
			return false, nil, err
		}
		return false, &rs[0], nil
	}
	m.logger.Info("pushed a ticket's branch", "repo", op.repo, "branch", name)
	return true, nil, nil
}

// needsPush reports whether oid, the tip of the branch called name, has
// commits of its own that origin's branch of that name lacks.
func (m *Manager) needsPush(ctx context.Context, repoPath, name, oid string) (bool, error) {
	defaults, err := m.defaultRefs(ctx, repoPath)
	if err != nil {
		return false, err
	}
	for _, ref := range append(defaults, "refs/remotes/"+remote+"/"+name) {
		ok, err := m.refExists(ctx, repoPath, ref)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		_, err = m.git.Run(ctx, repoPath, "merge-base", "--is-ancestor", oid, ref)
		if err == nil {
			return false, nil
		}
		if !gitx.IsExit(err, 1) {
			return false, err
		}
	}
	return true, nil
}

// refusal is git's refusal as a reason to keep the worktree, or the error
// itself when git was stopped, or never ran, which says nothing of the work.
func refusal(ctx context.Context, kind ReasonKind, what string, err error) ([]Reason, error) {
	var ge *gitx.Error
	if ctx.Err() != nil || !errors.As(err, &ge) {
		return nil, err
	}
	said := strings.Join(strings.Fields(ge.Stderr), " ")
	return []Reason{{Kind: kind, Detail: fmt.Sprintf("%s: %s", what, orNone(said))}}, nil
}
