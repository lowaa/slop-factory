// Package ticketsvc is slop-bot's ticket application layer: the rules a
// ticket change follows on this machine, over any ticketing system. The
// system owns the ticket rules themselves (who may move what where); this
// adds the ones that need slop-bot's own state and config: the autonomy
// budget and auto-assignment for agents' filings, the spec lock while an
// agent runs, and that a spec and repos can run here. The daemon's routes,
// and any other front end, go through it.
package ticketsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var (
	// ErrAgentLive refuses a spec change the running agent would never see.
	ErrAgentLive = errors.New("the ticket's agent is running and keeps the spec it started with: " +
		"change the harness, model and effort once it has ended")
	// ErrRestSaved goes with the refusal of a cancellation whose ticket got a
	// waiting one after the check of the whole edit: its other fields are
	// written first, as a cancelled ticket isn't its agent's to edit.
	ErrRestSaved = errors.New("the ticket wasn't cancelled, but the rest of the edit was saved")
	// ErrBudget refuses an agent's ticket past the autonomy budget.
	ErrBudget = errors.New("the budget of outstanding agent-filed tickets is used up: " +
		"file again once some are done, or ask the user")
)

// Me names slop-bot's user where an assignee is given.
const Me = config.ReservedUser

// LiveAgents says whether a ticket has an agent that hasn't ended.
type LiveAgents interface {
	HasLiveAgent(ctx context.Context, ticket ident.TicketID) bool
}

// Autonomy says whether agent-filed tickets are worked without a person.
type Autonomy interface {
	Autonomous(ctx context.Context) bool
}

// UserTeller puts a message in the user's inbox.
type UserTeller interface {
	TellUser(ctx context.Context, body string)
}

// Config is the config in force, read afresh at each use
// (liveconfig.Live); a *config.Config never changes.
type Config interface {
	Current() *config.Config
}

// Options are a Service's inputs.
type Options struct {
	Tickets tickets.TicketingSystem
	Config  Config
	User    tickets.UserID
	// Machine is this host, where others share its tickets.
	Machine ident.MachineID
	// Loaded reports whether a configured harness can start agents; nil
	// takes them all to.
	Loaded   func(harness string) bool
	Live     LiveAgents
	Autonomy Autonomy
	// Teller is told, once per filling-up, that agents hit the budget.
	Teller UserTeller
	// Workflow says which tickets are in the team workflow, for the rules
	// that apply only there; nil is none.
	Workflow *teamflow.Membership
	// LetGo reports whether this host let a ticket go for another to work;
	// nil is none.
	LetGo func(ident.TicketID) bool
}

// Service applies slop-bot's ticket rules over a ticketing system.
type Service struct {
	o *Options

	budgetMu   sync.Mutex
	budgetFull bool
	// filing counts agent filings that have passed the budget check and
	// not yet been created: the store's count can't see them.
	filing int
}

// New makes a Service.
func New(o *Options) *Service {
	opts := *o
	if opts.Loaded == nil {
		opts.Loaded = func(string) bool { return true }
	}
	return &Service{o: &opts}
}

type Filing struct {
	Assign       bool
	AuditPaydown bool
}

// Create files nt as by. The user's ticket is assigned to them with Assign;
// an agent's follows the autonomous loop's rules (agentFiling).
func (s *Service) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket, filing *Filing) (*tickets.Ticket, error) {
	check := errors.Join(s.checkSpec(nt.Agent), s.checkRepos(nt.Repos))
	if check != nil && !s.forAnother(nt.Needs) {
		return nil, check
	}
	if by.IsUser() {
		if filing.Assign {
			nt.Assignee = s.o.User
		}
		t, err := s.o.Tickets.Create(ctx, by, nt)
		if err != nil {
			return nil, err
		}
		if err := s.EnsureCreatedWorkflow(ctx, t, nt.Workflow); err != nil {
			return nil, err
		}
		return t, nil
	}
	filed, err := s.agentFiling(ctx, nt, filing)
	if err != nil {
		return nil, err
	}
	defer filed()
	t, err := s.o.Tickets.Create(ctx, by, nt)
	if err != nil {
		return nil, err
	}
	if err := s.EnsureCreatedWorkflow(ctx, t, nt.Workflow); err != nil {
		return nil, err
	}
	return t, nil
}

