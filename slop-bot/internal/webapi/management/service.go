package management

import (
	"context"
	"crypto/sha256"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"google.golang.org/protobuf/proto"
)

type Service struct {
	Tickets  *ticketsvc.Service
	Agents   *agents.Manager
	Live     *liveconfig.Live
	Loaded   func(string) bool
	Receipts *state.TicketReceipts
	Backend  string
	Sharing  *sharing.Service
}

// Bind retries to the backend, operation and exact fields. Finish an
// accepted submission even if the browser loses the HTTP response.
func (s *Service) submit(ctx context.Context, key string, msg proto.Message, write func(context.Context) (string, error)) (string, error) {
	if strings.TrimSpace(key) == "" || len(key) > 128 {
		return "", tickets.ErrInvalid
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		return "", err
	}
	scope := s.Backend + "\x00" + string(msg.ProtoReflect().Descriptor().FullName()) + "\x00"
	hash := sha256.Sum256(append([]byte(scope), wire...))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return s.Receipts.Once(ctx, key, hash[:], func() (string, error) { return write(ctx) })
}

func spec(in *pb.Spec) tickets.AgentSpec {
	return tickets.AgentSpec{Harness: in.GetHarness(), Model: in.GetModel(), Effort: in.GetEffort()}
}

func (s *Service) available(name string) bool {
	if name == "" {
		name = s.Live.Current().DefaultHarness
	}
	return s.Loaded(name)
}

func (s *Service) CreateTicket(ctx context.Context, in *pb.CreateTicketRequest) (*pb.CreateTicketResponse, error) {
	id, err := s.submit(ctx, in.RequestId, in, func(ctx context.Context) (string, error) {
		if !s.available(in.Spec.GetHarness()) {
			return "", liveconfig.ErrNotLoaded
		}
		nt := &tickets.NewTicket{Title: in.Title, Body: in.Body, Status: tickets.Status(in.Status), Repos: in.Repos, Agent: spec(in.Spec), AutoMerge: in.AutoMerge, Background: in.Background, Needs: in.Needs}
		for _, id := range in.BlockedOn {
			nt.BlockedOn = append(nt.BlockedOn, ident.TicketID(id))
		}
		decision, err := s.Tickets.NewWorkflow(ctx, ident.UserPrincipal(), &ticketsvc.WorkflowRequest{Choice: in.Workflow, Repos: in.Repos})
		if err != nil {
			return "", err
		}
		nt.Workflow = decision.Row
		t, err := s.Tickets.Create(ctx, ident.UserPrincipal(), nt, &ticketsvc.Filing{Assign: in.Assign})
		if err != nil {
			return "", err
		}
		return string(t.ID), nil
	})
	return result(&pb.CreateTicketResponse{Id: id}, err)
}

func (s *Service) CommentTicket(ctx context.Context, in *pb.CommentTicketRequest) (*pb.CommentTicketResponse, error) {
	id, err := s.submit(ctx, in.RequestId, in, func(ctx context.Context) (string, error) {
		comment, err := s.Tickets.Comment(ctx, ident.UserPrincipal(), ident.TicketID(in.Id), in.Body)
		if err != nil {
			return "", err
		}
		return comment.ID, nil
	})
	return result(&pb.CommentTicketResponse{Id: id}, err)
}

func (s *Service) EditTicket(ctx context.Context, in *pb.EditTicketRequest) (*pb.EditTicketResponse, error) {
	ch := &tickets.TicketChange{Title: in.Title, Body: in.Body, WithChildren: in.WithChildren, AutoMerge: in.AutoMerge, Background: in.Background, IfVersion: &in.Version}
	if in.Repos != nil {
		ch.Repos = &in.Repos.Names
	}
	if in.Needs != nil {
		ch.Needs = &in.Needs.Labels
	}
	if in.PutOff != nil {
		ch.PutOff = &tickets.PutOffChange{PutOff: in.PutOff.On, Reason: in.PutOff.Reason}
	}
	if in.Status != nil {
		cur, err := s.Tickets.Ticket(ctx, ident.TicketID(in.Id))
		if err != nil {
			return nil, rpcError(err)
		}
		to := tickets.Status(*in.Status)
		if cur.Status == tickets.StatusDiscussion || (to != tickets.StatusPreparing && to != tickets.StatusOpen && to != tickets.StatusCancelled) {
			return nil, rpcError(tickets.ErrNotPermitted)
		}
		ch.Status = &to
	}
	if d := in.Dependents; d != nil {
		ch.Dependents = tickets.NewDependentsDecision(d.Choice, d.ReplaceWith, d.Expect)
	}
	var change *ticketsvc.SpecChange
	if a := in.Spec; a != nil {
		if !s.available(a.Harness) {
			return nil, rpcError(liveconfig.ErrNotLoaded)
		}
		change = &ticketsvc.SpecChange{Harness: &a.Harness, Model: &a.Model, Effort: &a.Effort}
	}
	_, err := s.Tickets.Update(ctx, ident.UserPrincipal(), ident.TicketID(in.Id), ch, change)
	return result(&pb.EditTicketResponse{}, err)
}

