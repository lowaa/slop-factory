package service

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// ErrBusy means another reload hasn't finished.
var ErrBusy = errors.New("service: another reload is in progress")

// Change is what a reload did about one kind.
type Change string

const (
	// Loaded means the kind has a provider that is new or has changed.
	Loaded Change = "loaded"
	// Kept means the same provider goes on, without being loaded again.
	Kept Change = "kept"
	// Off means no profile is selected.
	Off Change = "off"
)

// Applied is one profile in use after a reload, or a kind that is off.
type Applied struct {
	Kind    config.Kind `json:"kind"`
	Change  Change      `json:"change"`
	Profile string      `json:"profile,omitempty"`
	// Uses is the profile and where its data goes, for a person.
	Uses    string `json:"uses,omitempty"`
	OffHost bool   `json:"off_host"`
	// Reason is why a kept provider isn't ready at the moment, if it isn't.
	Reason provider.Reason `json:"reason,omitempty"`
}

// Problem is why a profile kept a reload from being applied.
type Problem struct {
	Kind    config.Kind     `json:"kind"`
	Profile string          `json:"profile"`
	Model   string          `json:"model"`
	Reason  provider.Reason `json:"reason"`
	Status  int             `json:"status,omitempty"`
}

// ReloadError is a reload that wasn't applied because of its providers.
type ReloadError struct{ Problems []*Problem }

func (e *ReloadError) Error() string {
	errs := make([]error, 0, len(e.Problems))
	for _, p := range e.Problems {
		errs = append(errs, &provider.Error{Kind: p.Kind, Profile: p.Profile, Reason: p.Reason, Status: p.Status})
	}
	return errors.Join(errs...).Error()
}

// Reload reads the configuration again and loads what has changed. Only if
// all of it works does it take over, from the next utterance or reply on:
// those in progress finish with the providers they began with, which are
// closed after the last of them. On any error nothing has changed.
func (s *Service) Reload(ctx context.Context) ([]*Applied, error) {
	alone := s.changing.TryLock()
	if alone {
		defer s.changing.Unlock()
	}
	s.mu.Lock()
	before := s.set // which only the holder of changing replaces or closes
	s.mu.Unlock()
	if before == nil {
		return nil, ErrLoading
	}
	if !alone {
		return nil, ErrBusy
	}
	cfg, err := s.reread()
	if err != nil {
		return nil, err
	}
	next, err := s.builder.Build(ctx, cfg, before)
	if err != nil {
		return nil, fmt.Errorf("loading the providers: %w", err)
	}
	applied, err := s.judge(ctx, cfg, next)
	if err != nil {
		if closing := next.Close(); closing != nil {
			s.log.Warn("closing a provider that wasn't used", "err", closing)
		}
		s.log.Warn("configuration not reloaded", "err", err)
		return nil, err
	}
	s.mu.Lock()
	s.cfg, s.set = cfg, next
	s.mu.Unlock()
	if s.applied != nil {
		s.applied(cfg)
	}
	s.logEntries(next)
	s.log.Info("configuration reloaded", "local_only", *cfg.LocalOnly)
	if err := before.Close(); err != nil {
		s.log.Warn("closing a replaced provider", "err", err)
	}
	return applied, nil
}

// judge asks each of next's providers whether it works. One that was kept
// may not: the reload didn't cause that, and shouldn't be held up by it.
func (s *Service) judge(ctx context.Context, cfg *config.Config, next *provider.Set) ([]*Applied, error) {
	asking, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	entries := next.Entries()
	answers := make([]error, len(entries))
	var asked sync.WaitGroup
	for i, e := range entries {
		asked.Go(func() { answers[i] = ready(asking, e) })
	}
	asked.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	byKind := map[config.Kind][]*Applied{}
	failed := &ReloadError{}
	for i, e := range entries {
		p := e.Profile
		a := &Applied{Kind: p.Kind, Change: Loaded, Profile: p.Name, Uses: p.Describe(), OffHost: p.Destination().OffHost}
		if e.Kept {
			a.Change = Kept
		}
		byKind[p.Kind] = append(byKind[p.Kind], a)
		if answers[i] == nil {
			continue
		}
		a.Reason = provider.ReasonOf(answers[i])
		if !e.Kept {
			problem := &Problem{Kind: p.Kind, Profile: p.Name, Model: p.Model, Reason: a.Reason}
			var known *provider.Error
			if errors.As(answers[i], &known) {
				problem.Status = known.Status
			}
			failed.Problems = append(failed.Problems, problem)
		}
	}
	if len(failed.Problems) > 0 {
		return nil, failed
	}
	var applied []*Applied
	for _, kind := range config.Kinds() {
		if byKind[kind] == nil {
			applied = append(applied, &Applied{Kind: kind, Change: Off})
		}
		applied = append(applied, byKind[kind]...)
	}
	return applied, nil
}
