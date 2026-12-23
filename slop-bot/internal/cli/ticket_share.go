package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

var (
	errShareNotConfirmed = errors.New("not confirmed; nothing was published")
	errShareUserOnly     = errors.New("only the user may share a ticket; suggest it to them (`slop-bot ask`)")
	errShareNoRepo       = errors.New("--share needs --repo: the issue is made in the ticket's first repo")
)

type shareFlags struct {
	api.ShareRequest
	yes bool
}

func (a *app) ticketShareCmd() *cobra.Command {
	var f shareFlags
	c := &cobra.Command{
		Use:   "share <id>",
		Short: "Publish a ticket as a GitHub issue in its first repo, and keep the issue up to date (user only)",
		Long: "Publish a ticket as a GitHub issue in its first repo, for people who can't see your tickets. It shows " +
			"exactly what will be published and asks first. After that the issue follows the ticket: its title, whether " +
			"it is open, and one short status comment. Comments and later edits of the description are never published, " +
			"and nothing on GitHub changes the ticket.\n\n" +
			"A text that names a private repo, this machine, a key or a private address is refused. With --issue the " +
			"ticket is linked to an issue there is already, whose description stays as it is; naming the issue a " +
			"ticket is already shared as moves its upkeep to this machine.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.shareTicket(cmd, args[0], &f) },
	}
	c.Flags().IntVar(&f.Issue, "issue", 0, "use this issue instead of making one")
	c.Flags().BoolVar(&f.PrivateRepo, "private-repo", false, "share it although its repo is private: whoever can read the repo sees it")
	c.Flags().BoolVar(&f.yes, "yes", false, "publish without showing it and asking")
	return c
}

func (a *app) shareTicket(cmd *cobra.Command, id string, f *shareFlags) error {
	res, err := a.publish(cmd, id, f)
	if err != nil {
		return err
	}
	return a.emit(cmd, res, func(w io.Writer) error { return writeShared(w, id, res) })
}

// shareCreated shares and prints a ticket just filed. As JSON that is one
// document, the ticket.
func (a *app) shareCreated(cmd *cobra.Command, t *api.Ticket) error {
	if !a.out.JSON() {
		if err := a.printTicket(cmd, t); err != nil {
			return err
		}
	}
	res, err := a.publish(cmd, t.ID, &shareFlags{})
	if err != nil {
		err = fmt.Errorf("ticket %s is filed, but not shared (`slop-bot ticket share %s` tries again): %w", t.ID, t.ID, err)
	}
	if !a.out.JSON() {
		if err != nil {
			return err
		}
		return writeShared(cmd.OutOrStdout(), t.ID, res)
	}
	if err == nil {
		if t, err = call(a, cmd, api.GetTicketRoute, nil, control.Params(t.ID)); err != nil {
			return err
		}
	}
	return errors.Join(err, a.printTicket(cmd, t))
}

// publish shares ticket id, once the user has seen what that publishes.
func (a *app) publish(cmd *cobra.Command, id string, f *shareFlags) (*api.Shared, error) {
	p, err := call(a, cmd, api.PreviewShareRoute, &f.ShareRequest, control.Params(id))
	if err != nil {
		return nil, err
	}
	if !f.yes {
		// Not on stdout, which may be read as JSON.
		out := &errWriter{w: cmd.ErrOrStderr()}
		writeSharePreview(out, id, p)
		out.printf("\ntype 'share' to publish this: ")
		if out.err != nil {
			return nil, out.err
		}
		if !confirmed(cmd.Context(), a.deps.Stdin, "share") {
			return nil, errShareNotConfirmed
		}
	}
	return call(a, cmd, api.ShareRoute, &api.ApprovedShare{ShareRequest: f.ShareRequest, Approval: p.Approval}, control.Params(id))
}

func writeShared(w io.Writer, id string, res *api.Shared) error {
	out := &errWriter{w: w}
	out.printf("ticket %s is shared %s\n", id, sharedAt(&res.Share))
	if res.Pending != "" {
		out.printf("GitHub doesn't have it all yet, and it is tried again: %s\n", res.Pending)
	}
	return out.err
}

func sharedAt(s *api.Share) string {
	if s.Issue == 0 {
		return "in " + s.Project + "; its issue is still to be made"
	}
	return "as " + s.URL
}

func writeSharePreview(out *errWriter, id string, p *api.SharePreview) {
	who := "anyone can read it"
	if p.Private {
		who = "a private repo: whoever can read the repo can read it"
	}
	if p.Issue != 0 {
		out.printf("Ticket %s will be shared as issue %s#%d %q (%s).\n", id, p.Project, p.Issue, visible(p.IssueTitle), who)
	} else {
		out.printf("Ticket %s will be published as a new issue in %s (%s).\n\nTitle: %s\n\n%s\n",
			id, p.Project, who, visible(p.Title), quoted(p.Body))
	}
	out.printf("\nIts status comment, edited as the ticket moves on:\n\n%s\n", quoted(p.Comment))
	for _, n := range p.Notes {
		out.printf("\n%s", visible(n))
	}
	if len(p.Notes) > 0 {
		out.printf("\n")
	}
}

func quoted(text string) string {
	return "  | " + strings.ReplaceAll(visible(text), "\n", "\n  | ")
}

// visible writes out the characters a terminal would act on or hide, so that
// what is approved is what is seen.
func visible(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, "<%U>", r)
	}
	return b.String()
}

func (a *app) ticketUnshareCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unshare <id>",
		Short: "Stop keeping a shared ticket's GitHub issue up to date; the issue stays (user only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := call(a, cmd, api.UnshareRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, res, func(w io.Writer) error {
				out := &errWriter{w: w}
				switch {
				case res.Was == nil:
					out.printf("ticket %s wasn't shared\n", args[0])
				case res.Was.Issue == 0:
					out.printf("ticket %s is no longer shared\n", args[0])
				default:
					out.printf("ticket %s is no longer shared. %s stays, and its status comment will say it isn't updated any more\n"+
						"to go on with it: slop-bot ticket share %s --issue %d\n", args[0], res.Was.URL, args[0], res.Was.Issue)
				}
				return out.err
			})
		},
	}
}

func writeShare(b *strings.Builder, s *api.Share) {
	if s == nil {
		return
	}
	fmt.Fprintf(b, "- shared %s", sharedAt(s))
	if s.Elsewhere {
		b.WriteString(" (kept up to date by another machine)")
	}
	b.WriteString("\n")
	if s.Problem != "" {
		fmt.Fprintf(b, "- **the issue isn't up to date:** %s\n", s.Problem)
	}
}
