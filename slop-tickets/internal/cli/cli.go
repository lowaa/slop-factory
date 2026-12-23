// Package cli is slop-tickets' commands: the server, and what a person does
// on its host. Those work on the database file itself, beside a running
// server, so they need no token: whoever can write the file is trusted.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	servicekit "github.com/lowaa/go-service-kit"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-tickets/internal/server"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// defaultListen is this host alone: serving others is always asked for.
const defaultListen = "127.0.0.1:7420"

type app struct {
	db, listen string
	kit        *servicekit.Options
}

// New is the slop-tickets command. kit is what its service commands use in
// place of the running system, for tests; nil otherwise.
func New(kit *servicekit.Options) *cobra.Command {
	a := &app{kit: kit}
	root := &cobra.Command{
		Use: "slop-tickets", Short: "The ticket server that several slop-bots work from",
		SilenceUsage: true, Args: cobra.NoArgs,
	}
	root.PersistentFlags().StringVar(&a.db, "db", defaultDB(), "the tickets database (or $SLOP_TICKETS_DB)")
	token := &cobra.Command{Use: "token", Short: "The machines' credentials"}
	token.AddCommand(a.tokenCreate(), a.tokenList(), a.tokenRevoke())
	claim := &cobra.Command{Use: "claim", Short: "Which machine works which ticket"}
	claim.AddCommand(a.claimList(), a.claimRelease())
	root.AddCommand(a.serve(), a.health(), token, claim, a.backup(), a.restore(), a.service())
	return root
}

func defaultDB() string {
	if db := os.Getenv("SLOP_TICKETS_DB"); db != "" {
		return db
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, _ := os.UserHomeDir() // without one, --db is refused below
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "slop-tickets", "tickets.db")
}

func (a *app) listenFlag(c *cobra.Command) *cobra.Command {
	c.Flags().StringVar(&a.listen, "listen", cmp.Or(os.Getenv("SLOP_TICKETS_LISTEN"), defaultListen),
		"the server's address, <ip>:<port>: loopback or Tailscale (or $SLOP_TICKETS_LISTEN)")
	return c
}

func (a *app) serve() *cobra.Command {
	var urgent bool
	c := &cobra.Command{
		Use: "serve", Short: "Run the server", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) (err error) {
			log := slog.New(slog.NewTextHandler(c.ErrOrStderr(), nil))
			lock, err := local.Lock(a.db)
			if err != nil {
				return err
			}
			defer func() { _ = lock.Close() }()
			// Before the database is touched, so a refused address changes nothing.
			l, err := server.Listen(c.Context(), a.listen)
			if err != nil {
				return err
			}
			defer func() { _ = l.Close() }()
			store, err := local.Open(c.Context(), &local.Options{
				Path: a.db, Config: tickets.Config{AgentsMaySetUrgent: urgent}, Logger: log, Clock: clock.Real{},
				RequestRetention: server.Keep,
			})
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, store.Close()) }()
			s, err := server.New(&server.Options{Store: store, Logger: log, Clock: clock.Real{}})
			if err != nil {
				return err
			}
			log.Info("serving tickets", "address", l.Addr().String(), "db", a.db)
			return s.Serve(c.Context(), l)
		},
	}
	c.Flags().BoolVar(&urgent, "agents-may-set-urgent", true, "let agents mark tickets urgent, with a reason")
	return a.listenFlag(c)
}

func (a *app) health() *cobra.Command {
	return a.listenFlag(&cobra.Command{
		Use: "health", Short: "Check that the server on this host answers and can read its database", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
			defer cancel()
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+a.listen+"/healthz", nil)
			if err != nil {
				return err
			}
			res, err := (&http.Client{Transport: &http.Transport{}}).Do(r)
			if err != nil {
				return fmt.Errorf("no server at %s: %w", a.listen, err)
			}
			defer func() { _ = res.Body.Close() }()
			body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<10))
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("the server at %s isn't healthy: %s: %s", a.listen, res.Status, strings.TrimSpace(string(body)))
			}
			c.Println("ok")
			return nil
		},
	})
}

// store runs fn on the database, which must exist: a mistyped --db would
// otherwise make a new one and answer from it.
func (a *app) store(ctx context.Context, fn func(s *local.System) error) error {
	if _, err := os.Stat(a.db); err != nil {
		return fmt.Errorf("no tickets database: %w", err)
	}
	s, err := local.Open(ctx, &local.Options{Path: a.db, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, RequestRetention: server.Keep})
	if err != nil {
		return err
	}
	return errors.Join(fn(s), s.Close())
}

func (a *app) tokenCreate() *cobra.Command {
	var user, machine, name string
	c := &cobra.Command{
		Use: "create", Short: "Make a machine's token, and print it: it can't be shown again", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return a.store(c.Context(), func(s *local.System) error {
				secret, hash := server.NewToken()
				t, err := s.AddToken(c.Context(), &local.Token{User: tickets.UserID(user), Machine: ident.MachineID(machine), Name: name}, hash)
				if err != nil {
					return err
				}
				c.PrintErrf("Token %d, for %s on %s. Only its hash is kept, so save it now:\n", t.ID, t.User, cmp.Or(t.Name, string(t.Machine)))
				_, err = fmt.Fprintln(c.OutOrStdout(), secret)
				return err
			})
		},
	}
	c.Flags().StringVar(&user, "user", "", "whom the machine's slop-bot runs for")
	c.Flags().StringVar(&machine, "machine", "", "the machine's id, as its slop-bot gives it")
	c.Flags().StringVar(&name, "name", "", "what you call the machine")
	_ = c.MarkFlagRequired("user")
	_ = c.MarkFlagRequired("machine")
	return c
}

