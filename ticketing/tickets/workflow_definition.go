package tickets

import (
	"context"
	"fmt"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Effect is work the owner runs after a committed transition, such as
// telling the person something happened.
type Effect string

const (
	EffectTellOwnerPRClosed           Effect = "tell_owner_pr_closed"
	EffectTellUserMergedWithoutReview Effect = "tell_user_merged_without_review"
	EffectStopLiveAgents              Effect = "stop_live_agents"
	EffectCancelChildren              Effect = "cancel_children"
)

type (
	workflowAction     = statechart.Action[Stage, WorkflowEvent, *WorkflowCtx, Effect]
	workflowGuard      = statechart.Guard[Stage, WorkflowEvent, *WorkflowCtx]
	workflowOut        = statechart.Out[Stage, WorkflowEvent, Effect]
	workflowView       = statechart.View[Stage]
	workflowSpec       = statechart.Spec[Stage, WorkflowEventKind, WorkflowEvent, *WorkflowCtx, Effect]
	workflowTransition = statechart.TransitionSpec[Stage, WorkflowEventKind, WorkflowEvent, *WorkflowCtx, Effect]
	workflowState      = statechart.StateSpec[Stage, WorkflowEvent, *WorkflowCtx, Effect]
	workflowDefinition = statechart.Definition[Stage, WorkflowEventKind, WorkflowEvent, *WorkflowCtx, Effect]
)

const workflowRoot Stage = "workflow"

var allEventKinds = []WorkflowEventKind{
	WorkflowEventStartWork, WorkflowEventSubmit, WorkflowEventReviewerStart, WorkflowEventApprove, WorkflowEventRequestChanges,
	WorkflowEventMarkDone, WorkflowEventCancel, WorkflowEventReopen, WorkflowEventPRMerged, WorkflowEventPRHeadMoved, WorkflowEventPRClosed, WorkflowEventAppoint,
	WorkflowEventPROpened, WorkflowEventReviewPrompt, WorkflowEventReviewAbandon, WorkflowEventReviewAgain,
}

// WorkflowDefinition builds the task or epic chart. The two charts share
// the stage names where the stages mean the same thing, and each is its own
// definition so an epic can never take a task-only edge.
func WorkflowDefinition(kind WorkflowKind) (*workflowDefinition, error) {
	switch kind {
	case WorkflowTask:
		return defineWorkflow(WorkflowTask, []Stage{
			StageDevReady, StageDevWorking, StageInReview, StageReviewing, StageChangesRequested,
			StageApproved, StageMerging, StageDone, StageCancelled,
		}, StageDevReady, taskTransitions())
	case WorkflowEpic:
		return defineWorkflow(WorkflowEpic, []Stage{
			StageLeadIntake, StageLeadWorking, StageInReview, StageChangesRequested,
			StageApproved, StageDone, StageCancelled,
		}, StageLeadIntake, epicTransitions())
	default:
		return nil, fmt.Errorf("tickets: unknown workflow kind %q", kind)
	}
}

func defineWorkflow(kind WorkflowKind, stages []Stage, initial Stage, allowed []workflowTransition) (*workflowDefinition, error) {
	states := make([]workflowState, 0, len(stages)+1)
	states = append(states, workflowState{ID: workflowRoot, Type: statechart.Composite, Initial: initial})
	for _, s := range stages {
		states = append(states, workflowState{ID: s, Parent: workflowRoot})
	}
	transitions := completeWorkflow(stages, allowed)
	return statechart.Define(&workflowSpec{Root: workflowRoot, States: states, Transitions: transitions})
}

// completeWorkflow fills every untouched (stage, event) pair with a
// deliberate Ignore and gives every guarded group an Else Ignore, so every
// event is handled and refusals are explicit drops rather than unhandled.
func completeWorkflow(stages []Stage, allowed []workflowTransition) []workflowTransition {
	type key struct {
		from Stage
		on   WorkflowEventKind
	}
	have := map[key]bool{}
	for _, t := range allowed {
		have[key{t.From, t.On}] = true
	}
	out := append([]workflowTransition(nil), allowed...)
	for _, s := range stages {
		for _, ev := range allEventKinds {
			k := key{s, ev}
			if !have[k] {
				out = append(out, workflowTransition{From: s, On: ev, Type: statechart.Ignore})
				continue
			}
			out = append(out, workflowTransition{From: s, On: ev, Else: true, Type: statechart.Ignore})
		}
	}
	return out
}

func tr(from Stage, on WorkflowEventKind, to Stage, g workflowGuard, acts ...workflowAction) workflowTransition {
	return workflowTransition{From: from, On: on, To: to, When: g, Do: acts}
}

func stay(from Stage, on WorkflowEventKind, g workflowGuard, acts ...workflowAction) workflowTransition {
	return workflowTransition{From: from, On: on, Type: statechart.Internal, When: g, Do: acts}
}

func taskTransitions() []workflowTransition {
	var out []workflowTransition
	active := []Stage{
		StageDevReady, StageDevWorking, StageInReview, StageReviewing,
		StageChangesRequested, StageApproved, StageMerging,
	}
	for _, s := range active {
		out = append(out, stay(s, WorkflowEventAppoint, gAppoint(WorkflowTask), aAppoint))
	}
	for _, s := range []Stage{StageDevReady, StageDevWorking, StageInReview, StageReviewing, StageChangesRequested, StageApproved} {
		out = append(out,
			tr(s, WorkflowEventPRMerged, StageMerging, gPRMerged(WorkflowTask, true), aRecordPRMerged),
			stay(s, WorkflowEventPRMerged, gPRMerged(WorkflowTask, false), aRecordPRMerged),
		)
	}
	for _, s := range active {
		out = append(out, tr(s, WorkflowEventMarkDone, StageDone, gMarkDone(WorkflowTask), aMarkDone))
		out = append(out, tr(s, WorkflowEventCancel, StageCancelled, gCancel(WorkflowTask), aCancel(WorkflowTask)))
	}
	for _, s := range []Stage{StageDone, StageCancelled} {
		out = append(out, tr(s, WorkflowEventReopen, StageDevReady, gReopen, aReopen))
	}
	out = append(out,
		tr(StageDevReady, WorkflowEventStartWork, StageDevWorking, gStartWork(WorkflowTask), aStartWorkTask),
		tr(StageChangesRequested, WorkflowEventStartWork, StageDevWorking, gStartWork(WorkflowTask), aStartWorkTask),
	)
	out = append(out, tr(StageDevWorking, WorkflowEventSubmit, StageInReview, gSubmit(WorkflowTask), aSubmitTask))
	out = append(out,
		stay(StageInReview, WorkflowEventReviewPrompt, gReviewPrompt(WorkflowTask), aReviewPrompt),
		stay(StageReviewing, WorkflowEventReviewPrompt, gReviewPrompt(WorkflowTask), aReviewPrompt),
		stay(StageInReview, WorkflowEventReviewAbandon, gReviewAbandon(WorkflowTask), aReviewAbandon),
		stay(StageReviewing, WorkflowEventReviewAbandon, gReviewAbandon(WorkflowTask), aReviewAbandon),
		stay(StageInReview, WorkflowEventReviewAgain, gReviewAgain(WorkflowTask), aReviewAgain),
		stay(StageReviewing, WorkflowEventReviewAgain, gReviewAgain(WorkflowTask), aReviewAgain),
		tr(StageInReview, WorkflowEventReviewerStart, StageReviewing, gReviewerStart, aReviewerStart),
		tr(StageInReview, WorkflowEventApprove, StageApproved, gApprove(WorkflowTask, false), aApprove),
		tr(StageInReview, WorkflowEventApprove, StageMerging, gApprove(WorkflowTask, true), aApprove),
		tr(StageInReview, WorkflowEventRequestChanges, StageChangesRequested, gRequestChanges(WorkflowTask), aRequestChanges),
		tr(StageReviewing, WorkflowEventApprove, StageApproved, gApprove(WorkflowTask, false), aApprove),
		tr(StageReviewing, WorkflowEventApprove, StageMerging, gApprove(WorkflowTask, true), aApprove),
		tr(StageReviewing, WorkflowEventRequestChanges, StageChangesRequested, gRequestChanges(WorkflowTask), aRequestChanges),
	)
	out = append(out,
		tr(StageApproved, WorkflowEventRequestChanges, StageChangesRequested, gRequestChanges(WorkflowTask), aRequestChanges),
		tr(StageApproved, WorkflowEventPRHeadMoved, StageInReview, gPRHeadMoved(WorkflowTask), aMoveHead, aClearApproval),
	)
	for _, s := range []Stage{StageInReview, StageReviewing, StageChangesRequested} {
		out = append(out, stay(s, WorkflowEventPRHeadMoved, gPRHeadMoved(WorkflowTask), aMoveHead))
	}
	for _, s := range []Stage{StageInReview, StageReviewing, StageApproved} {
		out = append(out, tr(s, WorkflowEventPRClosed, StageChangesRequested, gPRClosed(WorkflowTask), aClosePR))
	}
	for _, s := range []Stage{StageInReview, StageReviewing, StageChangesRequested} {
		out = append(out, stay(s, WorkflowEventPROpened, gPROpened(WorkflowTask), aOpenPR))
	}
	for _, s := range []Stage{StageApproved, StageMerging} {
		out = append(out, tr(s, WorkflowEventPROpened, StageInReview, gPROpened(WorkflowTask), aOpenPR))
	}
	return out
}

func epicTransitions() []workflowTransition {
	var out []workflowTransition
	active := []Stage{
		StageLeadIntake, StageLeadWorking, StageInReview, StageChangesRequested,
		StageApproved,
	}
	for _, s := range active {
		out = append(out, stay(s, WorkflowEventAppoint, gAppoint(WorkflowEpic), aAppoint))
		out = append(out, tr(s, WorkflowEventMarkDone, StageDone, gMarkDone(WorkflowEpic), aMarkDone))
		out = append(out, tr(s, WorkflowEventCancel, StageCancelled, gCancel(WorkflowEpic), aCancel(WorkflowEpic)))
	}
	for _, s := range []Stage{StageDone, StageCancelled} {
		out = append(out, tr(s, WorkflowEventReopen, StageLeadIntake, gReopen, aReopen))
	}
	out = append(out,
		tr(StageLeadIntake, WorkflowEventStartWork, StageLeadWorking, gStartWork(WorkflowEpic), aStartWorkEpic),
		tr(StageChangesRequested, WorkflowEventStartWork, StageLeadWorking, gStartWork(WorkflowEpic), aStartWorkEpic),
		tr(StageLeadWorking, WorkflowEventSubmit, StageInReview, gSubmit(WorkflowEpic)),
		tr(StageInReview, WorkflowEventApprove, StageApproved, gApprove(WorkflowEpic, false), aApprove),
		tr(StageInReview, WorkflowEventRequestChanges, StageChangesRequested, gRequestChanges(WorkflowEpic), aRequestChanges),
	)
	return out
}

func g(name string, fn func(*WorkflowCtx, WorkflowEvent, workflowView) bool) workflowGuard {
	return workflowGuard{Name: name, Fn: fn}
}

func a(name string, fn func(*WorkflowCtx, WorkflowEvent, workflowOut)) workflowAction {
	return workflowAction{Name: name, Fn: func(_ context.Context, c *WorkflowCtx, ev WorkflowEvent, out workflowOut) {
		fn(c, ev, out)
	}}
}

func actorAgent(ev WorkflowEvent) (ident.AgentID, bool) {
	a := ev.Caller()
	if a.Kind != ActorAgent || a.Agent == "" {
		return "", false
	}
	return a.Agent, true
}

func actorUser(ev WorkflowEvent) bool   { return ev.Caller().Kind == ActorUser }
func actorSystem(ev WorkflowEvent) bool { return ev.Caller().Kind == ActorSystem }

func stageIn(in workflowView, stages ...Stage) bool {
	for _, s := range stages {
		if in.Is(s) {
			return true
		}
	}
	return false
}

func gStartWork(kind WorkflowKind) workflowGuard {
	return g("start work", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		a, ok := actorAgent(ev)
		if !ok {
			return false
		}
		if kind == WorkflowEpic {
			return stageIn(in, StageLeadIntake, StageChangesRequested) && c.Lead != "" && c.Lead == a
		}
		return stageIn(in, StageDevReady, StageChangesRequested) && c.Dev != "" && c.Dev == a
	})
}

