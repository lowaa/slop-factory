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

// failedRuns are the finished check runs on res that failed. A set required
// list leaves non-required runs out; with no list set, or the list
// unreadable, every finished failed run counts, since there is nothing to
// leave out by. Runs dedupe by run id when the forge gives one, else by name.
func failedRuns(res *reviews.CheckResults) []forge.CheckRun {
	if res == nil {
		return nil
	}
	required := make(map[string]bool, len(res.Required))
	for _, name := range res.Required {
		required[name] = true
	}
	seen := make(map[string]bool)
	var out []forge.CheckRun
	for _, run := range res.Runs {
		if !run.Completed || !checkFailed(run.Conclusion) {
			continue
		}
		if res.RequiredSet && !required[run.Name] {
			continue
		}
		key := run.ID
		if key == "" {
			key = "name:" + run.Name
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, run)
	}
	return out
}

// requiredKnown reports whether the notice can say a failed run is a
// required check: a required list was set and could be read.
func requiredKnown(res *reviews.CheckResults) bool {
	return res != nil && res.RequiredSet && !res.RequiredUnknown
}

// notifyFailedChecks acts on a failed check event for ticket id: only on the
// PR's current head commit, only once the run has finished, and once per run
// across check_run and workflow_run. A re-run that fails again on the same
// commit is a new run and notifies again. Matrix jobs that aren't required
// checks never notify when a required list is set, and the required verdict
// check notifies once the run has finished.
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
		// The event already names the check and its conclusion, and GitHub
		// won't send it again: send the plain notice from the event rather
		// than dropping the failure.
		d.noticeFailedCheckFromEvent(ctx, id, stored, ev)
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
		d.noticeFailedCheckFromEvent(ctx, id, stored, ev, head)
		return
	}
	for _, run := range failedRuns(res) {
		if ev.Kind == "check_run" && run.Name != ev.Title {
			continue
		}
		if err := d.noticeFailedCheck(ctx, id, rv.URL, head, run, requiredKnown(res)); err != nil {
			d.opts.Logger.Warn("github: delivering a failed check notice", "ticket", id, "pr", rv.URL, "check", run.Name, "err", err)
		}
	}
}

// noticeFailedCheckFromEvent sends the plain notice the event itself
// describes, when the forge's reads failed. head is the commit already shown
// current: the stored head, or one the caller validated against the live
// review. Required-ness is unknown: the event doesn't say.
func (d *Daemon) noticeFailedCheckFromEvent(ctx context.Context, id ident.TicketID, stored state.Review, ev *githubhook.Event, head ...string) {
	if len(head) == 0 {
		head = []string{ev.HeadSHA}
		if head[0] == "" {
			head[0] = stored.Head
		}
		// Without the live review, the stored head is all there is: an
		// event about another commit is stale.
		if ev.HeadSHA != "" && stored.Head != "" && !strings.EqualFold(ev.HeadSHA, stored.Head) {
			return
		}
	}
	run := forge.CheckRun{Name: ev.Title, ID: ev.RunID, Conclusion: ev.Body, URL: ev.HTMLURL}
	if err := d.noticeFailedCheck(ctx, id, stored.URL, head[0], run, false); err != nil {
		d.opts.Logger.Warn("github: delivering a failed check notice from the event", "ticket", id, "pr", stored.URL, "check", run.Name, "err", err)
	}
}

// noticeFailedCheck durably dedupes and delivers one failed check notice for
// (prURL, head, run). The dedup key is the run id when the forge gives one,
// so a re-run failing again on the same commit notifies again, while two
// deliveries of the same run do not. If delivery fails the claim is released
// so a later delivery can try again; the notice is never silently dropped.
func (d *Daemon) noticeFailedCheck(ctx context.Context, id ident.TicketID, prURL, head string, run forge.CheckRun, required bool) error {
	if prURL == "" {
		return fmt.Errorf("daemon: failed check notice needs a PR URL")
	}
	claimed, err := d.state.CheckNotices.Claim(ctx, prURL, head, run.Name, run.ID)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	msg := checkFailureNotice(id, prURL, head, run, required)
	path, err := d.agents.NoticeCheckFailure(ctx, id, msg)
	if err != nil {
		if rErr := d.state.CheckNotices.Release(ctx, prURL, head, run.Name, run.ID); rErr != nil {
			d.opts.Logger.Warn("github: releasing a failed check notice claim", "ticket", id, "pr", prURL, "check", run.Name, "err", rErr)
		}
		return err
	}
	d.opts.Logger.Info("github: failed check notice delivered", "ticket", id, "pr", prURL, "head", head, "check", run.Name, "path", path)
	return nil
}

func checkFailureNotice(id ident.TicketID, prURL, head string, run forge.CheckRun, required bool) string {
	what := "check"
	if required {
		what = "required check"
	}
	check := inline(run.Name)
	if run.ID != "" {
		// A re-run on the same commit is a new run: name it, so its notice
		// is not mistaken for a repeat of the first run's.
		check += " (run " + run.ID + ")"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "GitHub event on ticket %s: %s %s failed (%s) on %s at commit %s. %s",
		id, what, check, inline(run.Conclusion), prURL, head, untrusted)
	if !required {
		b.WriteString(" Whether this check is required is unknown.")
	}
	if run.URL != "" {
		b.WriteString("\n" + run.URL)
	}
	return b.String()
}
