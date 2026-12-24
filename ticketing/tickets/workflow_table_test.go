package tickets

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-statechart"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

type tableRow struct {
	Chart, Event, Who, Condition string
	Stage, Result                Stage
}

type dropRecorder struct {
	drops []statechart.Drop[Stage, WorkflowEvent]
}

func (d *dropRecorder) Microstep(*statechart.Microstep[Stage, WorkflowEvent]) {}
func (d *dropRecorder) Dropped(drop *statechart.Drop[Stage, WorkflowEvent]) {
	d.drops = append(d.drops, *drop)
}

type fired struct {
	stage   Stage
	ctx     *WorkflowCtx
	effects []Effect
	dropped bool
}

func docRows(t *testing.T) []tableRow {
	t.Helper()
	raw, err := os.ReadFile("../docs/workflow_statechart.md")
	require.NoError(t, err)
	var rows []tableRow
	inTable := false
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "|") {
			if inTable {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cells[0] == "Chart" {
			inTable = true
			continue
		}
		if inTable && len(cells) == 6 && cells[0] != "---" {
			rows = append(rows, tableRow{cells[0], cells[2], cells[3], cells[4], Stage(cells[1]), Stage(cells[5])})
		}
	}
	require.NotEmpty(t, rows)
	return rows
}

func eventKindOf(name string) WorkflowEventKind {
	for _, k := range allEventKinds {
		if k.String() == name {
			return k
		}
	}
	return 0
}

func baseCase(chart WorkflowKind) *WorkflowCtx {
	if chart == WorkflowEpic {
		return epicBase()
	}
	return taskBase()
}

func tokens(cond string) map[string]bool {
	out := map[string]bool{}
	if cond == "-" {
		return out
	}
	for _, tok := range strings.Split(cond, ",") {
		out[strings.TrimSpace(tok)] = true
	}
	return out
}

