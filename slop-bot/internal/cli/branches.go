package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/branchnames"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/forges"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// branchesOptions is what `slop-bot branches` reads and asks.
type branchesOptions struct {
	stateDB    string
	checkLinks bool
	ticket     ident.TicketID
}

func (a *app) branchesCmd() *cobra.Command {
	var o branchesOptions
	c := &cobra.Command{
		Use:   "branches [ticket]",
		Short: "Show each live ticket's branch names, branches and review links, from a copy of state.db",
		Long: "Show, for each ticket with a live agent (or the one named), how its branches are named, the branches " +
			"it is recorded as having and how each was learnt, and its review links, verified or not; then every " +
			"review link dropped as another slop-bot's. It reads a copy of state.db, upgraded as slop-bot would " +
			"upgrade it, and never changes the file it reads: to rehearse an upgrade, point --state-db at a copy " +
			"of an older slop-bot's state.db. --check-links also judges the links made before store ids, as the " +
			"daemon does each hour, asking the forge and this host's clones (read only), and shows which it would " +
			"verify, keep unverified, or drop.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.deps.Token != "" {
				return withExit(exitNoPerm, errors.New("only the user may read state.db"))
			}
			p, err := a.paths()
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(p)
			if err != nil {
				return err
			}
			if o.stateDB == "" {
				o.stateDB = p.StateDB()
			}
			if len(args) == 1 {
				o.ticket = ident.TicketID(args[0])
			}
			r, err := a.branchesReport(cmd.Context(), cfg, &o)
			if err != nil {
				return err
			}
			return a.emit(cmd, r, func(w io.Writer) error { return writeBranches(w, r) })
		},
	}
	f := c.Flags()
	f.StringVar(&o.stateDB, "state-db", "", "the state.db to read a copy of (default: this host's)")
	f.BoolVar(&o.checkLinks, "check-links", false, "judge the links made before store ids, asking the forge")
	return c
}

// branchesReport is what `slop-bot branches` shows.
type branchesReport struct {
	Tickets   []ticketBranchesEntry `json:"tickets"`
	Rechecked []recheckedLink       `json:"rechecked,omitempty"`
	Dropped   []droppedLink         `json:"dropped"`
}

type ticketBranchesEntry struct {
	Ticket ident.TicketID `json:"ticket"`
	// Names is the store id its branches are named with, "" for the names
	// from before store ids, absent when it hasn't been chosen yet.
	Names *ticketNames `json:"names,omitempty"`
	// Branches is what the ticket is recorded as having.
	Branches []recordedBranch `json:"branches"`
	Reviews  []reviewLink     `json:"reviews"`
}

type ticketNames struct {
	Store    ident.StoreID `json:"store"`
	Prefix   string        `json:"prefix"`
	Upgraded bool          `json:"upgraded"`
}

type recordedBranch struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	How    string `json:"how"`
}

type reviewLink struct {
	Repo     string `json:"repo"`
	URL      string `json:"url"`
	Number   int    `json:"number"`
	State    string `json:"state"`
	Branch   string `json:"branch"`
	Verified bool   `json:"verified"`
}

type recheckedLink struct {
	reviewLink
	Ticket  ident.TicketID `json:"ticket"`
	Outcome string         `json:"outcome"`
	Why     string         `json:"why,omitempty"`
}

type droppedLink struct {
	reviewLink
	Ticket ident.TicketID `json:"ticket"`
	Why    string         `json:"why"`
}

func (a *app) branchesReport(ctx context.Context, cfg *config.Config, o *branchesOptions) (_ *branchesReport, err error) {
	if _, err := os.Stat(o.stateDB); err != nil {
		return nil, withExit(exitConfig, err)
	}
	dir, err := os.MkdirTemp("", "slop-bot-branches-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	copied := filepath.Join(dir, "state.db")
	if err := sqlitex.Snapshot(ctx, o.stateDB, copied); err != nil {
		return nil, err
	}
	logger := slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: copied, Logger: logger, Clock: a.clock()})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	tickets, err := reportedTickets(ctx, st, o.ticket)
	if err != nil {
		return nil, err
	}
	r := &branchesReport{}
	if o.checkLinks {
		if r.Rechecked, err = a.recheckLinks(ctx, cfg, st, logger, tickets); err != nil {
			return nil, err
		}
	}
	if r.Tickets, err = ticketEntries(ctx, st, tickets); err != nil {
		return nil, err
	}
	dropped, err := st.Reviews.Dropped(ctx)
	if err != nil {
		return nil, err
	}
	r.Dropped = make([]droppedLink, 0, len(dropped))
	for i := range dropped {
		d := &dropped[i]
		if o.ticket == "" || d.Ticket == o.ticket {
			r.Dropped = append(r.Dropped, droppedLink{reviewLink: linkOf(&d.Review), Ticket: d.Ticket, Why: d.Why})
		}
	}
	return r, nil
}