var aStartWorkTask = a("record dev start", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	if a, ok := actorAgent(ev); ok {
		c.Dev = a
		c.addWorker(a)
		c.EverStarted = true
	}
	c.clearReviewRound()
})

var aStartWorkEpic = a("record lead start", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	if a, ok := actorAgent(ev); ok {
		c.Lead = a
	}
})

func gSubmit(kind WorkflowKind) workflowGuard {
	return g("submit", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		a, ok := actorAgent(ev)
		if !ok {
			return false
		}
		if kind == WorkflowEpic {
			return in.Is(StageLeadWorking) && c.Lead != "" && a == c.Lead
		}
		if !in.Is(StageDevWorking) || c.Dev == "" || a != c.Dev {
			return false
		}
		return validSubmit(c, ev.(WorkflowSubmit))
	})
}

func validSubmit(c *WorkflowCtx, e WorkflowSubmit) bool {
	if len(e.PRs) == 0 {
		return e.NoPRReason != "" && !e.ReportedPR && !e.CommitsOnBranch && len(c.PRs) == 0
	}
	if e.NoPRReason != "" {
		return false
	}
	seen := map[string]bool{}
	for _, p := range e.PRs {
		if p.ID == "" || p.Head == "" || seen[p.ID] {
			return false
		}
		seen[p.ID] = true
	}
	return true
}