func (a *app) tokenList() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the tokens, and how far behind the feed each machine is", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return a.store(c.Context(), func(s *local.System) error {
				all, err := s.Tokens(c.Context())
				if err != nil {
					return err
				}
				return table(c.OutOrStdout(), "ID\tUSER\tNAME\tMACHINE\tCREATED\tSTATE\tEVENTS BEHIND", all, func(t *local.Token) string {
					state, behind := "live", "never followed"
					if !t.RevokedAt.IsZero() {
						state = "revoked " + day(t.RevokedAt)
					}
					if t.Behind != nil {
						behind = fmt.Sprint(*t.Behind)
					}
					return fmt.Sprintf("%d\t%s\t%s\t%s\t%s\t%s\t%s", t.ID, t.User, t.Name, t.Machine, day(t.CreatedAt), state, behind)
				})
			})
		},
	}
}

func (a *app) tokenRevoke() *cobra.Command {
	return &cobra.Command{
		Use: "revoke <id>", Short: "End a token at once. Its machine's claims stay", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			var id int64
			if _, err := fmt.Sscan(args[0], &id); err != nil {
				return fmt.Errorf("%q isn't a token's id: see token list", args[0])
			}
			return a.store(c.Context(), func(s *local.System) error {
				if err := s.RevokeToken(c.Context(), id); err != nil {
					return fmt.Errorf("token %d: %w", id, err)
				}
				c.Printf("revoked token %d\n", id)
				return nil
			})
		},
	}
}

func (a *app) claimList() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the claimed tickets", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return a.store(c.Context(), func(s *local.System) error {
				all, err := tickets.ListAll(c.Context(), s, nil)
				if err != nil {
					return err
				}
				var claimed []*tickets.Ticket
				for _, t := range all {
					if t.ClaimedBy != "" {
						claimed = append(claimed, t)
					}
				}
				return table(c.OutOrStdout(), "TICKET\tSTATUS\tHOST\tMACHINE\tTITLE", claimed, func(t *tickets.Ticket) string {
					return fmt.Sprintf("%s\t%s\t%s\t%s\t%s", t.ID, t.Status, t.ClaimedHost, t.ClaimedBy, printable(t.Title))
				})
			})
		},
	}
}

func (a *app) claimRelease() *cobra.Command {
	var machine string
	c := &cobra.Command{
		Use: "release <ticket>...", Short: "Let go of a dead machine's claims, so that another may work the tickets",
		Long: "Let go of a dead machine's claims, so that another may work the tickets.\n\n" +
			"Make sure the machine is dead, or its slop-bot stopped for good: if it is\n" +
			"working a ticket you release, two agents may end up on it. Work it hadn't\n" +
			"pushed is still on its disk, and nowhere else.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return a.store(c.Context(), func(s *local.System) error {
				for _, id := range args {
					t, err := s.Get(c.Context(), ident.TicketID(id))
					if err != nil {
						return err
					}
					if t.ClaimedBy == "" {
						c.Printf("ticket %s has no claim\n", id)
						continue
					}
					// Release refuses a claim that isn't that machine's.
					if _, err := s.Release(c.Context(), ident.UserPrincipal(), t.ID, ident.MachineID(machine)); err != nil {
						return err
					}
					c.Printf("released ticket %s\n", id)
				}
				return nil
			})
		},
	}
	c.Flags().StringVar(&machine, "machine", "", "the id of the machine that holds them: see claim list")
	_ = c.MarkFlagRequired("machine")
	return c
}

func (a *app) backup() *cobra.Command {
	return &cobra.Command{
		Use: "backup <file>", Short: "Write a consistent copy of the database, which the server may go on using", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if err := sqlitex.Snapshot(c.Context(), a.db, args[0]); err != nil {
				return err
			}
			c.Printf("backed up to %s\n", args[0])
			return nil
		},
	}
}

func (a *app) restore() *cobra.Command {
	return &cobra.Command{
		Use: "restore <file>", Short: "Put a backup, or a slop-bot's tickets.db, in the database's place. Stop the server first",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			r := &local.Restore{From: args[0], To: a.db, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}}
			aside, err := r.Run(c.Context())
			if aside != "" {
				c.Printf("the database that was there is now %s\n", aside)
			}
			if err != nil {
				return err
			}
			c.Printf("restored %s\n", a.db)
			return nil
		},
	}
}

func table[T any](w io.Writer, header string, rows []T, line func(T) string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, header) // Flush reports a failed write
	for _, r := range rows {
		_, _ = fmt.Fprintln(tw, line(r))
	}
	return tw.Flush()
}

func day(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// printable is text that an agent may have written, without what a terminal
// would obey.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || (r >= 0x7f && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
}