// forAnother reports whether what needs those labels is another host's to
// work, which has a config of its own to be judged by.
func (s *Service) forAnother(needs []string) bool {
	cfg := s.o.Config.Current()
	return cfg.Ticketing.Shared() && len(tickets.Unmet(needs, cfg.Host.Labels())) > 0
}

// agentFiling applies the autonomous loop's rules to a ticket an agent
// files: it counts against a budget that scales with the agent slots, and
// it is assigned (and so worked) only when autonomy is on; otherwise it
// waits, unassigned, in the review stream for the user. Audit paydowns
// always wait for an explicit assignment.
//
// An admitted filing holds its budget place until filed is called, once
// its create has returned: count and reservation are one step under
// budgetMu, so filings at once can't overfill the budget. A filing just
// created is counted twice until then, which can refuse another for that
// moment, never admit one too many.
func (s *Service) agentFiling(ctx context.Context, nt *tickets.NewTicket, filing *Filing) (filed func(), err error) {
	s.budgetMu.Lock()
	n, err := s.o.Tickets.CountOutstandingAgentCreated(ctx)
	if err != nil {
		s.budgetMu.Unlock()
		return nil, err
	}
	n += s.filing
	full := n >= s.o.Config.Current().AutonomyBudget()
	tellNow := full && !s.budgetFull
	s.budgetFull = full
	if !full {
		s.filing++
	}
	s.budgetMu.Unlock()
	if tellNow && s.o.Teller != nil {
		s.o.Teller.TellUser(ctx, fmt.Sprintf("agents have filed %d outstanding tickets, the budget (%d per agent slot): further filings are refused until some finish",
			n, s.o.Config.Current().Autonomy.TicketsPerAgent))
	}
	if full {
		return nil, ErrBudget
	}
	nt.Assignee = ""
	if !filing.AuditPaydown && s.o.Autonomy != nil && s.o.Autonomy.Autonomous(ctx) {
		nt.Assignee = s.o.User
	}
	return func() {
		s.budgetMu.Lock()
		defer s.budgetMu.Unlock()
		s.filing--
	}, nil
}

// User resolves an assignee as given: Me is slop-bot's user.
func (s *Service) User(id string) tickets.UserID {
	if id == Me {
		return s.o.User
	}
	return tickets.UserID(id)
}

// List is the tickets q matches.
func (s *Service) List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error) {
	return tickets.ListAll(ctx, s.o.Tickets, q)
}

// Ticket is one ticket, with its comments and open blockers.
func (s *Service) Ticket(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	return s.o.Tickets.Get(ctx, id)
}