var aSubmitTask = a("record submitted PRs", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	e := ev.(WorkflowSubmit)
	if a, ok := actorAgent(ev); ok {
		c.addWorker(a)
	}
	c.clearApproval()
	c.clearReviewRound()
	if len(e.PRs) == 0 {
		c.NoPR = true
		c.NoPRReason = e.NoPRReason
		c.PRs = nil
		return
	}
	old := map[string]PullRequest{}
	for _, p := range c.PRs {
		old[p.ID] = p
	}
	next := make([]PullRequest, 0, len(e.PRs))
	seen := map[string]bool{}
	for _, p := range e.PRs {
		np := PullRequest{ID: p.ID, Head: p.Head}
		if was, ok := old[p.ID]; ok && was.Merged {
			np.Merged = true
			np.MergedHead = was.MergedHead
		}
		next = append(next, np)
		seen[p.ID] = true
	}
	for _, was := range c.PRs {
		if was.Merged && !seen[was.ID] {
			next = append(next, was)
		}
	}
	c.NoPR = false
	c.NoPRReason = ""
	c.PRs = next
})

var gReviewerStart = g("reviewer start", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
	a, ok := actorAgent(ev)
	if !ok || !in.Is(StageInReview) || c.Reviewer == "" || c.Reviewer != a {
		return false
	}
	return !c.hasWorker(a) && !c.hasWorker(c.Reviewer)
})

