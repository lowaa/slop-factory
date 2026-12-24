// Package adapter is what every harness adapter shares, embedded as Base:
// how it finds its binary, the environment its agents get, and its logger
// and clock.
package adapter

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/agentproc"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/rpchost"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Base is embedded by each adapter.
type Base struct {
	// Binary is the harness's executable; "" finds the descriptor's on PATH.
	Binary string
	// Environ is the base environment; nil means os.Environ.
	Environ func() []string
	Logger  *slog.Logger
	Clock   clock.Clock
	// RPC, when set, runs the harness's processes in sessions of their
	// own (rpchost); nil runs them as the daemon's children.
	RPC *rpchost.Host
}

// Launcher is how agent's process is started: in its own session on RPC,
// or, nil, as a child.
func (b *Base) Launcher(agent ident.AgentID) rpcdriver.Launcher {
	if b.RPC == nil {
		return nil
	}
	return func(ctx context.Context, spec *harness.LaunchSpec) (rpcdriver.Process, error) {
		p, err := b.RPC.Start(ctx, agent, spec)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
}

// Hosted says the harness's sessions outlive the daemon: they run on
// RPC, and Adopt takes them up (Capabilities.OutlivesDaemon).
func (b *Base) Hosted() bool { return b.RPC != nil }

// AdoptRPC takes up agent's session on RPC, which another daemon let go of,
// with opts' bare codec (rpcdriver.Adopt): harness.ErrNoSession when
// there is none. A session that is there but can't be taken up is ended,
// and reported as none, so the agent is resumed by id rather than left
// beside a harness nobody reads.
func (b *Base) AdoptRPC(ctx context.Context, agent ident.AgentID, opts *rpcdriver.Options) (harness.Conversation, error) {
	if b.RPC == nil {
		return nil, harness.ErrNoSession
	}
	p, h, err := b.RPC.Adopt(ctx, agent)
	if err != nil {
		return nil, err
	}
	conv, err := rpcdriver.Adopt(ctx, opts, p, h)
	if err != nil {
		p.Kill()
		p.Release()
		return nil, fmt.Errorf("%w: %w", harness.ErrNoSession, err)
	}
	return conv, nil
}

// SteeringCapabilities are a structured harness's that can be steered
// mid-turn: its sessions outlive the daemon when they're Hosted.
func (b *Base) SteeringCapabilities() harness.Capabilities {
	return harness.Capabilities{Files: harness.FileCapabilities{NativeImages: true, ToolFiles: true}, MidTurnSteer: true, OutlivesDaemon: b.Hosted()}
}

// Adopter is Features' Adopt for the harness d drives with driver: it
// takes up a session with a codec from bare, which has the harness's own
// parts of the codec's configuration and gets the rest from the handoff.
// It is nil when the harness's sessions aren't hosted, so don't outlive
// the daemon.
func Adopter[C rpcdriver.Codec](b *Base, d *registry.Descriptor, driver string, bare func() C) func(context.Context, ident.AgentID, string) (harness.Conversation, error) {
	if !b.Hosted() {
		return nil
	}
	return func(ctx context.Context, agent ident.AgentID, _ string) (harness.Conversation, error) {
		return b.AdoptRPC(ctx, agent, &rpcdriver.Options{
			Harness: d.Name, Driver: driver, Codec: bare(), Logger: b.Logger, Clock: b.Clock, Tested: d.Tested,
		})
	}
}

// LookPath is the executable to run for d.
func (b *Base) LookPath(d *registry.Descriptor) (string, error) {
	if b.Binary != "" {
		return b.Binary, nil
	}
	return exec.LookPath(d.Binary)
}

// ToolBinary is LookPath for a driver of d that only runs its harness as a
// coding agent, so refuses a ws for text alone (harness.RefuseText).
func (b *Base) ToolBinary(d *registry.Descriptor, driver string, ws *harness.Workspace) (string, error) {
	if err := harness.RefuseText(d.Name, driver, ws); err != nil {
		return "", err
	}
	return b.LookPath(d)
}

// Env is the environment d gives ws's agent: the base, cleaned by
// agentproc.AgentEnv (d's own API keys only, and only opted in), with the
// harness's own settings in set and then the workspace's Env on top, so the
// agent token and the like always win.
func (b *Base) Env(d *registry.Descriptor, ws *harness.Workspace, set map[string]string) []string {
	environ := b.Environment()
	// Sized from one length: a sum of two could overflow (CodeQL's
	// go/allocation-size-overflow), and the map grows for ws.Env anyway.
	all := make(map[string]string, len(set))
	maps.Copy(all, set)
	maps.Copy(all, ws.Env)
	return agentproc.AgentEnv(&agentproc.EnvOptions{
		Base: environ(), Keys: registry.Builtin.APIKeys(d, ws.APIKeyOptIn), Set: all,
	})
}

// Environment is the base environment, os.Environ when none was given:
// what the agents' environment is built from, and where a transcript
// reader looks for the harness's config directory.
func (b *Base) Environment() func() []string {
	if b.Environ == nil {
		return os.Environ
	}
	return b.Environ
}
