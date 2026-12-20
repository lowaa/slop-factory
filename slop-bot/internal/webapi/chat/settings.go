package chat

import (
	"context"
	"maps"
	"path/filepath"
	"regexp"
	"slices"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/orchestrator"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func (s *Service) GetChatOptions(context.Context, *connect.Request[pb.GetChatOptionsRequest]) (*connect.Response[pb.GetChatOptionsResponse], error) {
	cfg := s.Current()
	out := &pb.GetChatOptionsResponse{DefaultHarness: cfg.DefaultHarness, Capacity: orchestrator.Capacity, QueueLimit: orchestrator.QueueLimit}
	for _, repo := range cfg.Repos {
		out.Repositories = append(out.Repositories, repo.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Harnesses)) {
		hc := cfg.Harnesses[name]
		h := &pb.ChatHarness{Name: name, DefaultModel: reads.Display(hc.Model)}
		if d, ok := registry.Builtin.Lookup(name); ok {
			h.Efforts = d.Efforts
			if h.DefaultModel == "" {
				h.DefaultModel = d.DefaultModel
			}
		}
		if dr := s.Driver(name, hc); dr != nil && !dr.Capabilities().OutlivesDaemon {
			h.Available = true
			caps := dr.Capabilities()
			h.TurnScopedSteer = caps.TurnScopedSteer
			h.NativeImages = caps.Files.NativeImages
			h.ToolFiles = caps.Files.ToolFiles
		}
		out.Harnesses = append(out.Harnesses, h)
	}
	return connect.NewResponse(out), nil
}

var modelName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./:@+\[\]-]{0,255}$`)
var effortName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,31}$`)

func (s *Service) settings(ctx context.Context, scope conversation.Scope, v *pb.ChatSettings) (*conversation.Settings, error) {
	cfg := s.Current()
	a := conversation.Settings{Harness: v.GetHarness(), Model: v.GetModel(), Effort: v.GetEffort(), Mode: v.GetMode()}
	if a.Harness == "" {
		a.Harness = cfg.DefaultHarness
	}
	if (a.Model != "" && !modelName.MatchString(a.Model)) || (a.Effort != "" && !effortName.MatchString(a.Effort)) {
		return nil, conversation.ErrInvalid
	}
	if v.GetTicketWorktree() && (scope.Kind != conversation.Ticket || v.GetRepository() == "") {
		return nil, conversation.ErrInvalid
	}
	if name := v.GetRepository(); name != "" {
		repo, ok := cfg.Repo(name)
		if !ok || (scope.Kind == conversation.Repository && scope.Target != name) {
			return nil, conversation.ErrInvalid
		}
		a.Directory = repo.Path
		if v.TicketWorktree {
			a.Directory = checkout(cfg, scope.Target, name)
		}
	}
	err := s.Runtime.Validate(ctx, &conversation.Conversation{Scope: scope.Kind, Target: scope.Target, Settings: a})
	return &a, err
}

func checkout(cfg *config.Config, target, name string) string {
	return filepath.Join(cfg.WorkspaceDir, worktree.DirName(ident.TicketID(target), name))
}

func (s *Service) view(row *conversation.Conversation) *pb.Chat {
	a := row.Settings
	v := &pb.ChatSettings{Harness: a.Harness, Model: reads.Display(a.Model), Effort: reads.Display(a.Effort), Mode: a.Mode}
	out := &pb.Chat{Id: row.ID, Scope: &pb.ChatScope{Kind: row.Scope, Target: row.Target}, Settings: v,
		Title: reads.Display(row.Title), Pinned: row.Pinned, Archived: row.Archived, Live: row.Live,
		NativeResume: row.NativeID != "", CreatedAt: stamp(row.CreatedAt), Activity: stamp(row.Activity)}
	status := s.Runtime.Status(row.ID)
	if row.Live {
		out.TurnId = status.TurnID
		out.CanSteer = status.CanSteer
		out.Queued = status.Queued
	} else {
		// The idle commit precedes release. Don't offer a new turn until it can start.
		out.Live = status.TurnID != 0
	}
	cfg := s.Current()
	if row.Scope == conversation.Repository {
		_, ok := cfg.Repo(row.Target)
		out.WorkspaceUnavailable = !ok
	}
	if a.Directory != "" {
		for _, repo := range cfg.Repos {
			if a.Directory == repo.Path {
				v.Repository = repo.Name
				return out
			}
			if row.Scope == conversation.Ticket && a.Directory == checkout(cfg, row.Target, repo.Name) {
				v.Repository = repo.Name
				v.TicketWorktree = true
				return out
			}
		}
		out.WorkspaceUnavailable = true
	}
	return out
}
