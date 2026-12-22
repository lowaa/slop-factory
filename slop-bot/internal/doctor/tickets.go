package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/remote"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// checkTicketServer checks that the slop-tickets server answers and takes
// this machine's token. The running daemon says so itself.
func (d *Doctor) checkTicketServer(ctx context.Context, cfg *config.Config) {
	if !cfg.Ticketing.Shared() || d.opts.InDaemon || d.opts.Paths == nil {
		return
	}
	const group, name = "tickets", "server"
	user, err := cfg.UserName()
	var machine ident.MachineID
	var ok bool
	if err == nil {
		machine, ok, err = state.ReadMachineID(ctx, d.opts.Paths.StateDB())
	}
	switch {
	case err != nil:
		d.add(group, name, Fail, err.Error(), "")
		return
	case !ok:
		d.add(group, name, Warn, "this machine has no id yet, so its token can't be checked",
			"start slop-bot once: `slop-bot health` then shows the id to create the token for")
		return
	}
	sys, err := remote.Open(&remote.Options{URL: cfg.Ticketing.URL, TokenFile: cfg.Ticketing.TokenFile,
		User: tickets.UserID(user), Machine: machine, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	if err == nil {
		defer func() { _ = sys.Close() }()
		err = sys.Check(ctx)
	}
	if err != nil {
		d.add(group, name, Fail, err.Error(), d.ticketServerFix(err, cfg, user, machine))
		return
	}
	d.add(group, name, Pass, fmt.Sprintf("%s takes this machine's token (%s on %s)", cfg.Ticketing.URL, user, machine), "")
}

func (d *Doctor) ticketServerFix(err error, cfg *config.Config, user string, machine ident.MachineID) string {
	create := fmt.Sprintf("on the server's host, `slop-tickets token create --user %s --machine %s --name %s`, and put what it prints in %s (chmod 600)",
		user, machine, cfg.Host.EffectiveName(), cfg.Ticketing.TokenFile)
	switch {
	case errors.Is(err, client.ErrAddress):
		return "correct ticketing.url in " + d.opts.ConfigFile
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, remote.ErrWrongToken), errors.Is(err, api.ErrUnauthenticated):
		return create
	case errors.Is(err, remote.ErrTokenFile):
		return "correct " + cfg.Ticketing.TokenFile + ": it holds the token alone, belongs to you, and only you can read it (chmod 600)"
	}
	return "check that slop-tickets runs there (`systemctl --user status slop-tickets`) and that this host reaches " + cfg.Ticketing.URL
}