var aReviewerStart = a("record reviewer", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	if a, ok := actorAgent(ev); ok {
		c.Reviewer = a
	}
})

func reviewedMatches(c *WorkflowCtx, ev WorkflowEvent) bool {
	e := ev.(WorkflowApprove)
	if len(c.PRs) == 0 {
		return len(e.Reviewed) == 0
	}
	named := map[string]bool{}
	for id, head := range e.Reviewed {
		i, found := c.findPR(id)
		if !found || head == "" {
			return false
		}
		p := c.PRs[i]
		if p.Merged {
			if head != p.MergedHead && head != p.Head {
				return false
			}
		} else if p.Closed || p.Head == "" || head != p.Head {
			return false
		}
		named[id] = true
	}
	for _, p := range c.PRs {
		if !p.Merged && !p.Closed && !named[p.ID] {
			return false
		}
	}
	return true
}

func openHeadsKnown(prs []PullRequest) bool {
	for _, p := range prs {
		if !p.Merged && !p.Closed && p.Head == "" {
			return false
		}
	}
	return true
}

func gApprove(kind WorkflowKind, merged bool) workflowGuard {
	return g("approve", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		if actorUser(ev) {
			e := ev.(WorkflowApprove)
			if len(c.PRs) > 0 && len(e.Reviewed) == 0 {
				return false
			}
			if len(e.Reviewed) > 0 {
				return allPRsMerged(c.PRs) == merged && reviewedMatches(c, ev)
			}
			return allPRsMerged(c.PRs) == merged
		}
		if kind == WorkflowEpic {
			return false
		}
		a, ok := actorAgent(ev)
		if !ok || !in.Is(StageReviewing) || c.Reviewer == "" || a != c.Reviewer ||
			c.hasWorker(a) || c.hasWorker(c.Reviewer) {
			return false
		}
		return allPRsMerged(c.PRs) == merged && reviewedMatches(c, ev)
	})
}