func applyCondition(t *testing.T, event, cond string, ctx *WorkflowCtx, who string) (*WorkflowCtx, WorkflowEvent) {
	t.Helper()
	tok := tokens(cond)
	for name, fn := range map[string]func(*WorkflowCtx){
		"never_started":          func(c *WorkflowCtx) { c.EverStarted = false },
		"no_lead":                func(c *WorkflowCtx) { c.Lead = "" },
		"no_open_children":       func(c *WorkflowCtx) { c.OpenChildren = nil },
		"open_children":          func(c *WorkflowCtx) { c.OpenChildren = []ident.TicketID{"t1"} },
		"no_pr":                  func(c *WorkflowCtx) { c.NoPR, c.NoPRReason, c.PRs, c.Approved = true, "no PR needed", nil, nil },
		"prs":                    func(c *WorkflowCtx) { c.NoPR, c.NoPRReason = false, "" },
		"pr_known":               func(c *WorkflowCtx) { c.PRs = []PullRequest{{ID: "pr1", Head: "h1"}} },
		"approved":               func(c *WorkflowCtx) { c.Approved = map[string]string{"pr1": "h1"} },
		"approved_merge":         func(c *WorkflowCtx) { c.Approved = map[string]string{"pr1": "h1"} },
		"approved_head_mismatch": func(c *WorkflowCtx) { c.Approved = map[string]string{"pr1": "old"} },
		"hand_merge":             func(c *WorkflowCtx) { c.Approved = nil },
		"merged": func(c *WorkflowCtx) {
			c.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
			c.Approved = map[string]string{"pr1": "h1"}
		},
		"merged_without_review": func(c *WorkflowCtx) {
			c.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
			c.Approved, c.MergedWithoutReview = nil, true
		},
		"partial_merge": func(c *WorkflowCtx) {
			c.PRs = []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}
			c.Approved = map[string]string{"pr1": "h1", "pr2": "h2"}
		},
		"all_merged": func(c *WorkflowCtx) {
			c.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
		},
		"review_abandon": func(c *WorkflowCtx) { c.ReviewAttempts = ReviewAttemptLimit },
		"review_again":   func(c *WorkflowCtx) { c.ReviewAttempts = ReviewAttemptLimit; c.ReviewAbandoned = true },
	} {
		if tok[name] {
			fn(ctx)
			delete(tok, name)
		}
	}
	delete(tok, "reason")
	delete(tok, "review_prompt")
	delete(tok, "review_abandon")
	delete(tok, "review_again")
	delete(tok, "review_open")
	delete(tok, "head_matches")
	delete(tok, "pr_new")
	delete(tok, "not_worker")
	delete(tok, "not_all_merged")
	withChildren, roleLead, roleReviewer := tok["with_children"], tok["role_lead"], tok["role_reviewer"]
	delete(tok, "with_children")
	delete(tok, "role_dev")
	delete(tok, "role_lead")
	delete(tok, "role_reviewer")
	require.Empty(t, tok, "unknown condition in %q", cond)

	base := WorkflowEventBase{Who: actorFor(who)}
	switch event {
	case "start_work":
		return ctx, WorkflowStartWork{base}
	case "submit":
		if tokens(cond)["prs"] {
			return ctx, WorkflowSubmit{WorkflowEventBase: base, PRs: []PullRequest{{ID: "pr1", Head: "h1"}}}
		}
		return ctx, submitNoPR(who, "no PR needed", false, false)
	case "reviewer_start":
		return ctx, WorkflowReviewerStart{base}
	case "approve":
		e := WorkflowApprove{WorkflowEventBase: base}
		if len(ctx.PRs) > 0 {
			e.Reviewed = map[string]string{}
			for _, p := range ctx.PRs {
				e.Reviewed[p.ID] = p.Head
			}
		}
		return ctx, e
	case "request_changes":
		return ctx, changes(who, "why")
	case "mark_done":
		return ctx, done(who, "why")
	case "cancel":
		return ctx, cancel(who, withChildren)
	case "reopen":
		return ctx, reopen(who)
	case "pr_merged":
		return ctx, merged("pr1", "h1")
	case "pr_head_moved":
		return ctx, moved("pr1", "h2")
	case "pr_closed":
		return ctx, closed("pr1")
	case "pr_opened":
		return ctx, WorkflowPROpened{WorkflowEventBase: base, PR: "pr2", Head: "h2"}
	case "review_abandon":
		return ctx, WorkflowReviewAbandon{base}
	case "review_again":
		return ctx, WorkflowReviewAgain{base}
	case "review_prompt":
		agent := ident.AgentID("rev1")
		if roleReviewer {
			agent = "rev2"
		}
		return ctx, WorkflowReviewPrompt{WorkflowEventBase: base, Agent: agent, Count: 1}
	case "appoint":
		if roleLead {
			return ctx, appoint(RoleLead, "lead2")
		}
		if roleReviewer {
			return ctx, appoint(RoleReviewer, "rev2")
		}
		return ctx, appoint(RoleDev, "dev2")
	default:
		t.Fatalf("unknown event token %q", event)
		return ctx, nil
	}
}

func TestTheTableIsTheWholeChart(t *testing.T) {
	for _, row := range docRows(t) {
		kind := WorkflowKind(row.Chart)
		for _, who := range strings.Split(row.Who, ",") {
			who = strings.TrimSpace(who)
			require.NotEmpty(t, eventKindOf(row.Event), "row %+v has unknown event", row)
			for _, cond := range strings.Split(row.Condition, "/") {
				ctx, ev := applyCondition(t, row.Event, cond, baseCase(kind), who)
				got := machineAt(t, kind, row.Stage, ctx).fire(t, ev)
				assert.False(t, got.dropped, "row %+v (%s, %s) was refused", row, who, cond)
				assert.Equal(t, row.Result, got.stage, "row %+v (%s, %s)", row, who, cond)
			}
		}
	}
}

