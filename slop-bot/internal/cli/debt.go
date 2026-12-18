package cli

import (
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/debt"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

func (a *app) debtCmd() *cobra.Command {
	c := &cobra.Command{Use: "debt", Short: "Record, list and close tech debt noticed and not fixed"}
	c.AddCommand(a.debtAddCmd(), a.debtListCmd(), a.debtShowCmd(), a.debtCloseCmd())
	return agentCmd(c)
}

func (a *app) debtAddCmd() *cobra.Command {
	var in api.NewDebt
	c := &cobra.Command{
		Use:   `add --repo <name> "<what and why it matters>"`,
		Short: "Record tech debt you noticed and didn't fix (an agent's is linked to its ticket)",
		Long: "Record tech debt you noticed and didn't fix. An agent's item is linked to its ticket.\n\n" +
			"An item that repeats an open one records nothing: the open one is shown instead. It repeats one\n" +
			"in the same repo at the same path (the line aside) when their words are at least 60% the same.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Body = args[0]
			added, err := call(a, cmd, api.DebtAddRoute, &in)
			if err != nil {
				return err
			}
			return a.emit(cmd, added, func(w io.Writer) error {
				if added.Duplicate {
					_, err := fmt.Fprintf(w, "debt item %d already says that (%s): %s\n", added.Debt.ID, debtState(&added.Debt), summary(added.Debt.Body))
					return err
				}
				_, err := fmt.Fprintf(w, "recorded debt item %d\n", added.Debt.ID)
				return err
			})
		},
	}
	f := c.Flags()
	f.StringVar(&in.Repo, "repo", "", "the repo it is in, from the repo lookup (required)")
	f.StringVar(&in.Where, "where", "", "where in the repo: a repo-relative path, optionally :line (a :column after it is dropped)")
	f.StringVar(&in.Kind, "kind", "", "what it is: "+strings.Join(debt.Kinds, ", "))
	_ = c.MarkFlagRequired("repo")
	return agentCmd(c)
}

func (a *app) debtListCmd() *cobra.Command {
	var repo string
	var all bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List debt items (open ones unless --all)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all && cmd.Flags().Changed("open") {
				return withExit(exitUsage, fmt.Errorf("give --open or --all, not both"))
			}
			q := url.Values{}
			if repo != "" {
				q.Set("repo", repo)
			}
			if all {
				q.Set("all", "1")
			}
			ds, err := call(a, cmd, api.DebtListRoute, nil, control.Query(q))
			if err != nil {
				return err
			}
			return a.emit(cmd, *ds, func(w io.Writer) error { return printDebtTable(w, *ds) })
		},
	}
	f := c.Flags()
	f.StringVar(&repo, "repo", "", "only this repo's items")
	f.Bool("open", true, "only open items (the default)")
	f.BoolVar(&all, "all", false, "closed items too")
	return agentCmd(c)
}

func (a *app) debtShowCmd() *cobra.Command {
	return agentCmd(&cobra.Command{
		Use:   "show <id>",
		Short: "Show a debt item",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := call(a, cmd, api.DebtGetRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, d, func(w io.Writer) error { return writeDebt(w, d) })
		},
	})
}

func (a *app) debtCloseCmd() *cobra.Command {
	var in api.CloseDebt
	c := &cobra.Command{
		Use:   `close <id> --reason "<why>"`,
		Short: "Close a debt item: fixed (--ticket names the ticket that fixed it), or not worth fixing",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := call(a, cmd, api.DebtCloseRoute, &in, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, d, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "closed debt item %d\n", d.ID)
				return err
			})
		},
	}
	c.Flags().StringVar(&in.Reason, "reason", "", "why: what fixed it, or why it isn't worth fixing (required)")
	c.Flags().StringVar(&in.Ticket, "ticket", "", "the ticket that fixed it")
	_ = c.MarkFlagRequired("reason")
	return agentCmd(c)
}

// where is an item's place as --where takes it.
func where(d *api.Debt) string {
	if d.Line > 0 {
		return d.Path + ":" + strconv.Itoa(d.Line)
	}
	return d.Path
}

// debtState is open, the ticket paying it down, or closed.
func debtState(d *api.Debt) string {
	switch {
	case !d.Open:
		return "closed"
	case d.Paydown != "":
		return "paydown " + d.Paydown
	}
	return "open"
}

// summaryMax is how much of an item's text a one-line view shows.
const summaryMax = 80

// summary is the first line of body, cut to summaryMax runes.
func summary(body string) string {
	line, _, _ := strings.Cut(body, "\n")
	if r := []rune(line); len(r) > summaryMax {
		return string(r[:summaryMax-1]) + "…"
	}
	return line
}

func printDebtTable(w io.Writer, ds []api.Debt) error {
	rows := [][]string{{"ID", "REPO", "WHERE", "KIND", "TICKET", "STATE", "SUMMARY"}}
	for i := range ds {
		d := &ds[i]
		rows = append(rows, []string{
			strconv.FormatInt(d.ID, 10), d.Repo, dash(where(d)), dash(d.Kind), dash(d.RecordedBy), debtState(d), summary(d.Body),
		})
	}
	return textfmt.Table(w, "", rows)
}

func writeDebt(w io.Writer, d *api.Debt) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# debt %d (%s)\n\n", d.ID, debtState(d))
	fmt.Fprintf(&b, "- repo: %s\n- where: %s\n- kind: %s\n", d.Repo, dash(where(d)), dash(d.Kind))
	by := "user"
	if d.RecordedBy != "" {
		by = "ticket " + d.RecordedBy
	}
	fmt.Fprintf(&b, "- recorded by: %s, %s\n", by, d.CreatedAt.Format("2006-01-02 15:04"))
	if d.Paydown != "" {
		fmt.Fprintf(&b, "- being paid down by: ticket %s\n", d.Paydown)
	}
	if d.ClosedAt != nil {
		fmt.Fprintf(&b, "- closed: %s", d.ClosedAt.Format("2006-01-02 15:04"))
		if d.ClosedBy != "" {
			fmt.Fprintf(&b, ", fixed by ticket %s", d.ClosedBy)
		}
		fmt.Fprintf(&b, ": %s\n", d.CloseReason)
	}
	fmt.Fprintf(&b, "\n%s\n", strings.TrimRight(d.Body, "\n"))
	_, err := io.WriteString(w, b.String())
	return err
}

// writeTicketDebt lists, on a ticket, the debt items it pays down.
func writeTicketDebt(b *strings.Builder, ds []api.Debt) {
	for i := range ds {
		d := &ds[i]
		state := "open"
		if !d.Open {
			state = "closed"
		}
		fmt.Fprintf(b, "- pays down debt %d (%s, %s): %s\n", d.ID, d.Repo, state, summary(d.Body))
	}
}