var aApprove = a("record approved commits", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.clearApproval()
	c.clearReviewRound()
	if len(c.PRs) == 0 {
		return
	}
	c.Approved = make(map[string]string, len(c.PRs))
	for _, p := range c.PRs {
		c.Approved[p.ID] = p.Head
	}
})

func gRequestChanges(kind WorkflowKind) workflowGuard {
	return g("request changes", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		e, _ := ev.(WorkflowRequestChanges)
		if actorUser(ev) {
			if kind == WorkflowEpic {
				return in.Is(StageInReview)
			}
			if stageIn(in, StageInReview, StageReviewing) {
				return true
			}
			return in.Is(StageApproved) && e.Reason != ""
		}
		a, ok := actorAgent(ev)
		if !ok {
			return false
		}
		if kind == WorkflowEpic {
			return false
		}
		if in.Is(StageReviewing) {
			return c.Reviewer != "" && a == c.Reviewer && !c.hasWorker(a) && !c.hasWorker(c.Reviewer)
		}
		return in.Is(StageApproved) && c.Lead != "" && a == c.Lead && e.Reason != ""
	})
}

var aRequestChanges = a("clear approval for changes", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.clearApproval()
	c.clearReviewRound()
})

func gPRHeadMoved(kind WorkflowKind) workflowGuard {
	return g("PR head moved", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) {
			return false
		}
		e := ev.(WorkflowPRHeadMoved)
		if e.PR == "" || e.Head == "" {
			return false
		}
		i, found := c.findPR(e.PR)
		if !found {
			return false
		}
		return !c.PRs[i].Merged && !c.PRs[i].Closed && c.PRs[i].Head != e.Head
	})
}

var aMoveHead = a("record new PR head", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	e := ev.(WorkflowPRHeadMoved)
	if i, found := c.findPR(e.PR); found {
		c.PRs[i].Head = e.Head
	}
	c.clearReviewRound()
})

var aClearApproval = a("clear approval", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.clearApproval()
})

func gPRClosed(kind WorkflowKind) workflowGuard {
	return g("PR closed", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) {
			return false
		}
		e := ev.(WorkflowPRClosed)
		if e.PR == "" {
			return false
		}
		i, found := c.findPR(e.PR)
		return found && !c.PRs[i].Merged && !c.PRs[i].Closed
	})
}

var aClosePR = a("record closed PR", func(c *WorkflowCtx, ev WorkflowEvent, out workflowOut) {
	e := ev.(WorkflowPRClosed)
	if i, found := c.findPR(e.PR); found {
		c.PRs[i].Closed = true
	}
	c.clearApproval()
	c.clearReviewRound()
	out.Emit(EffectTellOwnerPRClosed)
})

func gPROpened(kind WorkflowKind) workflowGuard {
	return g("PR opened", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) {
			return false
		}
		e := ev.(WorkflowPROpened)
		if e.PR == "" || e.Head == "" {
			return false
		}
		_, found := c.findPR(e.PR)
		return !found
	})
}

var aOpenPR = a("record opened PR", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	e := ev.(WorkflowPROpened)
	c.PRs = append(c.PRs, PullRequest{ID: e.PR, Head: e.Head})
	c.clearApproval()
	c.clearReviewRound()
})