// Get is one ticket and its blocker edges both ways.
func (s *Service) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, *tickets.BlockerSet, error) {
	t, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	bs, err := s.o.Tickets.Blockers(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return t, bs, nil
}

// Discussions is the review stream: the tickets in discussion, with their
// comments, which say what is to be decided.
func (s *Service) Discussions(ctx context.Context) ([]*tickets.Ticket, error) {
	return tickets.ListAll(ctx, s.o.Tickets, &tickets.Query{Statuses: []tickets.Status{tickets.StatusDiscussion}, WithComments: true})
}

// Outstanding is how much of the autonomy budget agents' filings use.
func (s *Service) Outstanding(ctx context.Context) (int, error) {
	return s.o.Tickets.CountOutstandingAgentCreated(ctx)
}

// SpecChange is an edit to a ticket's agent spec: only the fields given
// change, and "" clears one back to the configured default.
type SpecChange struct {
	Harness, Model, Effort *string
}

// specEditAttempts bounds Update's retries of a spec edit: each lost one
// means another edit got in, so a few cover any honest contention.
const specEditAttempts = 5

// Update applies ch, and spec when given, to ticket id as by. The spec edit
// is merged onto a read, so the write is conditional on that read still
// holding (IfAgent), and redone on a fresh one when another edit got in
// between: otherwise each of two partial edits at once would undo the
// other's field.
func (s *Service) Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange, spec *SpecChange) (*tickets.Ticket, error) {
	// Check the whole edit before applying any of it: the chart decides a
	// workflow status, and the rest of the change is validated first.
	handledStatus, statusEvent, err := s.workflowStatusChange(ctx, by, id, ch)
	if err != nil {
		return nil, err
	}
	if !handledStatus {
		return s.updatePlain(ctx, by, id, ch, spec)
	}
	// Leave the caller's change intact: the daemon builds its notice summary
	// from it after this returns.
	workflowCh := *ch
	comment := workflowCh.Comment
	// The status event carries the decision about waiting tickets.
	workflowCh.Status, workflowCh.Comment, workflowCh.Dependents = nil, nil, nil
	if err := s.checkWorkflowConditions(ctx, id, ch); err != nil {
		return nil, err
	}
	if comment != nil {
		if err := tickets.CheckComment(by, *comment); err != nil {
			return nil, err
		}
	}
	if err := s.prepareFields(ctx, by, id, &workflowCh); err != nil {
		return nil, err
	}
	edited := hasChangeFields(&workflowCh) || spec != nil
	if edited {
		if _, err := s.updateFields(ctx, by, id, &workflowCh, spec); err != nil {
			return nil, err
		}
	}
	if err := s.o.Workflow.ApplyStatus(ctx, by, id, statusEvent); err != nil {
		if edited && errors.Is(err, tickets.ErrNeedsDependentsDecision) {
			return nil, fmt.Errorf("%w: %w", ErrRestSaved, err)
		}
		return nil, err
	}
	if comment != nil {
		if _, err := s.Comment(ctx, by, id, *comment); err != nil {
			return nil, err
		}
	}
	t, _, err := s.Get(ctx, id)
	return t, err
}

// checkWorkflowConditions enforces a workflow status change's conditional
// guards before anything else in the edit is written.
func (s *Service) checkWorkflowConditions(ctx context.Context, id ident.TicketID, ch *tickets.TicketChange) error {
	if ch.IfStatus == nil && ch.IfAgent == nil && ch.IfShare == nil && ch.IfVersion == nil {
		return nil
	}
	cur, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return err
	}
	if ch.IfStatus != nil && *ch.IfStatus != cur.Status {
		return fmt.Errorf("%w: it is %s, not %s", tickets.ErrStatusChanged, cur.Status, *ch.IfStatus)
	}
	if ch.IfAgent != nil && *ch.IfAgent != cur.Agent {
		return fmt.Errorf("%w: it is %+v, not %+v", tickets.ErrSpecChanged, cur.Agent, *ch.IfAgent)
	}
	if ch.IfShare != nil && *ch.IfShare != cur.Share {
		return fmt.Errorf("%w: it is %+v, not %+v", tickets.ErrShareChanged, cur.Share, *ch.IfShare)
	}
	if ch.IfVersion != nil && *ch.IfVersion != cur.Version {
		return fmt.Errorf("%w: it is at version %q, not %q", tickets.ErrVersionChanged, cur.Version, *ch.IfVersion)
	}
	return nil
}

