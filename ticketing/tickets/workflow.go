package tickets

import (
	"maps"
	"slices"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// WorkflowKind names the chart a ticket follows.
type WorkflowKind string

const (
	WorkflowTask WorkflowKind = "task"
	WorkflowEpic WorkflowKind = "epic"
)

// Stage is a state in the team workflow chart. The values keep the names
// slop-bot already uses so existing tickets carry over without a translation.
type Stage string

const (
	StageDevReady         Stage = "dev_ready"
	StageDevWorking       Stage = "dev_working"
	StageInReview         Stage = "in_review"
	StageReviewing        Stage = "reviewing"
	StageChangesRequested Stage = "changes_requested"
	StageApproved         Stage = "approved"
	StageMerging          Stage = "merging"
	StageLeadIntake       Stage = "lead_intake"
	StageLeadWorking      Stage = "lead_working"
	StageDone             Stage = "done"
	StageCancelled        Stage = "cancelled"
)

// Role names the job a recording identifies an agent with.
type Role string

const (
	RoleLead     Role = "lead"
	RoleDev      Role = "dev"
	RoleReviewer Role = "reviewer"
)

// ActorKind says who is acting on a workflow event.
type ActorKind uint8

const (
	ActorUnknown ActorKind = iota
	ActorUser
	ActorAgent
	ActorSystem
)

// Actor is the person, agent or system reporting a workflow event. An agent
// is only an opaque id here; the caller has already proved who it is.
type Actor struct {
	Kind  ActorKind
	Agent ident.AgentID
}

// PullRequest is one PR's slice of a ticket's work. Head is the commit
// slop-bot last reported for it; MergedHead is the commit that was merged.
type PullRequest struct {
	ID         string `json:"id"`
	Head       string `json:"head,omitempty"`
	Merged     bool   `json:"merged,omitempty"`
	MergedHead string `json:"merged_head,omitempty"`
	Closed     bool   `json:"closed,omitempty"`
}

// WorkflowCtx is the chart's persisted context: the recorded role owners,
// the worker set, the PRs and approvals, and the facts a refusal depends on.
type WorkflowCtx struct {
	Kind                WorkflowKind      `json:"kind"`
	Lead                ident.AgentID     `json:"lead,omitempty"`
	Dev                 ident.AgentID     `json:"dev,omitempty"`
	Reviewer            ident.AgentID     `json:"reviewer,omitempty"`
	Workers             []ident.AgentID   `json:"workers,omitempty"`
	EverStarted         bool              `json:"ever_started,omitempty"`
	PRs                 []PullRequest     `json:"prs,omitempty"`
	Approved            map[string]string `json:"approved,omitempty"`
	NoPR                bool              `json:"no_pr,omitempty"`
	NoPRReason          string            `json:"no_pr_reason,omitempty"`
	MergedWithoutReview bool              `json:"merged_without_review,omitempty"`
	OpenChildren        []ident.TicketID  `json:"open_children,omitempty"`
	ReviewPrompts       int               `json:"review_prompts,omitempty"`
	ReviewPromptAgent   ident.AgentID     `json:"review_prompt_agent,omitempty"`
	ReviewAttempts      int               `json:"review_attempts,omitempty"`
	ReviewAbandoned     bool              `json:"review_abandoned,omitempty"`
}

// ReviewAttemptLimit is the most reviewer agents one review round may use:
// the first reviewer and one fresh replacement.
const ReviewAttemptLimit = 2

// Clone deep-copies the context for go-statechart's commit protocol.
func (c *WorkflowCtx) Clone() *WorkflowCtx {
	if c == nil {
		return &WorkflowCtx{}
	}
	d := *c
	d.Workers = slices.Clone(c.Workers)
	d.PRs = slices.Clone(c.PRs)
	d.Approved = maps.Clone(c.Approved)
	d.OpenChildren = slices.Clone(c.OpenChildren)
	return &d
}

func (c *WorkflowCtx) hasWorker(id ident.AgentID) bool {
	return id != "" && slices.Contains(c.Workers, id)
}

func (c *WorkflowCtx) addWorker(id ident.AgentID) {
	if id == "" || slices.Contains(c.Workers, id) {
		return
	}
	c.Workers = append(c.Workers, id)
}

func (c *WorkflowCtx) findPR(id string) (int, bool) {
	for i := range c.PRs {
		if c.PRs[i].ID == id {
			return i, true
		}
	}
	return -1, false
}

func (c *WorkflowCtx) clearApproval() {
	c.Approved = nil
}

func (c *WorkflowCtx) clearReviewPrompts() {
	c.ReviewPrompts = 0
	c.ReviewPromptAgent = ""
}

func (c *WorkflowCtx) clearReviewRound() {
	c.clearReviewPrompts()
	c.ReviewAttempts = 0
	c.ReviewAbandoned = false
}