func gReviewPrompt(kind WorkflowKind) workflowGuard {
	return g("review prompt", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) {
			return false
		}
		e, ok := ev.(WorkflowReviewPrompt)
		if !ok || e.Agent == "" || e.Count <= 0 || !stageIn(in, StageInReview, StageReviewing) {
			return false
		}
		if c.Reviewer == "" || c.Reviewer != e.Agent {
			return false
		}
		return c.ReviewPromptAgent != e.Agent || e.Count > c.ReviewPrompts
	})
}

var aReviewPrompt = a("record reviewer prompt", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	e := ev.(WorkflowReviewPrompt)
	if c.ReviewPromptAgent != e.Agent {
		c.clearReviewPrompts()
		c.ReviewPromptAgent = e.Agent
	}
	c.ReviewPrompts = e.Count
})

func gReviewAbandon(kind WorkflowKind) workflowGuard {
	return g("review abandon", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) || !stageIn(in, StageInReview, StageReviewing) {
			return false
		}
		if c.ReviewAbandoned || c.ReviewAttempts < ReviewAttemptLimit {
			return false
		}
		return true
	})
}

var aReviewAbandon = a("abandon review after replacements", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.ReviewAbandoned = true
})

func gReviewAgain(kind WorkflowKind) workflowGuard {
	return g("start another review round", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		return kind == WorkflowTask && actorUser(ev) && stageIn(in, StageInReview, StageReviewing) && c.ReviewAbandoned
	})
}

var aReviewAgain = a("open another review round", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.clearReviewRound()
})

func gPRMerged(kind WorkflowKind, all bool) workflowGuard {
	return g("PR merged", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
		if kind != WorkflowTask || !actorSystem(ev) {
			return false
		}
		e := ev.(WorkflowPRMerged)
		if e.PR == "" || e.Head == "" {
			return false
		}
		if i, found := c.findPR(e.PR); found && (c.PRs[i].Merged || c.PRs[i].Closed) {
			return false
		}
		return all == allPRsMergedAfter(c, e.PR)
	})
}

func allPRsMergedAfter(c *WorkflowCtx, merging string) bool {
	if len(c.PRs) == 0 {
		return merging != ""
	}
	for _, p := range c.PRs {
		if p.ID != merging && !p.Merged {
			return false
		}
	}
	return true
}

func allPRsMerged(prs []PullRequest) bool {
	if len(prs) == 0 {
		return false
	}
	for _, p := range prs {
		if !p.Merged {
			return false
		}
	}
	return true
}

var aRecordPRMerged = a("record merged PR", func(c *WorkflowCtx, ev WorkflowEvent, out workflowOut) {
	e := ev.(WorkflowPRMerged)
	reviewed := c.Approved != nil && c.Approved[e.PR] != "" && c.Approved[e.PR] == e.Head
	if i, found := c.findPR(e.PR); found {
		c.PRs[i].Merged = true
		c.PRs[i].MergedHead = e.Head
		c.PRs[i].Head = e.Head
	} else {
		c.PRs = append(c.PRs, PullRequest{ID: e.PR, Head: e.Head, Merged: true, MergedHead: e.Head})
	}
	if !reviewed {
		c.MergedWithoutReview = true
		out.Emit(EffectTellUserMergedWithoutReview)
	}
})

func gMarkDone(kind WorkflowKind) workflowGuard {
	return g("mark done", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		if actorUser(ev) {
			return !(kind == WorkflowEpic && len(c.OpenChildren) > 0)
		}
		if kind == WorkflowEpic {
			return epicLeadDone(c, ev, in)
		}
		return taskAgentDone(c, ev, in)
	})
}

func epicLeadDone(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
	a, ok := actorAgent(ev)
	return ok && in.Is(StageApproved) && c.Lead != "" && a == c.Lead && len(c.OpenChildren) == 0
}

func taskAgentDone(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
	if a, ok := actorAgent(ev); ok && c.Lead != "" && a == c.Lead {
		return leadTaskDone(c, ev, in)
	}
	return actorSystem(ev) && c.Lead == "" && systemTaskDone(c, in)
}