func (s *Service) workflowStatusChange(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (bool, tickets.WorkflowEvent, error) {
	if s.o.Workflow == nil || ch.Status == nil {
		return false, nil, nil
	}
	handled, ev, err := s.o.Workflow.StatusChange(ctx, by, id, ch)
	if err != nil && s.workflowOffUnsupported(err) {
		return false, nil, nil
	}
	return handled, ev, err
}

// workflowOffUnsupported treats an older ticket server that has no workflow
// endpoints as having no workflow when the workflow is off; with it on, the
// server has to be upgraded.
func (s *Service) workflowOffUnsupported(err error) bool {
	if !errors.Is(err, api.ErrUnsupported) {
		return false
	}
	return s.o.Config == nil || !s.o.Config.Current().WorkflowDefaultsOn()
}

func (s *Service) updatePlain(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange, spec *SpecChange) (*tickets.Ticket, error) {
	if err := s.prepareFields(ctx, by, id, ch); err != nil {
		return nil, err
	}
	return s.updateFields(ctx, by, id, ch, spec)
}

func (s *Service) prepareFields(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) error {
	if err := s.o.Workflow.Annotate(ctx, by, id, ch); err != nil && !s.workflowOffUnsupported(err) {
		return err
	}
	if ch.Repos == nil {
		return nil
	}
	if err := s.checkRepos(*ch.Repos); err != nil {
		if theirs, readErr := s.othersToWork(ctx, id, ch.Needs); readErr != nil || !theirs {
			return errors.Join(err, readErr)
		}
	}
	return nil
}

func hasChangeFields(ch *tickets.TicketChange) bool {
	return ch.Title != nil || ch.Body != nil || ch.Agent != nil || ch.AutoMerge != nil ||
		ch.Urgent != nil || ch.Background != nil || ch.Repos != nil || ch.Needs != nil || ch.PutOff != nil
}

func (s *Service) updateFields(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange, spec *SpecChange) (*tickets.Ticket, error) {
	if spec == nil {
		return s.o.Tickets.Update(ctx, by, id, ch)
	}
	var err error
	for range specEditAttempts {
		if ch.Agent, ch.IfAgent, err = s.mergedSpec(ctx, id, spec); err != nil {
			return nil, err
		}
		var t *tickets.Ticket
		t, err = s.o.Tickets.Update(ctx, by, id, ch)
		if !errors.Is(err, tickets.ErrSpecChanged) {
			return t, err
		}
	}
	return nil, err
}

// othersToWork reports whether another host works ticket id, or will: its
// needs, as they will be, are not for this one.
func (s *Service) othersToWork(ctx context.Context, id ident.TicketID, needs *[]string) (bool, error) {
	if !s.o.Config.Current().Ticketing.Shared() {
		return false, nil
	}
	t, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if needs == nil {
		needs = &t.Needs
	}
	return s.WorkedOn(t) != "" || s.forAnother(*needs), nil
}

// mergedSpec applies the given fields onto the ticket's current spec, which
// it also returns: the store replaces a spec outright, so a partial edit
// must be completed here.
func (s *Service) mergedSpec(ctx context.Context, id ident.TicketID, in *SpecChange) (merged, was *tickets.AgentSpec, err error) {
	cur, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	// A live agent resumes from the spec saved with it, so an edit would be
	// accepted and then ignored.
	if s.o.Live != nil && s.o.Live.HasLiveAgent(ctx, id) {
		return nil, nil, ErrAgentLive
	}
	if s.o.Config.Current().Ticketing.Shared() {
		if err := hosts.Elsewhere(cur, s.o.Machine); err != nil {
			return nil, nil, err
		}
	}
	spec := cur.Agent
	for _, f := range []struct {
		to   *string
		from *string
	}{{&spec.Harness, in.Harness}, {&spec.Model, in.Model}, {&spec.Effort, in.Effort}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	if err := s.checkSpec(spec); err != nil && !s.forAnother(cur.Needs) {
		return nil, nil, err
	}
	return &spec, &cur.Agent, nil
}

// Assign sets ticket id's assignee as by; Me is slop-bot's user.
func (s *Service) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee string) (*tickets.Ticket, error) {
	return s.o.Tickets.Assign(ctx, by, id, s.User(assignee))
}

// AssignVersion checks the form revision inside the backend write lock.
func (s *Service) AssignVersion(ctx context.Context, by ident.Principal, id ident.TicketID, assignee, version string) error {
	store, ok := s.o.Tickets.(interface {
		AssignVersion(context.Context, ident.Principal, ident.TicketID, tickets.UserID, string) (*tickets.Ticket, error)
	})
	if !ok || version == "" {
		return tickets.ErrInvalid
	}
	_, err := store.AssignVersion(ctx, by, id, s.User(assignee), version)
	return err
}

// Comment comments on ticket id as by.
func (s *Service) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	return s.o.Tickets.Comment(ctx, by, id, body)
}

