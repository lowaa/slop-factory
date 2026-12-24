package daemon

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// tokenResolver is state.db's agents as control's TokenResolver: a token no
// live agent holds is control.ErrUnknownToken, and anything else the lookup
// failing.
type tokenResolver struct {
	agents interface {
		AgentForTokenHash(ctx context.Context, hash string) (ident.Principal, error)
	}
}

func (t tokenResolver) AgentForTokenHash(ctx context.Context, hash string) (ident.Principal, error) {
	p, err := t.agents.AgentForTokenHash(ctx, hash)
	if errors.Is(err, state.ErrNotFound) {
		return p, control.ErrUnknownToken
	}
	return p, err
}

// liveAgents answers ticketsvc.LiveAgents from state.db.
type liveAgents struct {
	agents interface {
		LiveForTicket(ctx context.Context, ticket ident.TicketID) (*state.Agent, error)
	}
}

func (l liveAgents) HasLiveAgent(ctx context.Context, ticket ident.TicketID) bool {
	_, err := l.agents.LiveForTicket(ctx, ticket)
	return err == nil
}

// autonomy is whether agent-filed tickets are worked without a person: the
// runtime switch, or the config's default until it's been flipped.
type autonomy struct {
	settings interface {
		Autonomy(ctx context.Context) (on, set bool, err error)
		SetAutonomy(ctx context.Context, on bool) error
	}
	cfg *config.Config
}

func (a *autonomy) Autonomous(ctx context.Context) bool {
	on, set, err := a.settings.Autonomy(ctx)
	if err != nil || !set {
		return a.cfg.Autonomy.Enabled
	}
	return on
}

func (a *autonomy) set(ctx context.Context, on bool) error { return a.settings.SetAutonomy(ctx, on) }

// healthRoutes says the daemon is up, and which.
type healthRoutes struct {
	webAddr, webOrigin, configFile string
	startedAt                      func() time.Time
	socket                         string
	feed                           interface{ Health() tickets.FeedHealth }
	host                           hostReader
	machine                        ident.MachineID
}

func (h *healthRoutes) register(s *control.Server) {
	control.Handle(s, api.HealthRoute, func(r *control.Request, _ *api.None) (*api.Health, error) {
		out := &api.Health{
			WebAddr: h.webAddr, WebExternalOrigin: h.webOrigin, ConfigFile: h.configFile,
			Version: version.String(), Revision: version.Revision(), APIVersion: api.Version, PID: os.Getpid(), StartedAt: h.startedAt(), Socket: h.socket,
			TicketFeed: feedProblem(h.feed.Health()), Machine: string(h.machine),
		}
		// A state.db that can't be read mustn't fail the one call that says
		// the daemon is up.
		if host, err := h.host.Host(r.Context()); err == nil {
			out.Host = outOfService(host)
		}
		return out, nil
	})
}

// feedProblem is the feed's failure as the API says it; nil when healthy.
func feedProblem(h tickets.FeedHealth) *api.FeedProblem {
	if h.Healthy() {
		return nil
	}
	return &api.FeedProblem{Error: h.Err.Error(), Since: h.Since}
}
