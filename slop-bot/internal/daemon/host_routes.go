package daemon

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// hostService is what the host routes use of the agent manager.
type hostService interface {
	Cordon(ctx context.Context, by ident.Principal) (*agents.HostReport, error)
	Drain(ctx context.Context, by ident.Principal, timeout time.Duration) (*agents.HostReport, error)
	Uncordon(ctx context.Context, by ident.Principal) (*agents.HostReport, error)
}

// hostReader says whether the host is in service.
type hostReader interface {
	Host(ctx context.Context) (*agents.HostReport, error)
}

// hostRoutes take the host out of service, and put it back.
type hostRoutes struct{ host hostService }

func (hr *hostRoutes) register(s *control.Server) {
	control.Handle(s, api.CordonRoute, func(r *control.Request, _ *api.None) (*api.HostChange, error) {
		return hostChange(hr.host.Cordon(r.Context(), r.By))
	})
	control.Handle(s, api.DrainRoute, func(r *control.Request, in *api.HostDrain) (*api.HostChange, error) {
		return hostChange(hr.host.Drain(r.Context(), r.By, time.Duration(in.TimeoutMS)*time.Millisecond))
	})
	control.Handle(s, api.UncordonRoute, func(r *control.Request, _ *api.None) (*api.HostChange, error) {
		return hostChange(hr.host.Uncordon(r.Context(), r.By))
	})
}

func hostChange(r *agents.HostReport, err error) (*api.HostChange, error) {
	if err != nil {
		return nil, err
	}
	return &api.HostChange{Host: *apiHost(r), Changed: r.Changed}, nil
}

func apiHost(r *agents.HostReport) *api.Host {
	h := &api.Host{State: string(r.State), Since: r.Since}
	if r.State != state.HostDraining {
		return h
	}
	h.Agents = len(r.Left) + len(r.Paused)
	if r.Drained() {
		h.State, h.Since = api.HostDrained, r.DrainedAt
		return h
	}
	h.Deadline = r.Deadline
	for _, a := range r.Left {
		h.Left = append(h.Left, api.HostAgent{Agent: string(a.ID), Ticket: string(a.Ticket), Doing: string(a.Doing), Since: a.Since})
	}
	return h
}

// outOfService is the host for what shows it only when the user has taken
// it out of service; nil when it is in.
func outOfService(r *agents.HostReport) *api.Host {
	if r.State == state.HostInService {
		return nil
	}
	return apiHost(r)
}

// drainOf is how far a drain has got with each of the host's agents.
func drainOf(r *agents.HostReport) map[ident.AgentID]string {
	out := make(map[ident.AgentID]string, len(r.Left)+len(r.Paused))
	for _, a := range r.Left {
		out[a.ID] = string(a.Doing)
	}
	for _, id := range r.Paused {
		out[id] = api.DrainPaused
	}
	return out
}