// AddBlocker makes ticket wait on blocker.
func (s *Service) AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return s.o.Tickets.AddBlocker(ctx, by, ticket, blocker)
}

// RemoveBlocker lifts the edge.
func (s *Service) RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return s.o.Tickets.RemoveBlocker(ctx, by, ticket, blocker)
}

// SpecError says why t's agent spec can't run on this machine, or nil: the
// ticket won't be scheduled until it's fixed. One that another host works,
// or may, isn't this one's to judge.
func (s *Service) SpecError(t *tickets.Ticket) error {
	if s.WorkedOn(t) != "" || (s.o.Config.Current().Ticketing.Shared() && s.UnmetNeeds(t) != "") {
		return nil
	}
	return s.checkSpec(t.Agent)
}

// WorkedOn is the name of the other host that works t; "" when none does.
func (s *Service) WorkedOn(t *tickets.Ticket) string {
	if !s.o.Config.Current().Ticketing.Shared() || t.Status.Terminal() {
		return ""
	}
	return hosts.Other(t, s.o.Machine)
}

// UnmetNeeds says why t won't start on this host: it needs what the host
// doesn't have (hosts.Lacks). Blank when it can, or when it isn't waiting for a host:
// it has ended, or a machine (this one, before its needs changed, or
// another) already works it. Nor does one start here that the host let go of
// for another to work.
func (s *Service) UnmetNeeds(t *tickets.Ticket) string {
	if t.Status.Terminal() || t.ClaimedBy != "" {
		return ""
	}
	cfg := s.o.Config.Current()
	if lacks := hosts.Lacks(t, cfg, s.o.Loaded); lacks != "" {
		return lacks
	}
	if s.o.LetGo != nil && s.o.LetGo(t.ID) {
		return fmt.Sprintf("this host let it go for another to work; needing %s brings it back", tickets.HostLabel(cfg.Host.EffectiveName()))
	}
	return ""
}

// OutgrewHost says what t, which this host works, has come to need since it
// was claimed that the host doesn't have; "" for nothing. Its agent carries
// on: whether to move it to a host that has it is the user's to say.
func (s *Service) OutgrewHost(t *tickets.Ticket) string {
	cfg := s.o.Config.Current()
	if !cfg.Ticketing.Shared() || t.Status.Terminal() || t.ClaimedBy != s.o.Machine {
		return ""
	}
	return hosts.Lacks(t, cfg, s.o.Loaded)
}

// Unstartable is a ticket this host can't start, and why (UnmetNeeds).
type Unstartable struct {
	Ticket *tickets.Ticket
	Why    string
}

// Unstartable are the user's tickets that wait for a host providing what
// this one doesn't.
func (s *Service) Unstartable(ctx context.Context) ([]Unstartable, error) {
	ts, err := s.List(ctx, &tickets.Query{
		Statuses: []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen}, Assignee: &s.o.User,
	})
	if err != nil {
		return nil, err
	}
	var out []Unstartable
	for _, t := range ts {
		if why := s.UnmetNeeds(t); why != "" {
			out = append(out, Unstartable{Ticket: t, Why: why})
		}
	}
	return out, nil
}

// checkSpec refuses a spec this machine can't run, at filing or edit time.
func (s *Service) checkSpec(spec tickets.AgentSpec) error {
	cfg := s.o.Config.Current()
	return agentspec.Validate(agentspec.Resolve(spec, cfg), cfg)
}