func eventForKind(chart WorkflowKind, kind WorkflowEventKind, who string) WorkflowEvent {
	switch kind {
	case WorkflowEventSubmit:
		return submitPRs(who, PullRequest{ID: "pr1", Head: "h1"})
	case WorkflowEventApprove:
		return approve(who, map[string]string{"pr1": "h1"})
	case WorkflowEventRequestChanges:
		return changes(who, "why")
	case WorkflowEventMarkDone:
		return done(who, "why")
	case WorkflowEventCancel:
		return cancel(who, true)
	case WorkflowEventPRMerged:
		return WorkflowPRMerged{WorkflowEventBase: base(who), PR: "pr1", Head: "h1"}
	case WorkflowEventPRHeadMoved:
		return WorkflowPRHeadMoved{WorkflowEventBase: base(who), PR: "pr1", Head: "h2"}
	case WorkflowEventPRClosed:
		return WorkflowPRClosed{WorkflowEventBase: base(who), PR: "pr1"}
	case WorkflowEventPROpened:
		return WorkflowPROpened{WorkflowEventBase: base(who), PR: "pr2", Head: "h2"}
	case WorkflowEventReviewPrompt:
		return WorkflowReviewPrompt{WorkflowEventBase: base(who), Agent: "rev1", Count: 1}
	case WorkflowEventReviewAbandon:
		return WorkflowReviewAbandon{WorkflowEventBase: base(who)}
	case WorkflowEventReviewAgain:
		return WorkflowReviewAgain{WorkflowEventBase: base(who)}
	case WorkflowEventAppoint:
		role := RoleDev
		if chart == WorkflowEpic {
			role = RoleLead
		}
		return WorkflowAppoint{WorkflowEventBase: base(who), Role: role, Agent: "lead2"}
	case WorkflowEventStartWork:
		return startEv(who)
	case WorkflowEventReviewerStart:
		return revStart(who)
	case WorkflowEventReopen:
		return reopen(who)
	default:
		panic("unknown event kind")
	}
}

func contextVariants(chart WorkflowKind) []*WorkflowCtx {
	if chart == WorkflowEpic {
		base, noLead, open := epicBase(), epicBase(), epicBase()
		noLead.Lead = ""
		open.OpenChildren = []ident.TicketID{"t1"}
		return []*WorkflowCtx{base, noLead, open}
	}
	base := taskBase()
	neverStarted := base.Clone()
	neverStarted.EverStarted = false
	noLead := base.Clone()
	noLead.Lead = ""
	noPR := base.Clone()
	noPR.PRs, noPR.NoPR, noPR.NoPRReason = nil, true, "no PR needed"
	mergedCtx := base.Clone()
	mergedCtx.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
	mergedCtx.Approved = map[string]string{"pr1": "h1"}
	unreviewed := mergedCtx.Clone()
	unreviewed.Approved, unreviewed.MergedWithoutReview = nil, true
	unreviewedNoLead := unreviewed.Clone()
	unreviewedNoLead.Lead = ""
	open := base.Clone()
	open.OpenChildren = []ident.TicketID{"t1"}
	twoPRs := base.Clone()
	twoPRs.PRs = []PullRequest{{ID: "pr1", Head: "h1"}, {ID: "pr2", Head: "h2"}}
	reviewerWorker := base.Clone()
	reviewerWorker.Workers = []ident.AgentID{"dev1", "rev1"}
	spent := base.Clone()
	spent.ReviewAttempts = ReviewAttemptLimit
	abandoned := base.Clone()
	abandoned.ReviewAttempts = ReviewAttemptLimit
	abandoned.ReviewAbandoned = true
	return []*WorkflowCtx{base, neverStarted, noLead, noPR, mergedCtx, unreviewed, unreviewedNoLead, open, twoPRs, reviewerWorker, spent, abandoned}
}

type scenario struct {
	name  string
	stage Stage
	ctx   *WorkflowCtx
	ev    WorkflowEvent
	chart WorkflowKind
	who   string
}

func hasWorker(c *WorkflowCtx, id ident.AgentID) bool {
	for _, w := range c.Workers {
		if w == id {
			return true
		}
	}
	return false
}

