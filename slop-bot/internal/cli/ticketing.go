package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketmove"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/remote"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var errTicketsDiffer = errors.New("the tickets differ; see the report above")

func (a *app) ticketingCmd() *cobra.Command {
	c := &cobra.Command{Use: "ticketing", Short: "Move this host's tickets to and from a slop-tickets server", Args: cobra.NoArgs}
	c.AddCommand(a.ticketingCheckCmd())
	return c
}

// ticketsMove names the two ends of a move.
type ticketsMove struct{ file, url, tokenFile string }

func (a *app) ticketingCheckCmd() *cobra.Command {
	var mv ticketsMove
	c := &cobra.Command{
		Use:   "check",
		Short: "Compare a tickets.db with the server's tickets, changing neither",
		Long: "Compare every ticket in a tickets.db with the slop-tickets server's: fields, comments, blockers " +
			"both ways and claims. Then check that the ticket of each agent on this host is on the server, and not " +
			"another host's. It changes nothing: it reads copies of tickets.db and state.db. " +
			"Run it while no slop-bot works from either, or what has changed since the move shows as a difference. " +
			"Exits non-zero when anything differs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.deps.Token != "" {
				return withExit(exitNoPerm, errors.New("only the user may check a move"))
			}
			p, err := a.paths()
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(p)
			if err != nil {
				return err
			}
			r, err := a.checkMove(cmd.Context(), p, cfg, &mv)
			if err != nil {
				return err
			}
			if err := a.emit(cmd, r, func(w io.Writer) error { return writeMove(w, r) }); err != nil {
				return err
			}
			if len(r.Differences) > 0 {
				return errTicketsDiffer
			}
			return nil
		},
	}
	c.Flags().StringVar(&mv.file, "file", "", "the tickets.db to compare (default: this host's)")
	c.Flags().StringVar(&mv.url, "url", "", "the server (default: ticketing.url in the config)")
	c.Flags().StringVar(&mv.tokenFile, "token-file", "", "the file with this machine's token (default: ticketing.token_file in the config)")
	return c
}

func writeMove(w io.Writer, r *ticketmove.Report) error {
	out := &errWriter{w: w}
	out.printf("compared %d tickets, %d comments, %d blockers, %d claims and %d agents on this host\n",
		r.Tickets, r.Comments, r.Blockers, r.Claims, r.Agents)
	for _, d := range r.Differences {
		out.printf("- %s\n", d)
	}
	if len(r.Differences) == 0 {
		out.printf("everything is the same\n")
	}
	return out.err
}

// checkMove compares over copies: opening a store migrates it, and a
// slop-bot may be running on this one.
func (a *app) checkMove(ctx context.Context, p *paths.Paths, cfg *config.Config, mv *ticketsMove) (_ *ticketmove.Report, err error) {
	url, tokenFile := cmp.Or(mv.url, cfg.Ticketing.URL), cmp.Or(mv.tokenFile, cfg.Ticketing.TokenFile)
	if url == "" || tokenFile == "" {
		return nil, withExit(exitUsage, errors.New("which server? give --url and --token-file, or set ticketing.url and ticketing.token_file"))
	}
	user, err := cfg.UserName()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "slop-bot-move-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	logger := slog.New(slog.DiscardHandler)

	live, machine, err := a.liveAgents(ctx, p.StateDB(), filepath.Join(dir, "state.db"))
	if err != nil {
		return nil, err
	}
	copied := filepath.Join(dir, "tickets.db")
	if err := sqlitex.Snapshot(ctx, cmp.Or(mv.file, p.TicketsDB()), copied); err != nil {
		return nil, err
	}
	file, err := local.Open(ctx, &local.Options{Path: copied, Logger: logger, Clock: a.clock()})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	server, err := remote.Open(&remote.Options{URL: url, TokenFile: tokenFile,
		User: tickets.UserID(user), Machine: machine, Logger: logger, Clock: a.clock()})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, server.Close()) }()

	r, err := ticketmove.Compare(ctx, file, server)
	if err != nil {
		return nil, err
	}
	return r, r.CheckAgents(ctx, live, server, machine)
}

// liveAgents are the agents, and this machine's id, in the state database at
// path, read from a copy.
func (a *app) liveAgents(ctx context.Context, path, copied string) (_ []*state.Agent, _ ident.MachineID, err error) {
	machine, ok, err := state.ReadMachineID(ctx, path)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", fmt.Errorf("this machine has no id yet (%s): start slop-bot once", path)
	}
	if err := sqlitex.Snapshot(ctx, path, copied); err != nil {
		return nil, "", err
	}
	st, err := state.Open(ctx, &state.Options{Path: copied, Logger: slog.New(slog.DiscardHandler), Clock: a.clock()})
	if err != nil {
		return nil, "", err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	live, err := st.Agents.ListLive(ctx)
	return live, machine, err
}