// checkRepos refuses repos this machine's repo lookup doesn't have, or a
// repo named twice, at filing or edit time. Accepted, they would fail the
// worktree creation for every repo of the ticket, the good ones too, and on
// a live ticket be retried on each later ticket event.
func (s *Service) checkRepos(repos []string) error {
	seen := map[string]bool{}
	for _, name := range repos {
		if seen[name] {
			return fmt.Errorf("%w: repo %q is named twice", tickets.ErrInvalid, name)
		}
		seen[name] = true
		if _, ok := s.o.Config.Current().Repo(name); !ok && strings.TrimSpace(name) != "" {
			return fmt.Errorf("%w: repo %q isn't in this machine's config (repos: %s)", tickets.ErrInvalid, name, s.repoNames())
		}
	}
	return nil
}

func (s *Service) repoNames() string {
	repos := s.o.Config.Current().Repos
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		names = append(names, r.Name)
	}
	if len(names) == 0 {
		return "none configured"
	}
	return strings.Join(names, ", ")
}

// ErrDeleteUnsupported says the active ticketing system can't delete tickets
// here (for example a GitHub projection): cancel the ticket instead.
var ErrDeleteUnsupported = errors.New("tickets: this ticketing system doesn't support deleting tickets; cancel it instead")

// ErrGitHubBacked refuses deleting a GitHub issue's ticket while
// ticketing.safe_github_backed_ticket_deletion is on: the issue would
// stay, and come back at the next sync.
var ErrGitHubBacked = errors.New("the ticket is a GitHub issue's copy, so deleting it here would leave the issue: " +
	"close the issue on GitHub instead, and slop-bot follows")

// deleter is a TicketingSystem that can remove a ticket outright.
type deleter interface {
	Delete(ctx context.Context, by ident.Principal, id ident.TicketID, opts *tickets.DeleteOptions) error
}

// Delete removes a ticket, user-only and only when no agent is live on it,
// as the safe deletion settings allow. Its answer is what the user should
// know of a delete that went through: for a GitHub issue's ticket, that
// the issue stays.
func (s *Service) Delete(ctx context.Context, by ident.Principal, id ident.TicketID) (string, error) {
	if !by.IsUser() {
		return "", tickets.ErrUserOnly
	}
	if s.o.Live != nil && s.o.Live.HasLiveAgent(ctx, id) {
		return "", fmt.Errorf("%w: ticket %s has a live agent; stop it first", ErrAgentLive, id)
	}
	d, ok := s.o.Tickets.(deleter)
	if !ok {
		return "", ErrDeleteUnsupported
	}
	cfg := s.o.Config.Current()
	var note string
	if cfg.Ticketing.System == config.TicketingGitHub {
		if cfg.SafeGitHubDeletion() {
			return "", fmt.Errorf("%w. %s", ErrGitHubBacked, refusedBy(config.KeySafeGitHubDeletion))
		}
		note = fmt.Sprintf("Deleted slop-bot's copy of %s only: the issue stays on GitHub. The next sync that sees it change "+
			"there, or a ticket that depends on it, imports it again under the same id, with a fresh history.", id)
	}
	err := d.Delete(ctx, by, id, &tickets.DeleteOptions{UnblockWaiting: !cfg.SafeLinkedDeletion()})
	if errors.Is(err, tickets.ErrWaitedOn) {
		return "", fmt.Errorf("%w. Cancel it instead, or remove it as their blocker first. %s", err, refusedBy(config.KeySafeLinkedDeletion))
	}
	if err != nil {
		return "", err
	}
	return note, nil
}

// refusedBy names the setting that refused a delete, and how the user
// changes it.
func refusedBy(key string) string {
	return fmt.Sprintf("%s is on, which refuses it. To allow it, turn the setting off on the management page's Settings "+
		"(/?view=settings), or set it to false in the config file and run `slop-bot config reload`.", key)
}