func allMergedTest(prs []PullRequest) bool {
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

func mergedAfterTest(prs []PullRequest, merging string) bool {
	if len(prs) == 0 {
		return merging != ""
	}
	for _, p := range prs {
		if p.ID != merging && !p.Merged {
			return false
		}
	}
	return true
}

func commitsMatchTest(c *WorkflowCtx, reviewed map[string]string) bool {
	if len(c.PRs) == 0 {
		return len(reviewed) == 0
	}
	named := map[string]bool{}
	for id, head := range reviewed {
		var found *PullRequest
		for i := range c.PRs {
			if c.PRs[i].ID == id {
				found = &c.PRs[i]
				break
			}
		}
		if found == nil || head == "" {
			return false
		}
		if found.Merged {
			if head != found.MergedHead && head != found.Head {
				return false
			}
		} else if found.Closed || found.Head == "" || head != found.Head {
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

func callerValid(who string, c *WorkflowCtx) bool {
	switch who {
	case "user", "system":
		return true
	case "dev":
		return c.Dev == "dev1"
	case "reviewer":
		return c.Reviewer == "rev1" && !hasWorker(c, "rev1")
	case "lead":
		return c.Lead == "lead1"
	default:
		return false
	}
}

func conditionToken(tok string, c *WorkflowCtx, ev WorkflowEvent) bool {
	switch tok {
	case "-":
		return true
	case "never_started":
		return !c.EverStarted
	case "no_lead":
		return c.Lead == ""
	case "no_open_children":
		return len(c.OpenChildren) == 0
	case "open_children":
		return len(c.OpenChildren) > 0
	case "with_children":
		e, ok := ev.(WorkflowCancel)
		return ok && e.WithChildren
	case "no_pr":
		if e, ok := ev.(WorkflowSubmit); ok {
			return len(e.PRs) == 0 && e.NoPRReason != "" && !e.ReportedPR && !e.CommitsOnBranch && len(c.PRs) == 0
		}
		return c.NoPR && len(c.PRs) == 0
	case "prs":
		e, ok := ev.(WorkflowSubmit)
		if !ok || len(e.PRs) == 0 || e.NoPRReason != "" {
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
	case "pr_new":
		e, ok := ev.(WorkflowPROpened)
		if !ok || e.PR == "" || e.Head == "" {
			return false
		}
		for _, p := range c.PRs {
			if p.ID == e.PR {
				return false
			}
		}
		return true
	case "pr_known":
		switch e := ev.(type) {
		case WorkflowPRHeadMoved:
			if e.PR == "" || e.Head == "" {
				return false
			}
			for _, p := range c.PRs {
				if p.ID == e.PR {
					return !p.Merged && !p.Closed && p.Head != e.Head
				}
			}
		case WorkflowPRClosed:
			for _, p := range c.PRs {
				if p.ID == e.PR {
					return !p.Merged && !p.Closed
				}
			}
		}
		return false
	case "all_merged":
		return allMergedTest(c.PRs)
	case "not_all_merged":
		return !allMergedTest(c.PRs)
	case "approved":
		return true
	case "merged":
		return allMergedTest(c.PRs) && !c.MergedWithoutReview
	case "merged_without_review":
		return allMergedTest(c.PRs) && c.MergedWithoutReview
	case "reason":
		switch e := ev.(type) {
		case WorkflowRequestChanges:
			return e.Reason != ""
		case WorkflowMarkDone:
			return e.Reason != ""
		}
		return false
	case "head_matches":
		e, ok := ev.(WorkflowApprove)
		if !ok {
			return false
		}
		if e.Caller().Kind == ActorUser && len(e.Reviewed) == 0 {
			return true
		}
		return commitsMatchTest(c, e.Reviewed)
	case "review_prompt":
		e, ok := ev.(WorkflowReviewPrompt)
		return ok && e.Agent != "" && e.Count > 0 && c.Reviewer == e.Agent &&
			(c.ReviewPromptAgent != e.Agent || e.Count > c.ReviewPrompts)
	case "review_abandon":
		_, ok := ev.(WorkflowReviewAbandon)
		return ok && !c.ReviewAbandoned && c.ReviewAttempts >= ReviewAttemptLimit
	case "review_again":
		_, ok := ev.(WorkflowReviewAgain)
		return ok && c.ReviewAbandoned
	case "review_open":
		return !c.ReviewAbandoned && c.ReviewAttempts < ReviewAttemptLimit
	case "role_dev", "role_lead", "role_reviewer":
		e, ok := ev.(WorkflowAppoint)
		want := map[string]Role{"role_dev": RoleDev, "role_lead": RoleLead, "role_reviewer": RoleReviewer}[tok]
		return ok && e.Role == want
	case "not_worker":
		e, ok := ev.(WorkflowAppoint)
		return ok && !hasWorker(c, e.Agent)
	case "approved_merge", "hand_merge", "approved_head_mismatch", "partial_merge":
		e, ok := ev.(WorkflowPRMerged)
		if !ok || e.PR == "" || e.Head == "" {
			return false
		}
		for _, p := range c.PRs {
			if p.ID == e.PR && (p.Merged || p.Closed) {
				return false
			}
		}
		if !mergedAfterTest(c.PRs, e.PR) {
			return tok == "partial_merge"
		}
		if tok == "partial_merge" {
			return false
		}
		match := c.Approved != nil && c.Approved[e.PR] != "" && c.Approved[e.PR] == e.Head
		entry := c.Approved != nil && c.Approved[e.PR] != ""
		switch tok {
		case "approved_merge":
			return match
		case "hand_merge":
			return !match
		default: // approved_head_mismatch
			return entry && !match
		}
	default:
		panic("unknown condition token " + tok)
	}
}

func rowApplies(row tableRow, alt, who string, c *WorkflowCtx, ev WorkflowEvent) bool {
	if !callerValid(who, c) {
		return false
	}
	for _, tokName := range strings.Split(alt, ",") {
		if !conditionToken(strings.TrimSpace(tokName), c, ev) {
			return false
		}
	}
	return true
}

func expectedFromTable(rows []tableRow, chart WorkflowKind, stage Stage, who string, c *WorkflowCtx, ev WorkflowEvent) (bool, Stage) {
	event := ev.Kind().String()
	dropped := true
	var result Stage
	for _, row := range rows {
		if row.Chart != string(chart) || row.Stage != stage || row.Event != event {
			continue
		}
		if !strings.Contains(","+strings.ReplaceAll(row.Who, " ", "")+",", ","+who+",") {
			continue
		}
		for _, alt := range strings.Split(row.Condition, "/") {
			if rowApplies(row, alt, who, c, ev) {
				if !dropped && row.Result != result {
					panic("table has conflicting rows for " + row.Chart + " " + string(row.Stage) + " " + event)
				}
				dropped = false
				result = row.Result
			}
		}
	}
	return dropped, result
}

func expectedEffects(c *WorkflowCtx, ev WorkflowEvent) []Effect {
	var out []Effect
	switch e := ev.(type) {
	case WorkflowMarkDone:
		out = append(out, EffectStopLiveAgents)
	case WorkflowCancel:
		out = append(out, EffectStopLiveAgents)
		if c.Kind == WorkflowEpic && len(c.OpenChildren) > 0 && e.WithChildren {
			out = append(out, EffectCancelChildren)
		}
	case WorkflowPRClosed:
		out = append(out, EffectTellOwnerPRClosed)
	case WorkflowPRMerged:
		if c.Approved == nil || c.Approved[e.PR] == "" || c.Approved[e.PR] != e.Head {
			out = append(out, EffectTellUserMergedWithoutReview)
		}
	}
	return out
}

func checkScenario(t *testing.T, rows []tableRow, sc scenario) {
	t.Helper()
	kind := sc.chart
	before := sc.ctx.Clone()
	wantDrop, wantStage := expectedFromTable(rows, kind, sc.stage, sc.who, before, sc.ev)
	got := machineAt(t, kind, sc.stage, before).fire(t, sc.ev)
	if wantDrop {
		assert.True(t, got.dropped, "%s: expected refusal", sc.name)
		assert.Empty(t, got.effects, "%s: refused effects", sc.name)
		return
	}
	require.False(t, got.dropped, "%s: expected %s", sc.name, wantStage)
	assert.Equal(t, wantStage, got.stage, "%s", sc.name)
	assert.ElementsMatch(t, expectedEffects(before, sc.ev), got.effects, "%s", sc.name)
}

func breakScenario(tokName string, c *WorkflowCtx, ev WorkflowEvent) (*WorkflowCtx, WorkflowEvent) {
	switch tokName {
	case "never_started":
		c.EverStarted = true
	case "no_lead":
		c.Lead = "lead1"
	case "no_open_children":
		c.OpenChildren = []ident.TicketID{"t1"}
	case "open_children":
		c.OpenChildren = nil
	case "with_children":
		e := ev.(WorkflowCancel)
		e.WithChildren = false
		ev = e
	case "no_pr":
		if e, ok := ev.(WorkflowSubmit); ok {
			e.ReportedPR = true
			ev = e
		} else {
			c.NoPR = false
			c.PRs = []PullRequest{{ID: "pr1", Head: "h1"}}
		}
	case "prs":
		e := ev.(WorkflowSubmit)
		e.PRs = nil
		e.NoPRReason = ""
		ev = e
	case "pr_known":
		c.PRs = nil
	case "all_merged":
		for i := range c.PRs {
			c.PRs[i].Merged = false
			c.PRs[i].MergedHead = ""
		}
	case "not_all_merged":
		c.PRs = []PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "h1"}}
	case "merged":
		c.MergedWithoutReview = true
	case "merged_without_review":
		c.MergedWithoutReview = false
	case "reason":
		switch e := ev.(type) {
		case WorkflowRequestChanges:
			e.Reason = ""
			ev = e
		case WorkflowMarkDone:
			e.Reason = ""
			ev = e
		}
	case "head_matches":
		e := ev.(WorkflowApprove)
		if len(c.PRs) > 0 {
			e.Reviewed = map[string]string{"pr1": "moved"}
		} else {
			e.Reviewed = map[string]string{"ghost": "x"}
		}
		ev = e
	case "role_dev", "role_lead", "role_reviewer":
		e := ev.(WorkflowAppoint)
		if e.Role == RoleLead {
			e.Role = RoleDev
		} else {
			e.Role = RoleLead
		}
		ev = e
	case "not_worker":
		e := ev.(WorkflowAppoint)
		c.Workers = append(c.Workers, e.Agent)
	case "pr_new":
		c.PRs = append(c.PRs, PullRequest{ID: "pr2", Head: "h2"})
	case "review_prompt":
		e := ev.(WorkflowReviewPrompt)
		e.Count = 0
		ev = e
	case "review_abandon":
		c.ReviewAttempts = 0
	case "review_again":
		c.ReviewAbandoned = false
	case "review_open":
		c.ReviewAbandoned = true
	case "approved_merge", "hand_merge", "approved_head_mismatch", "partial_merge", "approved":
		return nil, nil
	}
	return c, ev
}

func TestTableConditionsAndCallersExhaustively(t *testing.T) {
	rows := docRows(t)
	var scenarios []scenario
	// Every documented row passes.
	for _, row := range rows {
		kind := WorkflowKind(row.Chart)
		for _, who := range strings.Split(row.Who, ",") {
			who = strings.TrimSpace(who)
			for _, alt := range strings.Split(row.Condition, "/") {
				ctx, ev := applyCondition(t, row.Event, alt, baseCase(kind), who)
				scenarios = append(scenarios, scenario{row.Chart + " " + string(row.Stage) + " " + row.Event + " " + who + " " + alt, row.Stage, ctx, ev, kind, who})
				for _, tokName := range strings.Split(alt, ",") {
					tokName = strings.TrimSpace(tokName)
					bc, bev := breakScenario(tokName, ctx.Clone(), ev)
					if bc == nil {
						continue
					}
					scenarios = append(scenarios, scenario{row.Chart + " " + string(row.Stage) + " " + row.Event + " " + who + " broken " + tokName, row.Stage, bc, bev, kind, who})
				}
			}
		}
	}
	// Every caller/stage/event combination against representative contexts.
	stages := map[WorkflowKind][]Stage{
		WorkflowTask: {StageDevReady, StageDevWorking, StageInReview, StageReviewing, StageChangesRequested, StageApproved, StageMerging, StageDone, StageCancelled},
		WorkflowEpic: {StageLeadIntake, StageLeadWorking, StageInReview, StageChangesRequested, StageApproved, StageDone, StageCancelled},
	}
	whos := []string{"user", "system", "dev", "reviewer", "lead", "other"}
	for chart, chartStages := range stages {
		kind := WorkflowKind(chart)
		variants := contextVariants(kind)
		extra := baseCase(kind).Clone()
		if kind == WorkflowTask {
			extra.Dev = "dev2"
			extra.Reviewer = "rev2"
		} else {
			extra.Lead = ""
		}
		variants = append(variants, extra)
		for _, stage := range chartStages {
			for _, event := range allEventKinds {
				for _, who := range whos {
					for _, ctx := range variants {
						ev := eventForKind(kind, event, who)
						scenarios = append(scenarios, scenario{fmt.Sprintf("%s %s %s by %s ctx=%+v", chart, stage, event, who, ctx), stage, ctx.Clone(), ev, kind, who})
					}
				}
			}
		}
	}
	for _, sc := range scenarios {
		checkScenario(t, rows, sc)
	}
}