func leadTaskDone(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
	e := ev.(WorkflowMarkDone)
	switch {
	case in.Is(StageDevReady):
		return !c.EverStarted
	case in.Is(StageApproved):
		return c.NoPR && len(c.PRs) == 0
	default:
		return in.Is(StageMerging) && allPRsMerged(c.PRs) && (!c.MergedWithoutReview || e.Reason != "")
	}
}

func systemTaskDone(c *WorkflowCtx, in workflowView) bool {
	if in.Is(StageApproved) {
		return c.NoPR && len(c.PRs) == 0
	}
	return in.Is(StageMerging) && allPRsMerged(c.PRs) && !c.MergedWithoutReview
}

var aMarkDone = a("mark done", func(_ *WorkflowCtx, _ WorkflowEvent, out workflowOut) {
	out.Emit(EffectStopLiveAgents)
})

func gCancel(kind WorkflowKind) workflowGuard {
	return g("cancel", func(c *WorkflowCtx, ev WorkflowEvent, in workflowView) bool {
		e, _ := ev.(WorkflowCancel)
		if actorUser(ev) {
			if kind == WorkflowEpic && len(c.OpenChildren) > 0 && !e.WithChildren {
				return false
			}
			return true
		}
		if kind == WorkflowEpic {
			return false
		}
		a, ok := actorAgent(ev)
		if !ok {
			return false
		}
		if c.Dev != "" && a == c.Dev && stageIn(in, StageDevWorking, StageChangesRequested) {
			return true
		}
		return c.Lead != "" && a == c.Lead &&
			stageIn(in, StageDevReady, StageDevWorking, StageInReview, StageReviewing, StageChangesRequested, StageApproved)
	})
}

func aCancel(kind WorkflowKind) workflowAction {
	return a("cancel", func(c *WorkflowCtx, ev WorkflowEvent, out workflowOut) {
		if kind == WorkflowEpic {
			if e, ok := ev.(WorkflowCancel); ok && e.WithChildren {
				if len(c.OpenChildren) > 0 {
					out.Emit(EffectCancelChildren)
				}
				c.OpenChildren = nil
			}
		}
		if a, ok := actorAgent(ev); ok && a == c.Dev {
			c.addWorker(a)
		}
		out.Emit(EffectStopLiveAgents)
	})
}

var gReopen = g("reopen", func(_ *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
	return actorUser(ev)
})

var aReopen = a("start a new round", func(c *WorkflowCtx, _ WorkflowEvent, _ workflowOut) {
	c.Reviewer = ""
	c.PRs = nil
	c.clearApproval()
	c.clearReviewRound()
	c.NoPR = false
	c.NoPRReason = ""
	c.MergedWithoutReview = false
})

func gAppoint(kind WorkflowKind) workflowGuard {
	return g("appoint successor", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowView) bool {
		if !actorSystem(ev) {
			return false
		}
		e := ev.(WorkflowAppoint)
		if e.Agent == "" {
			return false
		}
		switch e.Role {
		case RoleLead:
			return true
		case RoleDev:
			return kind == WorkflowTask
		case RoleReviewer:
			if kind != WorkflowTask || c.hasWorker(e.Agent) {
				return false
			}
			if c.Reviewer == e.Agent {
				return true
			}
			return !c.ReviewAbandoned && c.ReviewAttempts < ReviewAttemptLimit
		default:
			return false
		}
	})
}

var aAppoint = a("record successor", func(c *WorkflowCtx, ev WorkflowEvent, _ workflowOut) {
	e := ev.(WorkflowAppoint)
	switch e.Role {
	case RoleLead:
		c.Lead = e.Agent
	case RoleDev:
		if c.Dev != "" {
			c.addWorker(c.Dev)
		}
		c.Dev = e.Agent
		c.addWorker(e.Agent)
	case RoleReviewer:
		if c.Reviewer != e.Agent {
			c.clearReviewPrompts()
			c.ReviewAttempts++
		}
		c.Reviewer = e.Agent
	}
})
