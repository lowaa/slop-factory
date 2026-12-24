package reads

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (s *Service) GetDashboard(ctx context.Context, _ *pb.GetDashboardRequest) (*pb.GetDashboardResponse, error) {
	// Take the watermark first. A concurrent commit may already be visible
	// here and invalidate this snapshot again, but can never fall in a gap.
	seq, err := s.Events.Latest(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	st, err := s.Status(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	now := s.Now()
	out := &pb.GetDashboardResponse{
		Cursor: seq, AsOf: stamp(now), Autonomy: st.Autonomy, Budget: int64(st.Budget),
		Outstanding: int64(st.Outstanding),
	}
	if s.Generation != nil {
		out.RetentionGeneration = s.Generation()
	}
	s.capacity(out, st)
	out.Attention = attention(st.Attention)
	out.Host = host(st.Host)
	if p := st.TicketFeed; p != nil {
		out.TicketsAway = &pb.TicketsAway{Error: display(p.Error), Since: stamp(p.Since)}
	}
	for i := range st.Agents {
		a := agent(&st.Agents[i], now)
		if a.State == string(state.StateWaitingMerge) {
			a.MergeGranted, err = s.Grants.Granted(ctx, ident.TicketID(a.Ticket))
			if err != nil {
				return nil, rpcError(err)
			}
			a.WaitId, err = s.Agents.LatestMove(ctx, ident.AgentID(a.Id))
			if err != nil {
				return nil, rpcError(err)
			}
		}
		out.Agents = append(out.Agents, a)
	}
	// The agents are still there to see, and to steer, without the tickets.
	if err := s.work(ctx, out); errors.Is(err, tickets.ErrUnreachable) {
		if out.TicketsAway == nil {
			out.TicketsAway = &pb.TicketsAway{Error: display(err.Error()), Since: stamp(now)}
		}
	} else if err != nil {
		return nil, rpcError(err)
	}
	if err := s.details(ctx, out); err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

func (s *Service) capacity(out *pb.GetDashboardResponse, st *api.Status) {
	cfg := s.Current()
	for _, v := range st.Settings {
		if slices.Contains([]string{config.KeyMaxActive, config.KeyUrgentMaxActive, config.KeyMaxLive}, v.Key) {
			out.Concurrency = append(out.Concurrency, &pb.ConcurrencySetting{Key: v.Key, Value: v.Value, Source: v.Source})
		}
		if slices.Contains(config.DeletionKeys, v.Key) {
			out.Deletion = append(out.Deletion, &pb.DeletionSetting{Key: v.Key, On: v.Value == "true", Source: v.Source})
		}
		if v.Key == config.KeyWorkflowEnabled {
			out.WorkflowDefault = &pb.WorkflowDefault{On: v.Value == "true", Source: v.Source}
		}
	}
	out.MaxLive = int64(cfg.Concurrency.MaxLive)
	for _, a := range cfg.CommentAuthorLists() {
		row := &pb.GitHubCommentAuthors{Key: display(a.Key()), Repo: display(a.Repo), Set: a.Logins != nil, Source: string(a.Source)}
		if a.Logins != nil {
			row.Logins = slices.Clone(*a.Logins)
		}
		out.GithubCommentAuthors = append(out.GithubCommentAuthors, row)
	}
	for i := range cfg.Repos {
		r := &cfg.Repos[i]
		out.Repositories = append(out.Repositories, &pb.Repository{
			Name: display(r.Name), DebtEnabled: cfg.DebtEnabled(r), OpenDebt: int64(st.Debt[r.Name]),
			WorkflowDefault: r.Workflow.Enabled,
		})
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Harnesses)) {
		var efforts []string
		if d, ok := registry.Builtin.Lookup(name); ok {
			efforts = d.Efforts
		}
		out.Harnesses = append(out.Harnesses, &pb.Harness{Efforts: efforts,
			Name: display(name), Model: display(cfg.Harnesses[name].Model), Loaded: s.Loaded(name),
			IsDefault: name == cfg.DefaultHarness,
		})
	}
	for _, p := range st.Pools {
		out.Pools = append(out.Pools, &pb.Pool{Name: p.Pool, Active: int64(p.Active), Max: int64(p.Max)})
	}
	for _, l := range st.Limits {
		out.Limits = append(out.Limits, &pb.PlanLimit{
			Harness: display(l.Harness), Window: display(l.Window), UsedPercent: l.UsedPercent,
			Threshold: l.Threshold, Held: l.Held, Weekly: l.Weekly, BackgroundHeld: l.BackgroundHeld,
			ReportedAt: stamp(l.ReportedAt), ResetsAt: stamp(l.ResetsAt), LapsesAt: stamp(l.LapsesAt),
		})
	}
	for _, a := range st.Triggers {
		out.Audits = append(out.Audits, &pb.Audit{
			Repo: display(a.Repo), Name: display(a.Name), MergedPrs: int64(a.MergedPRs),
			MergedPrThreshold: int64(a.MergedPRThreshold), ChangedLines: int64(a.ChangedLines),
			ChangedLineThreshold: int64(a.ChangedLineThreshold), LastFiredAt: stamp(a.LastFiredAt),
			NextAllowedAt: stamp(a.NextAllowedAt), OpenTicket: a.OpenTicket, Failed: a.Failed,
		})
	}
}

func (s *Service) work(ctx context.Context, out *pb.GetDashboardResponse) error {
	unfinished := slices.DeleteFunc(tickets.Statuses(), tickets.Status.Terminal)
	ds, err := s.Debt(ctx)
	if err != nil {
		return err
	}
	out.Debt = debts(ds)
	queue, err := tickets.ListAll(ctx, s.Tickets, &tickets.Query{Statuses: unfinished})
	if err != nil {
		return err
	}
	recent, err := s.Completions.RecentlyDone(ctx, 10)
	if err != nil {
		return err
	}
	out.Queue = s.summaries(ctx, queue)
	out.RecentCompletions = s.summaries(ctx, recent)
	return nil
}

func host(h *api.Host) *pb.Host {
	if h == nil {
		return nil
	}
	out := &pb.Host{State: h.State, Since: stamp(h.Since), Deadline: stamp(h.Deadline), Agents: int64(h.Agents)}
	for _, a := range h.Left {
		out.Left = append(out.Left, &pb.HostAgent{Agent: a.Agent, Ticket: a.Ticket, Doing: a.Doing})
	}
	return out
}

// attention is the daemon's own list, by id: the page shows each item's
// details from the lists it already has, redacted as they are. A failing
// check is in none of them, so its item carries its own.
func attention(a *api.Attention) *pb.Attention {
	if a == nil {
		return nil
	}
	return &pb.Attention{Count: int64(a.Count), Items: attentionItems(a.Items),
		UnreadCount: int64(a.UnreadCount), Unread: attentionItems(a.Unread), PutOff: attentionItems(a.PutOff)}
}

func attentionItems(items []api.AttentionItem) []*pb.AttentionItem {
	out := make([]*pb.AttentionItem, 0, len(items))
	for i := range items {
		it := &items[i]
		item := &pb.AttentionItem{Kind: it.Kind, Count: int64(it.Count), Agent: it.Agent, Ticket: it.Ticket,
			Ask: it.Ask, MessageIds: it.Messages, Dependents: it.Dependents}
		if it.Check != "" {
			item.Check, item.Text = display(it.Check), display(it.Text)
		}
		if len(it.Dependents) > 0 {
			item.Text = display(it.Text)
		}
		out = append(out, item)
	}
	return out
}

func (s *Service) details(ctx context.Context, out *pb.GetDashboardResponse) error {
	asks, err := s.Messages.OpenAsks(ctx)
	if err != nil {
		return err
	}
	for _, a := range asks {
		out.Questions = append(out.Questions, question(a))
	}
	msgs, err := s.Messages.UnreadNotices(ctx)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		// CLI reminders quote the entire ask, including permission inputs.
		if m.Kind == state.KindSystem && agents.IsAskReminder(m.Body) {
			m.Body, _, _ = strings.Cut(m.Body, "\n")
		}
		msg := &pb.Message{
			Ticket: string(m.Ticket), Id: m.ID, Sender: string(m.From), Kind: string(m.Kind), Body: display(m.Body),
			CreatedAt: stamp(m.CreatedAt),
		}
		for _, l := range m.Links {
			msg.Links = append(msg.Links, &pb.MessageLink{Label: display(l.Label), Url: l.URL})
		}
		out.Unread = append(out.Unread, msg)
	}
	return nil
}

func question(a *state.Ask) *pb.Question {
	q := &pb.Question{Id: a.ID, Agent: string(a.From), CreatedAt: stamp(a.CreatedAt)}
	if a.Permission != nil {
		q.Permission = true
		q.Question = "Tool permission"
		if safeMetadata(a.Permission.Tool) {
			q.Question = "Permission to run " + a.Permission.Tool
		}
	} else {
		q.Question, q.Options, q.Recommend = display(a.Body), labels(a.Options), display(a.Recommendation)
	}
	return q
}

func agent(a *api.AgentStatus, now time.Time) *pb.Agent {
	return &pb.Agent{Id: a.ID, Ticket: a.Ticket, State: a.State, Since: stamp(a.Since), ElapsedSeconds: max(0, int64(now.Sub(a.Since)/time.Second)),
		Spec: spec(api.AgentSpec{Harness: a.Harness, Model: a.Model, Effort: a.Effort}), Pool: a.Pool, Note: display(a.Note), LastEventAt: optional(a.LastEventAt), LastTool: display(a.LastTool), ParkedAt: optional(a.ParkedAt), OutlivesRestart: a.OutlivesRestart, Drain: a.Drain}
}
