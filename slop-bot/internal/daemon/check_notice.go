package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// checkFailed reports whether a check run's conclusion is a failure. Outcomes
// that don't hold up a merge are failures; neutral and skipped ones are not.
func checkFailed(conclusion string) bool {
	switch strings.ToLower(strings.TrimSpace(conclusion)) {
	case "failure", "failed", "error", "cancelled", "timed_out", "action_required", "startup_failure", "stale":
		return true
	}
	return false
}

// isFailedCheckEvent is a completed GitHub check run or workflow run that
// reports a failure. In-progress events and passing ones keep their old path.
func isFailedCheckEvent(ev *githubhook.Event) bool {
	return (ev.Kind == "check_run" || ev.Kind == "workflow_run") && ev.Action == "completed" && checkFailed(ev.Body)
}

// failedRequiredRuns are the finished required check runs on res that failed.
func failedRequiredRuns(res *reviews.CheckResults) []forge.CheckRun {
	if res == nil || res.RequiredUnknown {
		return nil
	}
	required := make(map[string]bool, len(res.Required))
	for _, name := range res.Required {
		required[name] = true
	}
	seen := make(map[string]bool)
	var out []forge.CheckRun
	for _, run := range res.Runs {
		if !run.Completed || !required[run.Name] || !checkFailed(run.Conclusion) || seen[run.Name] {
			continue
		}
		seen[run.Name] = true
		out = append(out, run)
	}
	return out
}

// notifyFailedChecks acts on a failed check event for ticket id: only a
// required check, only on the PR's current head commit, only once the run
// has finished, and once per (PR, commit, check) across check_run and
// workflow_run. Matrix jobs that aren't required checks never notify, and
// the required verdict check (e.g. ci-ok) does once the run has finished.
func (d *Daemon) notifyFailedChecks(ctx context.Context, id ident.TicketID, ev *githubhook.Event) {
	reviewsForTicket, err := d.state.Reviews.ForTicket(ctx, id)
	if err != nil {
		d.opts.Logger.Warn("github: reading a ticket's reviews for a failed check", "ticket", id, "err", err)
		return
	}
	for _, stored := range reviewsForTicket {
		if !d.eventConcernsReview(ev, stored) {
			continue
		}
		d.notifyFailedChecksForReview(ctx, id, ev, stored)
	}
}

func (d *Daemon) eventConcernsReview(ev *githubhook.Event, r state.Review) bool {
	// One linked before there was evidence may be another slop-bot's PR, of
	// a ticket of the same number.
	if !r.Verified || r.URL == "" {
		return false
	}
	if ev.PRNumber != "" {
		return ev.IsPull(r.URL)
	}
	// A workflow run names no PR, only its branch.
	return ev.OnBranch(r.Branch) && d.githubRepoName(ev.Repo) == r.Repo
}

func (d *Daemon) notifyFailedChecksForReview(ctx context.Context, id ident.TicketID, ev *githubhook.Event, stored state.Review) {
	rv, err := d.reviews.ReviewURL(ctx, stored.Repo, stored.URL)
	if err != nil {
		d.opts.Logger.Warn("github: reading a PR for a failed check", "ticket", id, "repo", stored.Repo, "pr", stored.URL, "err", err)
		return
	}
	if rv == nil {
		return
	}
	head := rv.Head
	if head == "" {
		head = stored.Head
	}
	if ev.HeadSHA != "" && head != "" && !strings.EqualFold(ev.HeadSHA, head) {
		d.opts.Logger.Debug("github: ignoring a failed check on a stale commit", "ticket", id, "pr", stored.URL, "head", head)
		return
	}
	res, err := d.reviews.Checks(ctx, stored.Repo, rv)
	if err != nil {
		d.opts.Logger.Warn("github: reading checks for a failed check notice", "ticket", id, "pr", stored.URL, "err", err)
		return
	}
	if res.RequiredUnknown {
		d.opts.Logger.Warn("github: required checks unknown, not notifying a failed check", "ticket", id, "pr", stored.URL, "err", res.RequiredErr)
		return
	}
	for _, run := range failedRequiredRuns(res) {
		if ev.Kind == "check_run" && run.Name != ev.Title {
			continue
		}
		if err := d.noticeFailedCheck(ctx, id, rv.URL, head, run); err != nil {
			d.opts.Logger.Warn("github: delivering a failed check notice", "ticket", id, "pr", rv.URL, "check", run.Name, "err", err)
		}
	}
}

// noticeFailedCheck durably dedupes and delivers one failed check notice for
// (prURL, head, run.Name). If delivery fails the claim is released so a
// later delivery can try again; the notice is never silently dropped.
func (d *Daemon) noticeFailedCheck(ctx context.Context, id ident.TicketID, prURL, head string, run forge.CheckRun) error {
	if prURL == "" {
		return fmt.Errorf("daemon: failed check notice needs a PR URL")
	}
	claimed, err := d.state.CheckNotices.Claim(ctx, prURL, head, run.Name)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	msg := checkFailureNotice(id, prURL, head, run)
	path, err := d.agents.NoticeCheckFailure(ctx, id, msg)
	if err != nil {
		if rErr := d.state.CheckNotices.Release(ctx, prURL, head, run.Name); rErr != nil {
			d.opts.Logger.Warn("github: releasing a failed check notice claim", "ticket", id, "pr", prURL, "check", run.Name, "err", rErr)
		}
		return err
	}
	d.opts.Logger.Info("github: failed check notice delivered", "ticket", id, "pr", prURL, "head", head, "check", run.Name, "path", path)
	return nil
}

func checkFailureNotice(id ident.TicketID, prURL, head string, run forge.CheckRun) string {
	var b strings.Builder
	fmt.Fprintf(&b, "GitHub event on ticket %s: required check %s failed (%s) on %s at commit %s. %s",
		id, inline(run.Name), inline(run.Conclusion), prURL, head, untrusted)
	if run.URL != "" {
		b.WriteString("\n" + run.URL)
	}
	return b.String()
}