// reportedTickets is the one named, or those of the live agents, which are
// the ones the daemon rechecks.
func reportedTickets(ctx context.Context, st *state.State, only ident.TicketID) ([]ident.TicketID, error) {
	if only != "" {
		return []ident.TicketID{only}, nil
	}
	live, err := st.Agents.ListLive(ctx)
	if err != nil {
		return nil, err
	}
	var out []ident.TicketID
	for _, ag := range live {
		if !slices.Contains(out, ag.Ticket) {
			out = append(out, ag.Ticket)
		}
	}
	slices.Sort(out)
	return out, nil
}

// recheckLinks judges the copy's unverified links of tickets as the daemon
// would, writing only to the copy. A ticket the names service sees for the
// first time is named as before store ids: the copy has no ticket server.
func (a *app) recheckLinks(ctx context.Context, cfg *config.Config, st *state.State, logger *slog.Logger, tickets []ident.TicketID) ([]recheckedLink, error) {
	git, err := gitx.New(&gitx.Options{Bin: "git", Logger: logger})
	if err != nil {
		return nil, err
	}
	svc := reviews.New(&reviews.Options{
		Store: st.Reviews, Agents: st.Agents, Workflow: st.Workflow, Repos: cfg, Git: git, Logger: logger, Clock: a.clock(),
		Names:  branchnames.New(&branchnames.Options{Store: st.TicketBranches, Logger: logger}),
		Forges: forges.New(execx.Exec{Timeout: reviews.DefaultTimeout}),
	})
	defer svc.Close()
	done, err := svc.Recheck(ctx, st.Reviews, func(t ident.TicketID) bool { return slices.Contains(tickets, t) })
	out := make([]recheckedLink, 0, len(done))
	for i := range done {
		d := &done[i]
		out = append(out, recheckedLink{reviewLink: linkOf(&d.Review), Ticket: d.Review.Ticket, Outcome: d.Outcome, Why: d.Why})
	}
	return out, err
}

func ticketEntries(ctx context.Context, st *state.State, tickets []ident.TicketID) ([]ticketBranchesEntry, error) {
	branches, err := st.TicketBranches.ForTickets(ctx, tickets)
	if err != nil {
		return nil, err
	}
	links, err := st.Reviews.ForTickets(ctx, tickets)
	if err != nil {
		return nil, err
	}
	out := make([]ticketBranchesEntry, 0, len(tickets))
	for _, t := range tickets {
		e := ticketBranchesEntry{Ticket: t, Branches: []recordedBranch{}, Reviews: []reviewLink{}}
		names, ok, err := st.TicketBranches.Names(ctx, t)
		if err != nil {
			return nil, err
		}
		if ok {
			e.Names = &ticketNames{Store: names.Store, Prefix: worktree.TicketBranches(names.Store, t), Upgraded: names.Upgraded}
		}
		for _, b := range branches {
			if b.Ticket == t {
				e.Branches = append(e.Branches, recordedBranch{Repo: b.Repo, Branch: b.Branch, How: string(b.How)})
			}
		}
		for i := range links[t] {
			e.Reviews = append(e.Reviews, linkOf(&links[t][i]))
		}
		out = append(out, e)
	}
	return out, nil
}

func linkOf(r *state.Review) reviewLink {
	return reviewLink{Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State, Branch: r.Branch, Verified: r.Verified}
}

func writeBranches(w io.Writer, r *branchesReport) error {
	o := &errWriter{w: w}
	if len(r.Tickets) == 0 {
		o.printf("no live tickets\n")
	}
	for i := range r.Tickets {
		writeTicketBranches(o, &r.Tickets[i])
	}
	if len(r.Rechecked) > 0 {
		o.printf("links made before store ids, judged now:\n")
		for _, l := range r.Rechecked {
			o.printf("  ticket %s  %s  %s", l.Ticket, l.URL, l.Outcome)
			if l.Why != "" {
				o.printf(": %s", l.Why)
			}
			o.printf("\n")
		}
	}
	if len(r.Dropped) == 0 {
		o.printf("no dropped links\n")
		return o.err
	}
	o.printf("dropped links:\n")
	for _, d := range r.Dropped {
		o.printf("  ticket %s  %s  (%s)  %s\n", d.Ticket, d.URL, d.Branch, d.Why)
	}
	return o.err
}

func writeTicketBranches(o *errWriter, e *ticketBranchesEntry) {
	o.printf("ticket %s\n", e.Ticket)
	switch {
	case e.Names == nil:
		o.printf("  names: not chosen yet\n")
	case e.Names.Store == "" && e.Names.Upgraded:
		o.printf("  names: %s (from before store ids, kept by the upgrade)\n", e.Names.Prefix)
	case e.Names.Store == "":
		o.printf("  names: %s (from before store ids: the ticket server had no store id)\n", e.Names.Prefix)
	default:
		o.printf("  names: %s (store %s)\n", e.Names.Prefix, e.Names.Store)
	}
	for _, b := range e.Branches {
		o.printf("  branch %s  %s  (%s)\n", b.Repo, b.Branch, b.How)
	}
	for _, l := range e.Reviews {
		v := "verified"
		if !l.Verified {
			v = "unverified: nothing acts on it"
		}
		o.printf("  review %s  %s  %s  (%s)\n", l.Repo, l.URL, l.State, v)
	}
}
