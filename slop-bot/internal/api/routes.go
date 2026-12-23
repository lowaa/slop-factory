package api

import (
	"net/http"
	"time"

	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	pbconnect "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1/slopbotv1connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
)

// waitsOnAnAgent bounds the calls that wait for an agent to resume: a
// resume is a start, which the daemon itself allows two minutes.
const waitsOnAnAgent = 5 * time.Minute

// asksAForge bounds the calls that look tickets' reviews up on their
// repos' forges, each lookup bounded by the daemon.
const asksAForge = 2 * time.Minute

// pushesBranches bounds a call that pushes a ticket's branches, from each of
// its repos: git's own bound on one command is five minutes.
const pushesBranches = 15 * time.Minute

// The daemon's routes. Each is declared once here: the daemon serves it with
// control.Handle and the CLI calls it with control.Call, so its RPC
// and body types can't drift apart. Who may call it is the schema's to
// say (the caller option on the RPC, in webapi/proto/slopbot/v1).
var (
	HealthRoute = Route[None, Health]{Method: http.MethodGet, Pattern: "/v1/health", Unversioned: true,
		RPC: rpc.Of[pb.GetHealthRequest, pb.GetHealthResponse](pbconnect.DaemonServiceGetHealthProcedure)}

	// Messaging. The inbox is read, then acknowledged: a reader that loses
	// the answer reads the same messages again rather than losing them.
	TellRoute = Route[Tell, Told]{Method: http.MethodPost, Pattern: "/v1/tell",
		RPC: rpc.Of[pb.TellRequest, pb.TellResponse](pbconnect.MessageServiceTellProcedure)}
	InboxRoute = Route[None, []Message]{Method: http.MethodGet, Pattern: "/v1/inbox",
		RPC: rpc.Of[pb.GetInboxRequest, pb.GetInboxResponse](pbconnect.MessageServiceGetInboxProcedure)}
	InboxAckRoute = Route[InboxAck, InboxAcked]{Method: http.MethodPost, Pattern: "/v1/inbox/ack",
		RPC: rpc.Of[pb.AckInboxRequest, pb.AckInboxResponse](pbconnect.MessageServiceAckInboxProcedure)}
	// InboxLogRoute is the message history: ?target=<agent> narrows it.
	InboxLogRoute = Route[None, []Message]{Method: http.MethodGet, Pattern: "/v1/inbox/log", Query: []string{"target"},
		RPC: rpc.Of[pb.GetInboxLogRequest, pb.GetInboxLogResponse](pbconnect.MessageServiceGetInboxLogProcedure)}

	// The agents' verbs: each acts on the calling agent's own ticket.
	AskRoute = Route[NewAsk, Ask]{
		RPC: rpc.Of[pb.AskRequest, pb.AskResponse](pbconnect.AgentServiceAskProcedure)}
	DiscussRoute = Route[Discuss, OK]{
		RPC: rpc.Of[pb.DiscussRequest, pb.DiscussResponse](pbconnect.AgentServiceDiscussProcedure)}
	ReadyToMergeRoute = Route[ReadyToMerge, OK]{Timeout: asksAForge,
		RPC: rpc.Of[pb.ReadyToMergeRequest, pb.ReadyToMergeResponse](pbconnect.AgentServiceReadyToMergeProcedure)}
	DoneRoute = Route[Done, OK]{Timeout: asksAForge,
		RPC: rpc.Of[pb.DoneRequest, pb.DoneResponse](pbconnect.AgentServiceDoneProcedure)}
	NoteRoute = Route[Note, OK]{
		RPC: rpc.Of[pb.SetNoteRequest, pb.SetNoteResponse](pbconnect.AgentServiceSetNoteProcedure)}
	ReviewRoute = Route[ReviewCommand, OK]{Method: http.MethodPost, Pattern: "/v1/review",
		RPC: rpc.Of[pb.ReviewRequest, pb.ReviewResponse](pbconnect.AgentServiceReviewProcedure)}
	WaitRoute = Route[Note, OK]{Method: http.MethodPost, Pattern: "/v1/wait",
		RPC: rpc.Of[pb.WaitRequest, pb.WaitResponse](pbconnect.AgentServiceWaitProcedure)}
	UploadAttachmentRoute = Route[NewImage, Image]{Method: http.MethodPost, Pattern: "/v1/attachments", MaxBody: MaxAttachmentRequestBytes, Timeout: TransferTimeout,
		RPC: rpc.Of[pb.UploadAttachmentRequest, pb.UploadAttachmentResponse](pbconnect.AttachmentServiceUploadAttachmentProcedure)}

	// The user's review streams: what agents ask, and the tickets waiting on
	// a decision. Agents' questions are theirs and the user's.
	AsksRoute = Route[None, []Ask]{
		RPC: rpc.Of[pb.ListAsksRequest, pb.ListAsksResponse](pbconnect.DecisionServiceListAsksProcedure)}
	DiscussionsRoute = Route[None, []Discussion]{
		RPC: rpc.Of[pb.ListDiscussionsRequest, pb.ListDiscussionsResponse](pbconnect.DecisionServiceListDiscussionsProcedure)}
	ResolveRoute = Route[Resolve, OK]{
		RPC: rpc.Of[pb.ResolveDiscussionRequest, pb.ResolveDiscussionResponse](pbconnect.DecisionServiceResolveDiscussionProcedure)}
	// PermitRoute is the user's answer to a permission ask: allow or deny
	// the one request it was asked for.
	PermitRoute = Route[Permit, OK]{
		RPC: rpc.Of[pb.AnswerPermissionRequest, pb.AnswerPermissionResponse](pbconnect.DecisionServiceAnswerPermissionProcedure)}

	StatusRoute = Route[None, Status]{Method: http.MethodGet, Pattern: "/v1/status",
		RPC: rpc.Of[pb.GetStatusRequest, pb.GetStatusResponse](pbconnect.DaemonServiceGetStatusProcedure)}
	// Taking the host out of service, and back.
	CordonRoute = Route[None, HostChange]{
		RPC: rpc.Of[pb.CordonHostRequest, pb.CordonHostResponse](pbconnect.DaemonServiceCordonHostProcedure)}
	DrainRoute = Route[HostDrain, HostChange]{
		RPC: rpc.Of[pb.DrainHostRequest, pb.DrainHostResponse](pbconnect.DaemonServiceDrainHostProcedure)}
	UncordonRoute = Route[None, HostChange]{
		RPC: rpc.Of[pb.UncordonHostRequest, pb.UncordonHostResponse](pbconnect.DaemonServiceUncordonHostProcedure)}
	AutonomyRoute = Route[None, Autonomy]{
		RPC: rpc.Of[pb.GetAutonomyRequest, pb.GetAutonomyResponse](pbconnect.SettingsServiceGetAutonomyProcedure)}
	SetAutonomyRoute = Route[Autonomy, Autonomy]{
		RPC: rpc.Of[pb.SetAutonomyRequest, pb.SetAutonomyResponse](pbconnect.SettingsServiceSetAutonomyProcedure)}

	// The concurrency limits the pools admit by, and the user's runtime
	// overrides of them. A change gates only new admissions: no agent is
	// stopped for it.
	ConcurrencyRoute = Route[None, Concurrency]{
		RPC: rpc.Of[pb.GetConcurrencyRequest, pb.GetConcurrencyResponse](pbconnect.SettingsServiceGetConcurrencyProcedure)}
	SetConcurrencyRoute = Route[ConcurrencySet, Concurrency]{
		RPC: rpc.Of[pb.SetConcurrencyRequest, pb.SetConcurrencyResponse](pbconnect.SettingsServiceSetConcurrencyProcedure)}
	ResetConcurrencyRoute = Route[ConcurrencyReset, Concurrency]{
		RPC: rpc.Of[pb.ResetConcurrencyRequest, pb.ResetConcurrencyResponse](pbconnect.SettingsServiceResetConcurrencyProcedure)}

	// The harnesses the daemon runs, and the default a ticket that leaves
	// its harness blank goes to. Switching the default touches no running
	// agent, and no ticket that named a harness.
	HarnessesRoute = Route[None, Harnesses]{
		RPC: rpc.Of[pb.ListHarnessesRequest, pb.ListHarnessesResponse](pbconnect.SettingsServiceListHarnessesProcedure)}
	DefaultHarnessRoute = Route[None, DefaultHarness]{
		RPC: rpc.Of[pb.GetDefaultHarnessRequest, pb.GetDefaultHarnessResponse](pbconnect.SettingsServiceGetDefaultHarnessProcedure)}
	SetDefaultHarnessRoute = Route[DefaultHarnessSet, DefaultHarness]{
		RPC: rpc.Of[pb.SetDefaultHarnessRequest, pb.SetDefaultHarnessResponse](pbconnect.SettingsServiceSetDefaultHarnessProcedure)}
	ResetDefaultHarnessRoute = Route[None, DefaultHarness]{
		RPC: rpc.Of[pb.ResetDefaultHarnessRequest, pb.ResetDefaultHarnessResponse](pbconnect.SettingsServiceResetDefaultHarnessProcedure)}
	// ReloadConfigRoute reads the config file again and applies its live
	// keys; the rest wait for a restart.
	ReloadConfigRoute = Route[None, ConfigReload]{
		RPC: rpc.Of[pb.ReloadConfigRequest, pb.ReloadConfigResponse](pbconnect.SettingsServiceReloadConfigProcedure)}

	// EventsRoute streams the event log from ?after=<seq> (or "now"), and
	// with ?follow keeps it open. An agent sees other agents' events
	// redacted.
	EventsRoute = Route[None, Event]{Stream: true, Query: []string{"after", "follow"},
		RPC: rpc.Of[pb.StreamEventsRequest, pb.StreamEventsResponse](pbconnect.DaemonServiceStreamEventsProcedure)}

	// ActivityRoute is the latest ?limit=N things that happened to tickets and
	// agents, newest first.
	ActivityRoute = Route[None, []Event]{Query: []string{"limit"},
		RPC: rpc.Of[pb.ListActivityRequest, pb.ListActivityResponse](pbconnect.DaemonServiceListActivityProcedure)}

	// TranscriptRoute streams an agent's transcript: ?tail=N, ?since=<RFC
	// 3339>, ?full (untruncated), ?follow, ?after=<pos> to resume a follow, and
	// ?before=<pos> to page back. The target is an agent id, or a ticket id for
	// its latest agent.
	TranscriptRoute = Route[None, TranscriptEntry]{Method: http.MethodGet, Pattern: "/v1/transcript/{target}", Stream: true, Query: []string{"tail", "since", "full", "follow", "after", "before"},
		RPC: rpc.Of[pb.StreamTranscriptRequest, pb.StreamTranscriptResponse](pbconnect.ObserveServiceStreamTranscriptProcedure)}
	// WatchRoute streams every event about an agent, and every agent-less
	// event about its ticket (held, misconfigured, sync failures), from now,
	// or from ?after=<seq> to resume; the first is always WatchStarted.
	WatchRoute = Route[None, Event]{Stream: true, Query: []string{"after"},
		RPC: rpc.Of[pb.WatchAgentRequest, pb.WatchAgentResponse](pbconnect.ObserveServiceWatchAgentProcedure)}

	// PreToolRoute is the merge guard's verdict on one of the calling
	// agent's tool calls, asked by `slop-bot hook pre-tool`.
	PreToolRoute = Route[PreTool, PreToolVerdict]{
		RPC: rpc.Of[pb.CheckToolRequest, pb.CheckToolResponse](pbconnect.HookServiceCheckToolProcedure)}
	// HookTUIRoute is one hook a TUI harness ran in an agent's session,
	// relayed by `slop-bot hook tui` with the agent's token.
	HookTUIRoute = Route[HookTUI, HookTUIReply]{
		RPC: rpc.Of[pb.RelayTuiHookRequest, pb.RelayTuiHookResponse](pbconnect.HookServiceRelayTuiHookProcedure)}

	// Attach. {agent} is an agent id, or a ticket id for its live agent.
	// AttachRoute streams frames for as long as the attach lasts: the open
	// connection is the lease.
	AttachRoute = Route[AttachRequest, AttachFrame]{Stream: true,
		RPC: rpc.Of[pb.AttachRequest, pb.AttachResponse](pbconnect.AttachServiceAttachProcedure)}
	LaunchedRoute = Route[Launched, OK]{
		RPC: rpc.Of[pb.ReportLaunchedRequest, pb.ReportLaunchedResponse](pbconnect.AttachServiceReportLaunchedProcedure)}
	HandBackRoute = Route[HandBack, HandedBack]{Timeout: waitsOnAnAgent,
		RPC: rpc.Of[pb.HandBackRequest, pb.HandBackResponse](pbconnect.AttachServiceHandBackProcedure)}
	DetachRoute = Route[None, HandedBack]{Timeout: waitsOnAnAgent,
		RPC: rpc.Of[pb.DetachRequest, pb.DetachResponse](pbconnect.AttachServiceDetachProcedure)}

	// Worktrees: listing them, and cleaning up one ticket's (which runs git
	// in each). Both may ask a forge about each worktree.
	WorktreesRoute = Route[None, []Worktree]{Timeout: asksAForge,
		RPC: rpc.Of[pb.ListWorktreesRequest, pb.ListWorktreesResponse](pbconnect.WorktreeServiceListWorktreesProcedure)}
	CleanWorktreesRoute = Route[CleanWorktrees, []CleanedWorktree]{Timeout: waitsOnAnAgent,
		RPC: rpc.Of[pb.CleanWorktreesRequest, pb.CleanWorktreesResponse](pbconnect.WorktreeServiceCleanWorktreesProcedure)}

	// Tickets: the ticket rules tell the user and agents apart themselves.
	// ListTicketsRoute takes ?status=a,b and ?assignee=<id|me>.
	CreateTicketRoute = Route[NewTicket, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets", Status: http.StatusCreated,
		RPC: rpc.Of[pb.CreateTicketRequest, pb.CreateTicketResponse](pbconnect.TicketServiceCreateTicketProcedure)}
	ListTicketsRoute = Route[None, []Ticket]{Method: http.MethodGet, Pattern: "/v1/tickets", Query: []string{"status", "assignee"},
		RPC: rpc.Of[pb.ListTicketsRequest, pb.ListTicketsResponse](pbconnect.TicketServiceListTicketsProcedure)}
	GetTicketRoute = Route[None, Ticket]{Method: http.MethodGet, Pattern: "/v1/tickets/{id}",
		RPC: rpc.Of[pb.GetTicketRequest, pb.GetTicketResponse](pbconnect.TicketServiceGetTicketProcedure)}
	UpdateTicketRoute = Route[TicketChange, Ticket]{Method: http.MethodPatch, Pattern: "/v1/tickets/{id}",
		RPC: rpc.Of[pb.UpdateTicketRequest, pb.UpdateTicketResponse](pbconnect.TicketServiceUpdateTicketProcedure)}
	DeleteTicketRoute = Route[None, TicketDeleted]{Method: http.MethodDelete, Pattern: "/v1/tickets/{id}",
		RPC: rpc.Of[pb.DeleteTicketRequest, pb.DeleteTicketResponse](pbconnect.TicketServiceDeleteTicketProcedure)}
	AssignRoute = Route[Assign, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/assign",
		RPC: rpc.Of[pb.AssignTicketRequest, pb.AssignTicketResponse](pbconnect.TicketServiceAssignTicketProcedure)}
	CommentRoute = Route[NewComment, Comment]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/comments", Status: http.StatusCreated,
		RPC: rpc.Of[pb.CommentOnTicketRequest, pb.CommentOnTicketResponse](pbconnect.TicketServiceCommentOnTicketProcedure)}
	// ReviewDecisionRoute is a person's Approve or Request Changes on a
	// workflow ticket waiting for review, with an optional comment.
	ReviewDecisionRoute = Route[ReviewDecision, Ticket]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/decision",
		RPC: rpc.Of[pb.ReviewDecisionRequest, pb.ReviewDecisionResponse](pbconnect.TicketServiceReviewDecisionProcedure)}
	AddBlockerRoute = Route[NewBlocker, BlockerChange]{Method: http.MethodPost, Pattern: "/v1/tickets/{id}/blockers",
		RPC: rpc.Of[pb.AddBlockerRequest, pb.AddBlockerResponse](pbconnect.TicketServiceAddBlockerProcedure)}
	RemoveBlockerRoute = Route[None, BlockerChange]{
		RPC: rpc.Of[pb.RemoveBlockerRequest, pb.RemoveBlockerResponse](pbconnect.TicketServiceRemoveBlockerProcedure)}
	// RefreshReviewsRoute looks the ticket's reviews up on its repos'
	// forges now, rather than at its agent's next verb.
	RefreshReviewsRoute = Route[None, []Review]{Timeout: asksAForge,
		RPC: rpc.Of[pb.RefreshReviewsRequest, pb.RefreshReviewsResponse](pbconnect.TicketServiceRefreshReviewsProcedure)}
	// MoveTicketRoute moves a started ticket's agent to another harness:
	// it answers once the agent's stop is asked for.
	MoveTicketRoute = Route[AgentSpec, MovedTicket]{
		RPC: rpc.Of[pb.MoveTicketRequest, pb.MoveTicketResponse](pbconnect.TicketServiceMoveTicketProcedure)}
	// PreviewShareRoute is what ShareRoute would publish on GitHub, whose
	// Approval ShareRoute wants.
	PreviewShareRoute = Route[ShareRequest, SharePreview]{Timeout: asksAForge,
		RPC: rpc.Of[pb.PreviewShareRequest, pb.PreviewShareResponse](pbconnect.TicketServicePreviewShareProcedure)}
	ShareRoute = Route[ApprovedShare, Shared]{Timeout: asksAForge,
		RPC: rpc.Of[pb.ShareTicketRequest, pb.ShareTicketResponse](pbconnect.TicketServiceShareTicketProcedure)}
	UnshareRoute = Route[None, Unshared]{
		RPC: rpc.Of[pb.UnshareTicketRequest, pb.UnshareTicketResponse](pbconnect.TicketServiceUnshareTicketProcedure)}
	// MoveOffHostRoute lets go of a paused agent's ticket for another host
	// to work, once its branches are pushed.
	MoveOffHostRoute = Route[MoveOffHost, MovedOffHost]{Timeout: pushesBranches,
		RPC: rpc.Of[pb.MoveTicketOffHostRequest, pb.MoveTicketOffHostResponse](pbconnect.TicketServiceMoveTicketOffHostProcedure)}

	// The tech-debt log, for the user and agents alike. DebtListRoute takes
	// ?repo=<name> and ?all (closed items too).
	DebtAddRoute = Route[NewDebt, DebtAdded]{
		RPC: rpc.Of[pb.AddDebtRequest, pb.AddDebtResponse](pbconnect.DebtServiceAddDebtProcedure)}
	DebtListRoute = Route[None, []Debt]{Query: []string{"repo", "all"},
		RPC: rpc.Of[pb.ListDebtRequest, pb.ListDebtResponse](pbconnect.DebtServiceListDebtProcedure)}
	DebtGetRoute = Route[None, Debt]{
		RPC: rpc.Of[pb.GetDebtRequest, pb.GetDebtResponse](pbconnect.DebtServiceGetDebtProcedure)}
	DebtCloseRoute = Route[CloseDebt, Debt]{
		RPC: rpc.Of[pb.CloseDebtRequest, pb.CloseDebtResponse](pbconnect.DebtServiceCloseDebtProcedure)}
)
