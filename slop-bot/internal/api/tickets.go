package api

import "time"

// Principal is who did something, as the CLI shows it.
type Principal struct {
	// Kind is "user" or "agent".
	Kind   string `json:"kind"`
	Agent  string `json:"agent,omitempty"`
	Ticket string `json:"ticket,omitempty"`
}

// AgentSpec is a ticket's harness, model and effort.
type AgentSpec struct {
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// AgentSpecChange is an edit to a ticket's AgentSpec: only the fields given
// change, so setting one doesn't blank the others. An empty string given
// clears the field back to the configured default.
type AgentSpecChange struct {
	Harness *string `json:"harness,omitempty"`
	Model   *string `json:"model,omitempty"`
	Effort  *string `json:"effort,omitempty"`
}

// TicketRef is the other end of a blocker.
type TicketRef struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// Comment is one comment.
type Comment struct {
	ID        string    `json:"id"`
	Author    Principal `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// BlockerEdge is one blocker edge.
type BlockerEdge struct {
	Ticket  TicketRef `json:"ticket"`
	AddedBy Principal `json:"added_by"`
}

// Ticket is a ticket as the CLI sees it.
type Ticket struct {
	// Browser projections only. The CLI wire format stays unchanged.
	Version      string      `json:"-"`
	Discussion   string      `json:"-"`
	ID           string      `json:"id"`
	Title        string      `json:"title"`
	Body         string      `json:"body,omitempty"`
	Status       string      `json:"status"`
	Assignee     string      `json:"assignee,omitempty"`
	BlockedBy    []TicketRef `json:"blocked_by,omitempty"`
	Agent        AgentSpec   `json:"agent"`
	AutoMerge    bool        `json:"auto_merge"`
	Urgent       bool        `json:"urgent"`
	UrgentReason string      `json:"urgent_reason,omitempty"`
	Background   bool        `json:"background"`
	// PutOff is the user's "not now" to an agent-filed ticket, and
	// PutOffReason why, when they said.
	PutOff       bool   `json:"put_off,omitempty"`
	PutOffReason string `json:"put_off_reason,omitempty"`
	// Needs are the labels a host must provide to work the ticket.
	Needs []string `json:"needs,omitempty"`
	// UnmetNeeds is set when this host lacks some and no machine works the
	// ticket: why it won't start here.
	UnmetNeeds string `json:"unmet_needs,omitempty"`
	// OutgrewHost is set when this host works the ticket and lacks something
	// it has come to need: what. Its agent carries on here.
	OutgrewHost string `json:"outgrew_host,omitempty"`
	// WorkedOn is the other host that works the ticket, where hosts share
	// them: its agent is there.
	WorkedOn  string    `json:"worked_on,omitempty"`
	CreatedBy Principal `json:"created_by"`
	Parent    string    `json:"parent,omitempty"`
	Repos     []string  `json:"repos,omitempty"`
	Comments  []Comment `json:"comments,omitempty"`
	// Reviews are the ticket's reviews, one per repo, on reads of tickets
	// (show and list).
	Reviews []Review `json:"reviews,omitempty"`
	// Debt are the debt log items the ticket pays down, or paid down, on
	// GET of one ticket only.
	Debt []Debt `json:"debt,omitempty"`
	// Blockers are both directions, on GET of one ticket only.
	Blockers *Blockers `json:"blockers,omitempty"`
	// Harnesses are the agents the ticket has had, oldest first, on GET of
	// one ticket only: where it ran, and where a move took it.
	Harnesses []HarnessRun `json:"harnesses,omitempty"`
	// StoppedAgent is, on GET of one ticket, its live agent on this host
	// when the ticket isn't assigned to slop-bot's user: stopped until it is
	// again.
	StoppedAgent string `json:"stopped_agent,omitempty"`
	// Workflow is set when the opt-in team workflow has a record for the
	// ticket: its kind, current role and stage, epic link and PR.
	Workflow *Workflow `json:"workflow,omitempty"`
	// WorkflowChoice is set on the answer to filing a ticket: whether it
	// started in the team workflow, and what decided it.
	WorkflowChoice *WorkflowChoice `json:"workflow_choice,omitempty"`
	// GitHubIssue is set when the ticket is linked to a GitHub issue:
	// title and body belong to GitHub and can't be edited here.
	GitHubIssue *GitHubIssue `json:"github_issue,omitempty"`
	// Share is set when the user shares the ticket as a GitHub issue, which
	// follows the ticket and never the other way round.
	Share *Share `json:"share,omitempty"`
	// SpecError is set when the agent spec doesn't validate on this
	// machine: the ticket won't be scheduled until it's fixed.
	SpecError string    `json:"spec_error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Workflow is a ticket's place in the lead/dev/reviewer workflow.
type Workflow struct {
	Kind   string `json:"kind"`
	Role   string `json:"role"`
	Stage  string `json:"stage"`
	EpicID string `json:"epic_id,omitempty"`
	Parent string `json:"parent,omitempty"`
	PR     string `json:"pr,omitempty"`
	// PRs are the pull requests the ticket is reviewed through, with the
	// commit heads a person is shown and approves.
	PRs []WorkflowPR `json:"prs,omitempty"`
	// OpenChildren are the epic's open child ticket ids, so a cancellation
	// confirmation can name them.
	OpenChildren []string `json:"open_children,omitempty"`
}

// WorkflowChoice is whether a new ticket started in the team workflow, and
// what decided it.
type WorkflowChoice struct {
	In bool `json:"in"`
	// Source is "choice" (the user's explicit in/out), "hint" (a kind or
	// parent), "parent" (an agent's ticket follows the ticket it was filed
	// from), "repo" (Repo's own default), or workflow.enabled's source:
	// "file", "default" or "override".
	Source string `json:"source"`
	Repo   string `json:"repo,omitempty"`
}

// WorkflowPR is one pull request the chart tracks for a ticket.
type WorkflowPR struct {
	ID         string `json:"id"`
	Head       string `json:"head,omitempty"`
	MergedHead string `json:"merged_head,omitempty"`
	Merged     bool   `json:"merged,omitempty"`
	Closed     bool   `json:"closed,omitempty"`
}

// GitHubIssue links a ticket to a GitHub issue.
type GitHubIssue struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Share is the GitHub issue a ticket is published as.
type Share struct {
	Project string `json:"project"`
	// Issue is 0, and URL blank, until the issue is made.
	Issue int    `json:"issue"`
	URL   string `json:"url,omitempty"`
	// Elsewhere is set when another machine keeps it up to date.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Problem is why the issue isn't up to date, on GET of one ticket only.
	Problem string `json:"problem,omitempty"`
}

// ShareRequest is a PreviewShare request.
type ShareRequest struct {
	// Issue is one there is already, to be used instead of a new one.
	Issue       int  `json:"issue,omitempty"`
	PrivateRepo bool `json:"private_repo,omitempty"`
}

// ApprovedShare is a ShareTicket request: a ShareRequest, and the approval
// of its SharePreview.
type ApprovedShare struct {
	ShareRequest
	Approval string `json:"approval"`
}

// SharePreview is exactly what sharing a ticket would publish.
type SharePreview struct {
	Project string `json:"project"`
	Private bool   `json:"private"`
	// Issue is the one to be used, 0 for a new one; IssueTitle is its own.
	Issue      int    `json:"issue,omitempty"`
	IssueTitle string `json:"issue_title,omitempty"`
	// Title and Body are a new issue's.
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	// Comment is the status comment.
	Comment string `json:"comment"`
	// Notes are what else will happen on GitHub.
	Notes    []string `json:"notes,omitempty"`
	Approval string   `json:"approval"`
}

// Shared answers ShareTicket.
type Shared struct {
	Share Share `json:"share"`
	// Pending is why GitHub doesn't have it all yet; it is tried again.
	Pending string `json:"pending,omitempty"`
}

// Unshared answers UnshareTicket. Was is nil when the ticket wasn't shared.
type Unshared struct {
	Was *Share `json:"was,omitempty"`
}

// HarnessRun is one agent a ticket had.
type HarnessRun struct {
	Agent string `json:"agent"`
	// Role is the team-workflow role this session ran as (lead/dev/review),
	// when known.
	Role string    `json:"role,omitempty"`
	Spec AgentSpec `json:"spec"`
	// State is the agent's; Ended is set once it has ended.
	State   string     `json:"state"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	// MovedTo is the harness a move took the ticket to from this agent.
	MovedTo string `json:"moved_to,omitempty"`
}

// MovedTicket is a move under way: the agent stopping, the harness it ran
// on, and the spec the ticket's next agent starts with.
type MovedTicket struct {
	Agent string    `json:"agent"`
	From  string    `json:"from"`
	To    AgentSpec `json:"to"`
}

// MoveOffHost is a MoveTicketOffHost request.
type MoveOffHost struct {
	// WIP commits and pushes uncommitted work, which otherwise keeps the
	// ticket here.
	WIP bool `json:"wip,omitempty"`
	// TimeoutMS cuts its agent's turn short after that long; 0 waits for it.
	TimeoutMS int64 `json:"timeout_ms,omitempty"`
}

// MovedOffHost answers MoveTicketOffHost: the ticket is any host's to claim,
// or, with Waits set, will be once its agent is paused.
type MovedOffHost struct {
	// Agent is the one that worked it here, ended unless Waits is set.
	Agent  string         `json:"agent"`
	Pushed []PushedBranch `json:"pushed,omitempty"`
	// Needs is what a host must provide to take it.
	Needs []string `json:"needs,omitempty"`
	// Artifacts is how many of the ticket's artifacts stay in this host's
	// store.
	Artifacts int `json:"artifacts,omitempty"`
	// Waits is what the move waits for its agent to end. How it went is then
	// an EventMovedOffHost or EventStaysOnHost of the ticket, after event
	// EventsAfter.
	Waits       *HostAgent `json:"waits,omitempty"`
	EventsAfter int64      `json:"events_after,omitempty"`
}

// PushedBranch is a branch pushed for another host to carry on from.
type PushedBranch struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// Review is a ticket's review (pull request, merge request) in one repo,
// as slop-bot last found it on the repo's forge.
type Review struct {
	Repo   string `json:"repo"`
	URL    string `json:"url"`
	Number int    `json:"number"`
	// State is open, merged or closed.
	State     string    `json:"state"`
	Branch    string    `json:"branch"`
	CheckedAt time.Time `json:"checked_at"`
}

// Discussion is a ticket in discussion with the decision it waits on. The
// ticket's fields sit at the top level of the JSON, as they do for a ticket.
type Discussion struct {
	Ticket
	// Decision is the agent's request for review as it was written on the
	// ticket, header included; empty if the ticket carries none.
	Decision string `json:"decision"`
}

// Blockers are a ticket's edges both ways.
type Blockers struct {
	BlockedBy []BlockerEdge `json:"blocked_by"`
	Blocks    []BlockerEdge `json:"blocks"`
}

// NewTicket is a CreateTicket request.
type NewTicket struct {
	Title  string    `json:"title"`
	Body   string    `json:"body,omitempty"`
	Status string    `json:"status,omitempty"`
	Agent  AgentSpec `json:"agent"`
	// AutoMerge is a pointer so an omitted value can take config's
	// auto_merge_default while an explicit false still overrides it.
	AutoMerge    *bool    `json:"auto_merge,omitempty"`
	Urgent       bool     `json:"urgent,omitempty"`
	UrgentReason string   `json:"urgent_reason,omitempty"`
	Background   bool     `json:"background,omitempty"`
	Needs        []string `json:"needs,omitempty"`
	Repos        []string `json:"repos,omitempty"`
	BlockedOn    []string `json:"blocked_on,omitempty"`
	// Assign, when true, assigns the ticket to slop-bot's user.
	Assign bool `json:"assign,omitempty"`
	// Debt are the debt log items the ticket pays down: open, and paid down
	// by no other ticket. They close when it is done.
	Debt []int64 `json:"debt,omitempty"`
	// Kind and Parent are team-workflow hints for a human-filed ticket:
	// epic (lead intake, the default) or task (dev-ready, optionally under
	// a parent epic ticket). They put the ticket in the workflow even when
	// the default is off.
	Kind   string `json:"kind,omitempty"`
	Parent string `json:"parent,omitempty"`
	// For the user's ticket, Workflow explicitly puts the ticket in the team
	// workflow (true) or keeps it out (false). Omitted takes the default for
	// new tickets the user files: the primary repo's own, then
	// workflow.enabled. An agent's ticket follows the ticket it was filed
	// from.
	Workflow *bool `json:"workflow,omitempty"`
}

// TicketChange is an UpdateTicket request; absent fields are left alone.
type TicketChange struct {
	Title        *string `json:"title,omitempty"`
	Body         *string `json:"body,omitempty"`
	Status       *string `json:"status,omitempty"`
	WithChildren bool    `json:"with_children,omitempty"`
	// Dependents says what becomes of the unfinished tickets that wait on a
	// ticket this cancels. Needed when there are any.
	Dependents   *DependentsDecision `json:"dependents,omitempty"`
	Agent        *AgentSpecChange    `json:"agent,omitempty"`
	AutoMerge    *bool               `json:"auto_merge,omitempty"`
	Urgent       *bool               `json:"urgent,omitempty"`
	UrgentReason string              `json:"urgent_reason,omitempty"`
	Background   *bool               `json:"background,omitempty"`
	PutOff       *bool               `json:"put_off,omitempty"`
	PutOffReason string              `json:"put_off_reason,omitempty"`
	Needs        *[]string           `json:"needs,omitempty"`
	Repos        *[]string           `json:"repos,omitempty"`
	Comment      *string             `json:"comment,omitempty"`
}

// DependentsDecision is the choice a cancellation carries about the tickets
// that wait on the cancelled one: keep_blocked, unblock or replace.
type DependentsDecision struct {
	Choice      string `json:"choice"`
	ReplaceWith string `json:"replace_with,omitempty"`
	// Expect is the waiting tickets the choice was made for: any other is
	// refused, to be decided afresh. Empty decides for whichever there are.
	Expect []string `json:"expect,omitempty"`
}

// CancelDependents is what a cancellation refused for want of a decision
// needs one about.
type CancelDependents struct {
	Ticket     string      `json:"ticket"`
	Dependents []Dependent `json:"dependents"`
	// Choices are the DependentsDecision choices the caller may make.
	Choices []string `json:"choices"`
}

// Dependent is an unfinished ticket a cancellation would leave waiting.
type Dependent struct {
	Ticket TicketRef `json:"ticket"`
	// WaitsOn is the ticket being cancelled, or a child cancelled with it.
	WaitsOn string `json:"waits_on"`
}

// Assign is an AssignTicket request. A blank Assignee unassigns; "me"
// is slop-bot's user.
type Assign struct {
	Assignee string `json:"assignee"`
}

// NewComment is a CommentOnTicket request.
type NewComment struct {
	Body string `json:"body"`
}

// ReviewDecision is a person's review decision on an epic or task waiting for
// one.
type ReviewDecision struct {
	Action  string `json:"action"`
	Comment string `json:"comment,omitempty"`
	// Reviewed is the commit head map the person was shown; an approval
	// names them so the chart can refuse if a pull request moved.
	Reviewed map[string]string `json:"reviewed,omitempty"`
}

// NewBlocker is an AddBlocker request.
type NewBlocker struct {
	On string `json:"on"`
}

// BlockerChange answers adding or removing a blocker.
type BlockerChange struct {
	Ticket  Ticket `json:"ticket"`
	Changed bool   `json:"changed"`
}
