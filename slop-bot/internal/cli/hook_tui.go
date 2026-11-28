package cli

import (
	"context"
	"errors"
	"io"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	sbharness "github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/ident"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
)

// hookTUICmd is `slop-bot hook tui <session> <event>`, the hook a TUI
// harness's profile installs for each of its hook events: it relays the
// payload on stdin to the daemon, which hands it to the session's
// conversation, and prints the reply for the harness to read.
//
// When the daemon can't answer (it is restarting, say), it answers for it
// with the profile's offline reply: the harness's defaults, but a merge the
// guard's classifier recognises is still refused. It fails, printing
// nothing, only when it can't do that either, and the profile's own
// fallback (agy's `|| printf ...`) applies.
func (a *app) hookTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui <session> <event>",
		Short: "Relay a TUI harness's hook to its conversation in the daemon",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			session, event := args[0], args[1]
			payload := []byte{}
			if a.deps.Stdin != nil {
				var err error
				if payload, err = io.ReadAll(a.deps.Stdin); err != nil {
					return err
				}
			}
			reply, err := a.relayHook(cmd.Context(), session, event, payload)
			if err != nil {
				p, ok := tuiProfile(session)
				if !ok {
					return err
				}
				if reply, err = p.Offline(cmd.Context(), event, payload, offlineGuard(err)); err != nil {
					return err
				}
			}
			_, err = cmd.OutOrStdout().Write(reply)
			return err
		},
	}
}

// relayHook puts the hook to the daemon, as the agent.
func (a *app) relayHook(ctx context.Context, session, event string, payload []byte) ([]byte, error) {
	if a.deps.Token == "" {
		return nil, errors.New("hook tui: no agent token: it runs from an agent's session")
	}
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, hookAskTimeout)
	defer cancel()
	out, err := control.Call(ctx, c, api.HookTUIRoute, &api.HookTUI{Session: session, Event: event, Payload: payload})
	if err != nil {
		return nil, err
	}
	return out.Reply, nil
}

// tuiProfile is the profile of the TUI harness a session is named for, so
// the hook can answer for the daemon (tuidriver.Profile.Offline).
func tuiProfile(session string) (*tuidriver.Profile, bool) {
	d, ok := registry.Builtin.ForSession(session)
	if !ok {
		return nil, false
	}
	for _, dr := range d.Drivers {
		if dr.Profile != nil {
			return dr.Profile(), true
		}
	}
	return nil, false
}

// offlineGuard is the merge guard without the daemon: a merge is refused,
// since nothing can say it's authorised, and everything else may run.
func offlineGuard(why error) sbharness.ToolGate {
	return &unreachableGate{cl: offlineClassifier(), why: why}
}

type unreachableGate struct {
	cl  *mergeguard.Classifier
	why error
}

// Check implements sbharness.ToolGate; there is no daemon to say who asks.
func (g *unreachableGate) Check(ctx context.Context, _ ident.Principal, call *sbharness.Call) *sbharness.ToolVerdict {
	v := mergeguard.Unreachable(ctx, g.cl, call, g.why)
	return &sbharness.ToolVerdict{Allow: v.Allow, Reason: v.Reason}
}
