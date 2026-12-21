package api

import (
	"net/http"
	"time"
)

// waitsOnAnAgent bounds the calls that wait for an agent to resume: a
// resume is a start, which the daemon itself allows two minutes.
const waitsOnAnAgent = 5 * time.Minute

// asksAForge bounds the calls that look a ticket's reviews up on its
// repos' forges, a lookup and a check each bounded by the daemon.
const asksAForge = 2 * time.Minute

// The daemon's routes. Each is declared once here: the daemon serves it with
// control.Handle and the CLI calls it with control.Call, so a route's path,
// method, body types and policy can't drift apart.
var (
	HealthRoute = Route[None, Health]{Method: http.MethodGet, Pattern: "/v1/health", Unversioned: true}

	// Messaging. The inbox is read, then acknowledged: a reader that loses
	// the answer reads the same messages again rather than losing them.
	TellRoute     = Route[Tell, Told]{Method: http.MethodPost, Pattern: "/v1/tell"}
	InboxRoute    = Route[None, []Message]{Method: http.MethodGet, Pattern: "/v1/inbox"}
	InboxAckRoute = Route[InboxAck, InboxAcked]{Method: http.MethodPost, Pattern: "/v1/inbox/ack"}
	// InboxLogRoute is the message history: ?target=<agent> narrows it.
	InboxLogRoute = Route[None, []Message]{Method: http.MethodGet, Pattern: "/v1/inbox/log", Who: UserOnly}

	// The agents' verbs: each acts on the calling agent's own ticket.
	AskRoute              = Route[Ask, Ask]{Method: http.MethodPost, Pattern: "/v1/ask", Who: AgentOnly}
	DiscussRoute          = Route[Discuss, OK]{Method: http.MethodPost, Pattern: "/v1/discuss", Who: AgentOnly}
	ReadyToMergeRoute     = Route[ReadyToMerge, OK]{Method: http.MethodPost, Pattern: "/v1/ready-to-merge", Who: AgentOnly, Timeout: asksAForge}
	DoneRoute             = Route[Done, OK]{Method: http.MethodPost, Pattern: "/v1/done", Who: AgentOnly, Timeout: asksAForge}
	NoteRoute             = Route[Note, OK]{Method: http.MethodPost, Pattern: "/v1/status/note", Who: AgentOnly}
	ReviewRoute           = Route[ReviewCommand, OK]{Method: http.MethodPost, Pattern: "/v1/review", Who: AgentOnly}
	UploadAttachmentRoute = Route[NewImage, Image]{Method: http.MethodPost, Pattern: "/v1/attachments"}
	WaitRoute             = Route[Note, OK]{Method: http.MethodPost, Pattern: "/v1/wait", Who: AgentOnly}

	// The user's review streams: what agents ask, and the tickets waiting on
	// a decision. Agents' questions are theirs and the user's.
	AsksRoute        = Route[None, []Ask]{Method: http.MethodGet, Pattern: "/v1/asks", Who: UserOnly}
	DiscussionsRoute = Route[None, []Discussion]{Method: http.MethodGet, Pattern: "/v1/discussions", Who: UserOnly}
	ResolveRoute     = Route[Resolve, OK]{Method: http.MethodPost, Pattern: "/v1/discussions/{ticket}/resolve", Who: UserOnly}
	// PermitRoute is the user's answer to a permission ask: allow or deny
	// the one request it was asked for.
	PermitRoute = Route[Permit, OK]{Method: http.MethodPost, Pattern: "/v1/asks/{ask}/permit", Who: UserOnly}

	StatusRoute      = Route[None, Status]{Method: http.MethodGet, Pattern: "/v1/status"}
	AutonomyRoute    = Route[None, Autonomy]{Method: http.MethodGet, Pattern: "/v1/autonomy"}
	SetAutonomyRoute = Route[Autonomy, Autonomy]{Method: http.MethodPost, Pattern: "/v1/autonomy", Who: UserOnly}

	// The concurrency limits the pools admit by, and the user's runtime
	// overrides of them. A change gates only new admissions: no agent is
	// stopped for it.
	ConcurrencyRoute      = Route[None, Concurrency]{Method: http.MethodGet, Pattern: "/v1/concurrency"}
	SetConcurrencyRoute   = Route[ConcurrencySet, Concurrency]{Method: http.MethodPost, Pattern: "/v1/concurrency", Who: UserOnly}
	ResetConcurrencyRoute = Route[ConcurrencyReset, Concurrency]{Method: http.MethodPost, Pattern: "/v1/concurrency/reset", Who: UserOnly}

	// The harnesses the daemon runs, and the default a ticket that leaves
	// its harness blank goes to. Switching the default touches no running
	// agent, and no ticket that named a harness.
	HarnessesRoute           = Route[None, Harnesses]{Method: http.MethodGet, Pattern: "/v1/harnesses"}
	DefaultHarnessRoute      = Route[None, DefaultHarness]{Method: http.MethodGet, Pattern: "/v1/harnesses/default", Who: UserOnly}
	SetDefaultHarnessRoute   = Route[DefaultHarnessSet, DefaultHarness]{Method: http.MethodPost, Pattern: "/v1/harnesses/default", Who: UserOnly}
	ResetDefaultHarnessRoute = Route[None, DefaultHarness]{Method: http.MethodPost, Pattern: "/v1/harnesses/default/reset", Who: UserOnly}
	// ReloadConfigRoute reads the config file again and applies its live
	// keys; the rest wait for a restart.
	ReloadConfigRoute = Route[None, ConfigReload]{Method: http.MethodPost, Pattern: "/v1/config/reload", Who: UserOnly}

	// EventsRoute streams the event log from ?after=<seq> (or "now"), and
	// with ?follow keeps it open. An agent sees other agents' events
	// redacted.
	EventsRoute = Route[None, Event]{Method: http.MethodGet, Pattern: "/v1/events", Stream: true}
	// ActivityRoute lists recent ticket and agent activity, newest first,
	// for the kanban Activity panel.
	ActivityRoute = Route[None, []Event]{Method: http.MethodGet, Pattern: "/v1/activity", Who: UserOnly}

	// TranscriptRoute streams an agent's transcript: ?tail=N, ?since=<RFC
	// 3339>, ?full (untruncated), ?follow, and ?after=<pos> to resume a
	// follow. The target is an agent id, or a ticket id for its latest agent.
	TranscriptRoute = Route[None, TranscriptEntry]{Method: http.MethodGet, Pattern: "/v1/transcript/{target}", Who: UserOnly, Stream: true}
	// WatchRoute streams every event about an agent, and every agent-less
	// event about its ticket (held, misconfigured, sync failures), from now,
	// or from ?after=<seq> to resume; the first is always WatchStarted.
	WatchRoute = Route[None, Event]{Method: http.MethodGet, Pattern: "/v1/watch/{target}", Who: UserOnly, Stream: true}

	// PreToolRoute is the merge guard's verdict on one of the calling
	// agent's tool calls, asked by `slop-bot hook pre-tool`.
	PreToolRoute = Route[PreTool, PreToolVerdict]{Method: http.MethodPost, Pattern: "/v1/guard/pre-tool"}
	// HookTUIRoute is one hook a TUI harness ran in an agent's session,
	// relayed by `slop-bot hook tui` with the agent's token.
	HookTUIRoute = Route[HookTUI, HookTUIReply]{Method: http.MethodPost, Pattern: "/v1/hooks/tui", Who: AgentOnly}

	// Attach. {agent} is an agent id, or a ticket id for its live agent.
	// AttachRoute streams frames for as long as the attach lasts: the open
	// connection is the lease.
	AttachRoute   = Route[AttachRequest, AttachFrame]{Method: http.MethodPost, Pattern: "/v1/agents/{agent}/attach", Who: UserOnly, Stream: true}
	LaunchedRoute = Route[Launched, OK]{Method: http.MethodPost, Pattern: "/v1/agents/{agent}/attach/launched", Who: UserOnly}
	HandBackRoute = Route[HandBack, HandedBack]{Method: http.MethodPost, Pattern: "/v1/agents/{agent}/handback", Who: UserOnly, Timeout: waitsOnAnAgent}
	DetachRoute   = Route[None, HandedBack]{Method: http.MethodPost, Pattern: "/v1/agents/{agent}/detach", Who: UserOnly, Timeout: waitsOnAnAgent}

	// Worktrees: listing them, and cleaning up one ticket's (which runs git
	// in each).
	WorktreesRoute      = Route[None, []Worktree]{Method: http.MethodGet, Pattern: "/v1/worktrees", Who: UserOnly}
	CleanWorktreesRoute = Route[CleanWorktrees, []CleanedWorktree]{Method: http.MethodPost, Pattern: "/v1/worktrees/{ticket}/clean", Who: UserOnly, Timeout: waitsOnAnAgent}

	// Tickets: the ticket rules tell the user and agents apart themselves.
	// ListTicketsRoute takes ?status=a,b and ?assignee=<id|me>.
	CreateTicketRoute = Route[NewTicket, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets", Status: http.StatusCreated}
	ListTicketsRoute  = Route[None, []Ticket]{Method: http.MethodGet, Pattern: "/v1/tickets"}
	GetTicketRoute    = Route[None, Ticket]{Method: http.MethodGet, Pattern: "/v1/tickets/{id}"}
	UpdateTicketRoute = Route[TicketChange, Ticket]{Method: http.MethodPatch, Pattern: "/v1/tickets/{id}"}
	DeleteTicketRoute = Route[None, OK]{Method: http.MethodDelete, Pattern: "/v1/tickets/{id}", Who: UserOnly}
	AssignRoute       = Route[Assign, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/assign"}
	CommentRoute      = Route[NewComment, Comment]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/comments", Status: http.StatusCreated}
	// ReviewDecisionRoute is a person's Approve or Request Changes on a
	// workflow ticket waiting for review, with an optional comment.
	ReviewDecisionRoute = Route[ReviewDecision, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/decision", Who: UserOnly}
	AddBlockerRoute     = Route[NewBlocker, BlockerChange]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/blockers"}
	RemoveBlockerRoute  = Route[None, BlockerChange]{Method: http.MethodDelete, Pattern: "/v1/tickets/{id}/blockers/{blocker}"}
	// RefreshReviewsRoute looks the ticket's reviews up on its repos'
	// forges now, rather than at its agent's next verb.
	RefreshReviewsRoute = Route[None, []Review]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/reviews/refresh", Who: UserOnly, Timeout: asksAForge}
	// MoveTicketRoute moves a started ticket's agent to another harness:
	// it answers once the agent's stop is asked for.
	MoveTicketRoute = Route[AgentSpec, MovedTicket]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/move", Who: UserOnly}

	// The tech-debt log, for the user and agents alike. DebtListRoute takes
	// ?repo=<name> and ?all (closed items too).
	DebtAddRoute   = Route[NewDebt, DebtAdded]{Method: http.MethodPost, Pattern: "/v1/debt"}
	DebtListRoute  = Route[None, []Debt]{Method: http.MethodGet, Pattern: "/v1/debt"}
	DebtGetRoute   = Route[None, Debt]{Method: http.MethodGet, Pattern: "/v1/debt/{id}"}
	DebtCloseRoute = Route[CloseDebt, Debt]{Method: http.MethodPost, Pattern: "/v1/debt/{id}/close"}
)
