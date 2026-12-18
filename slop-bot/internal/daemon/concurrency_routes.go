package daemon

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// concurrencyLimits is the limits the pools admit by, and the user's
// runtime overrides of them (concurrency.Limits).
type concurrencyLimits interface {
	ConcurrencySettings() []config.Setting
	SetConcurrency(ctx context.Context, by ident.Principal, values map[string]int) error
	ResetConcurrency(ctx context.Context, by ident.Principal, keys []string) error
}

// concurrencyRoutes show and change the concurrency limits. A change is
// read at the pools' next admission; the scheduler is kicked so agents a
// raised limit has room for start now, not at the next ticket event.
type concurrencyRoutes struct {
	limits    concurrencyLimits
	scheduler interface{ Kick() }
}

func (cr *concurrencyRoutes) register(s *control.Server) {
	control.Handle(s, api.ConcurrencyRoute, cr.show)
	control.Handle(s, api.SetConcurrencyRoute, cr.set)
	control.Handle(s, api.ResetConcurrencyRoute, cr.reset)
}

func (cr *concurrencyRoutes) show(*control.Request, *api.None) (*api.Concurrency, error) {
	return &api.Concurrency{Settings: apiSettings(cr.limits.ConcurrencySettings())}, nil
}

func (cr *concurrencyRoutes) set(r *control.Request, in *api.ConcurrencySet) (*api.Concurrency, error) {
	if err := cr.limits.SetConcurrency(r.Context(), r.By, in.Set); err != nil {
		return nil, err
	}
	cr.scheduler.Kick()
	return cr.show(r, nil)
}

func (cr *concurrencyRoutes) reset(r *control.Request, in *api.ConcurrencyReset) (*api.Concurrency, error) {
	if err := cr.limits.ResetConcurrency(r.Context(), r.By, in.Keys); err != nil {
		return nil, err
	}
	cr.scheduler.Kick()
	return cr.show(r, nil)
}