func (s *Service) AssignTicket(ctx context.Context, in *pb.AssignTicketRequest) (*pb.AssignTicketResponse, error) {
	err := s.Tickets.AssignVersion(ctx, ident.UserPrincipal(), ident.TicketID(in.Id), in.Assignee, in.Version)
	return result(&pb.AssignTicketResponse{}, err)
}

func (s *Service) ChangeBlocker(ctx context.Context, r *pb.ChangeBlockerRequest) (*pb.ChangeBlockerResponse, error) {
	change := s.Tickets.AddBlocker
	if r.Remove {
		change = s.Tickets.RemoveBlocker
	}
	_, err := change(ctx, ident.UserPrincipal(), ident.TicketID(r.Id), ident.TicketID(r.Blocker))
	return result(&pb.ChangeBlockerResponse{}, err)
}

func (s *Service) MoveTicket(ctx context.Context, in *pb.MoveTicketRequest) (*pb.MoveTicketResponse, error) {
	if in.Agent == "" || in.Version == "" {
		return nil, rpcError(tickets.ErrInvalid)
	}
	_, err := s.Agents.Move(ctx, ident.UserPrincipal(), &agents.MoveRequest{Ticket: ident.TicketID(in.Id), IfAgent: ident.AgentID(in.Agent), IfVersion: &in.Version, Spec: spec(in.Spec), Why: "moved by the user"})
	return result(&pb.MoveTicketResponse{}, err)
}

func (s *Service) ChangeConcurrency(ctx context.Context, r *pb.ChangeConcurrencyRequest) (*pb.ChangeConcurrencyResponse, error) {
	v := r.Expected
	expected := &config.Setting{Key: v.GetKey(), Value: v.GetValue(), Source: config.Source(v.GetSource())}
	err := s.Live.OverrideConcurrency(ctx, ident.UserPrincipal(), expected, r.Value)
	if err == nil {
		s.Agents.Kick()
	}
	return result(&pb.ChangeConcurrencyResponse{}, err)
}

func (s *Service) ChangeDeletionSafety(ctx context.Context, r *pb.ChangeDeletionSafetyRequest) (*pb.ChangeDeletionSafetyResponse, error) {
	v := r.Expected
	expected := &config.Setting{Key: v.GetKey(), Value: strconv.FormatBool(v.GetOn()), Source: config.Source(v.GetSource())}
	err := s.Live.OverrideSwitch(ctx, ident.UserPrincipal(), expected, r.On)
	return result(&pb.ChangeDeletionSafetyResponse{}, err)
}

func (s *Service) ChangeWorkflowDefault(ctx context.Context, r *pb.ChangeWorkflowDefaultRequest) (*pb.ChangeWorkflowDefaultResponse, error) {
	v := r.Expected
	expected := &config.Setting{Key: config.KeyWorkflowEnabled, Value: strconv.FormatBool(v.GetOn()), Source: config.Source(v.GetSource())}
	err := s.Live.OverrideSwitch(ctx, ident.UserPrincipal(), expected, r.On)
	return result(&pb.ChangeWorkflowDefaultResponse{}, err)
}

func (s *Service) PreviewShare(ctx context.Context, in *pb.PreviewShareRequest) (*pb.PreviewShareResponse, error) {
	p, err := s.Sharing.Preview(ctx, ident.UserPrincipal(), ident.TicketID(in.Id), &sharing.Request{Issue: int(in.Issue), PrivateRepo: in.PrivateRepo})
	if err != nil {
		return nil, rpcError(err)
	}
	return &pb.PreviewShareResponse{
		Project: p.Project, Private: p.Private, Issue: int64(p.Issue), IssueTitle: p.IssueTitle,
		Title: p.Title, Body: p.Body, Comment: p.Comment, Notes: p.Notes, Approval: p.Approval,
	}, nil
}

func (s *Service) ShareTicket(ctx context.Context, in *pb.ShareTicketRequest) (*pb.ShareTicketResponse, error) {
	res, err := s.Sharing.Share(ctx, ident.UserPrincipal(), ident.TicketID(in.Id),
		&sharing.Request{Issue: int(in.Issue), PrivateRepo: in.PrivateRepo, Approval: in.Approval})
	if err != nil {
		return nil, rpcError(err)
	}
	return &pb.ShareTicketResponse{Pending: res.Pending != ""}, nil
}

func (s *Service) UnshareTicket(ctx context.Context, r *pb.UnshareTicketRequest) (*pb.UnshareTicketResponse, error) {
	_, err := s.Sharing.Unshare(ctx, ident.UserPrincipal(), ident.TicketID(r.Id))
	return result(&pb.UnshareTicketResponse{}, err)
}
