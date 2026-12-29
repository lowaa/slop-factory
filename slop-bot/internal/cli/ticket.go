package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// agentAnnotation marks a command agents may run. The briefing's generated
// CLI reference lists exactly these.
const agentAnnotation = "slop-bot/agent"

func agentCmd(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[agentAnnotation] = "yes"
	return c
}

func (a *app) ticketCmd() *cobra.Command {
	c := &cobra.Command{Use: "ticket", Short: "File, read and change tickets"}
	c.AddCommand(
		a.ticketCreateCmd(), a.ticketListCmd(), a.ticketShowCmd(), a.ticketSetCmd(),
		a.ticketAssignCmd(), a.ticketPutOffCmd(), a.ticketCommentCmd(), a.ticketBlockCmd(true), a.ticketBlockCmd(false),
		a.ticketCancelCmd(), a.ticketDeleteCmd(), a.ticketRefreshReviewsCmd(), a.ticketMoveCmd(),
		a.ticketDecisionCmd("approve"), a.ticketDecisionCmd("request-changes"),
		a.ticketShareCmd(), a.ticketUnshareCmd(),
	)
	return agentCmd(c)
}

type specFlags struct{ harness, model, effort string }

func (s *specFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&s.harness, "harness", "", "harness to run it (claude-code, codex, pi, agy); blank: default_harness")
	s.addModelEffort(c)
}

func (s *specFlags) addModelEffort(c *cobra.Command) {
	c.Flags().StringVar(&s.model, "model", "", "model; blank: harnesses.<name>.model from the config, else the harness's own default")
	c.Flags().StringVar(&s.effort, "effort", "", "effort or thinking level; blank: the harness's own default")
}

func (s *specFlags) spec() api.AgentSpec {
	return api.AgentSpec{Harness: s.harness, Model: s.model, Effort: s.effort}
}

func readBody(body, file string) (string, error) {
	if file == "" {
		return body, nil
	}
	if body != "" {
		return "", fmt.Errorf("give --body or --body-file, not both")
	}
	if file == "-" {
		b, err := io.ReadAll(os.Stdin)
		return string(b), err
	}
	b, err := os.ReadFile(file) // #nosec G304 -- the caller names the file to read
	return string(b), err
}

func (a *app) ticketCreateCmd() *cobra.Command {
	var in api.NewTicket
	var spec specFlags
	var bodyFile string
	var autoMerge, share, workflow bool
	c := &cobra.Command{
		Use:   "create --title <title>",
		Short: "File a ticket",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			if in.Body, err = readBody(in.Body, bodyFile); err != nil {
				return err
			}
			if cmd.Flags().Changed("auto-merge") {
				in.AutoMerge = &autoMerge
			}
			if cmd.Flags().Changed("workflow") {
				in.Workflow = &workflow
			}
			in.Agent = spec.spec()
			// Refused before the ticket is filed, not after.
			switch {
			case share && a.deps.Token != "":
				return errShareUserOnly
			case share && len(in.Repos) == 0:
				return errShareNoRepo
			}
			t, err := call(a, cmd, api.CreateTicketRoute, &in)
			if err != nil {
				return err
			}
			if share {
				return a.shareCreated(cmd, t)
			}
			return a.printTicket(cmd, t)
		},
	}
	f := c.Flags()
	f.StringVar(&in.Title, "title", "", "the ticket's title (required)")
	f.StringVar(&in.Body, "body", "", "the ticket's description")
	f.StringVar(&bodyFile, "body-file", "", "read the description from a file (- for stdin)")
	f.StringVar(&in.Status, "status", "", "starting status: preparing (default) or open")
	f.StringVar(&in.Kind, "kind", "", "team-workflow kind: epic (lead intake, default) or task (dev-ready); puts it in the workflow")
	f.StringVar(&in.Parent, "parent", "", "parent epic ticket id for a task; puts it in the workflow")
	f.BoolVar(&workflow, "workflow", false, "for the user's ticket, put it in the team workflow (--workflow) or keep it out (--workflow=false), overriding the primary repo's default and workflow.enabled; an agent's ticket follows the ticket it was filed from")
	f.BoolVar(&autoMerge, "auto-merge", false, "let the agent merge without a person (user only; default from config auto_merge_default)")
	f.BoolVar(&in.Urgent, "urgent", false, "put it in the urgent pool (agents: only for something breaking the pipeline)")
	f.StringVar(&in.UrgentReason, "reason", "", "why it's urgent (required for agents)")
	f.BoolVar(&in.Background, "background", false, "run it only on spare capacity, after other work")
	f.StringSliceVar(&in.Needs, "need", nil, "a capability a host must provide to run it, e.g. gpu, or host:<name> to pin it to one (pins: user only); repeat")
	f.StringSliceVar(&in.Repos, "repo", nil, "a repo it touches, from the repo lookup; repeat, primary first")
	f.StringSliceVar(&in.BlockedOn, "blocked-on", nil, "a ticket it waits on; repeat")
	f.BoolVar(&in.Assign, "assign", false, "assign it to slop-bot's user, so an agent picks it up")
	f.BoolVar(&share, "share", false, "publish it as a GitHub issue too, after showing what will be published (user only; see ticket share)")
	f.Int64SliceVar(&in.Debt, "debt", nil, "a debt item it pays down, closed when it is done; repeat")
	spec.add(c)
	_ = c.MarkFlagRequired("title")
	return agentCmd(c)
}

func (a *app) ticketListCmd() *cobra.Command {
	var statuses []string
	var assignee string
	var mine bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List tickets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			for _, s := range statuses {
				q.Add("status", s)
			}
			switch {
			case mine:
				q.Set("assignee", "me")
			case cmd.Flags().Changed("assignee"):
				q.Set("assignee", assignee)
			}
			ts, err := call(a, cmd, api.ListTicketsRoute, nil, control.Query(q))
			if err != nil {
				return err
			}
			return a.emit(cmd, *ts, func(w io.Writer) error { return printTicketTable(w, *ts) })
		},
	}
	c.Flags().StringSliceVar(&statuses, "status", nil, "only these statuses")
	c.Flags().StringVar(&assignee, "assignee", "", `only this assignee ("" for unassigned)`)
	c.Flags().BoolVar(&mine, "mine", false, "only tickets assigned to slop-bot's user")
	return agentCmd(c)
}

func (a *app) ticketShowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "show <id>",
		Short: "Show a ticket, its blockers, reviews, debt items and comments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := call(a, cmd, api.GetTicketRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.printTicket(cmd, t)
		},
	}
	return agentCmd(c)
}

// setFlags are `ticket set`'s flags; only those given change the ticket.
type setFlags struct {
	title, body, bodyFile, status, reason, comment string
	autoMerge, urgent, background, withChildren    bool
	repos, needs                                   []string
	spec                                           specFlags
	dependents                                     dependentsFlags
}

// change builds the edit from the flags the user gave.
func (s *setFlags) change(f *pflag.FlagSet) (*api.TicketChange, error) {
	ch := &api.TicketChange{}
	if f.Changed("title") {
		ch.Title = &s.title
	}
	if f.Changed("body") || f.Changed("body-file") {
		b, err := readBody(s.body, s.bodyFile)
		if err != nil {
			return nil, err
		}
		ch.Body = &b
	}
	if f.Changed("status") {
		ch.Status = &s.status
	}
	if f.Changed("with-children") {
		ch.WithChildren = s.withChildren
	}
	if f.Changed("comment") {
		ch.Comment = &s.comment
	}
	ch.Agent = s.spec.change(f)
	if f.Changed("auto-merge") {
		ch.AutoMerge = &s.autoMerge
	}
	if f.Changed("urgent") {
		ch.Urgent = &s.urgent
	}
	// Sent without --urgent too, for the daemon to refuse, not drop.
	ch.UrgentReason = s.reason
	if f.Changed("background") {
		ch.Background = &s.background
	}
	if f.Changed("need") {
		ch.Needs = &s.needs
	}
	if f.Changed("repo") {
		ch.Repos = &s.repos
	}
	return ch, nil
}

func (s *specFlags) change(f *pflag.FlagSet) *api.AgentSpecChange {
	if f.Changed("harness") || f.Changed("model") || f.Changed("effort") {
		ch := &api.AgentSpecChange{}
		if f.Changed("harness") {
			ch.Harness = &s.harness
		}
		if f.Changed("model") {
			ch.Model = &s.model
		}
		if f.Changed("effort") {
			ch.Effort = &s.effort
		}
		return ch
	}
	return nil
}

func (a *app) ticketSetCmd() *cobra.Command {
	var s setFlags
	c := &cobra.Command{
		Use:   "set <id>",
		Short: "Change a ticket's fields",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ch, err := s.change(cmd.Flags())
			if err != nil {
				return err
			}
			ch.Dependents = s.dependents.decision(cmd)
			t, err := call(a, cmd, api.UpdateTicketRoute, ch, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.printTicket(cmd, t)
		},
	}
	f := c.Flags()
	f.StringVar(&s.title, "title", "", "new title")
	f.StringVar(&s.body, "body", "", "new description")
	f.StringVar(&s.bodyFile, "body-file", "", "read the new description from a file (- for stdin)")
	f.StringVar(&s.status, "status", "", "new status")
	f.BoolVar(&s.withChildren, "with-children", false, "when cancelling an epic, also cancel its open children")
	f.StringVar(&s.comment, "comment", "", "comment to post with the change")
	f.BoolVar(&s.autoMerge, "auto-merge", false, "let the agent merge without a person (user only)")
	f.BoolVar(&s.urgent, "urgent", false, "set or clear urgent (--urgent=false)")
	f.StringVar(&s.reason, "reason", "", "why it's urgent (required for agents)")
	f.BoolVar(&s.background, "background", false, "set or clear background (--background=false, user only)")
	f.StringSliceVar(&s.needs, "need", nil, "replace what a host must provide to run it; repeat, \"\" for nothing. An agent already on it carries on")
	f.StringSliceVar(&s.repos, "repo", nil, "replace the repos it touches; repeat, primary first")
	s.spec.add(c)
	s.dependents.add(c)
	return agentCmd(c)
}

// ticketPutOffCmd is the user's: it takes the ticket from what waits on them.
func (a *app) ticketPutOffCmd() *cobra.Command {
	var reason string
	var undo bool
	c := &cobra.Command{
		Use:   "put-off <id>",
		Short: "Say \"not now\" to an agent-filed ticket, so it stops needing your attention",
		Long: "Say \"not now\" to a ticket an agent filed and no one is assigned. It leaves the \"Needs attention\" count " +
			"for a list of its own in `slop-bot status`, until you assign it, cancel it, or take this back with --undo.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			putOff := !undo
			t, err := call(a, cmd, api.UpdateTicketRoute, &api.TicketChange{PutOff: &putOff, PutOffReason: reason}, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.printTicket(cmd, t)
		},
	}
	c.Flags().StringVar(&reason, "reason", "", "why, for when you come back to it")
	c.Flags().BoolVar(&undo, "undo", false, "take it back: the ticket needs your attention again")
	c.MarkFlagsMutuallyExclusive("reason", "undo")
	return c
}

func (a *app) ticketAssignCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "assign <id> [<user>|me]",
		Short: "Assign a ticket (default: to slop-bot's user); with an empty user, unassign it",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			who := "me"
			if len(args) == 2 {
				who = args[1]
			}
			t, err := call(a, cmd, api.AssignRoute, &api.Assign{Assignee: who}, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.printTicket(cmd, t)
		},
	}
}

func (a *app) ticketCommentCmd() *cobra.Command {
	return agentCmd(&cobra.Command{
		Use:   "comment <id> <text>",
		Short: "Comment on a ticket: for product decisions, blockers and scope changes",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := call(a, cmd, api.CommentRoute, &api.NewComment{Body: args[1]}, control.Params(args[0])); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "commented on %s\n", args[0])
			return err
		},
	})
}

func (a *app) ticketBlockCmd(add bool) *cobra.Command {
	var on string
	use, short := "block <id> --on <blocker>", "Make a ticket wait on another"
	if !add {
		use, short = "unblock <id> --on <blocker>", "Lift a blocker"
	}
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var ch *api.BlockerChange
			var err error
			if add {
				ch, err = call(a, cmd, api.AddBlockerRoute, &api.NewBlocker{On: on}, control.Params(args[0]))
			} else {
				ch, err = call(a, cmd, api.RemoveBlockerRoute, nil, control.Params(args[0], on))
			}
			if err != nil {
				return err
			}
			verb := map[bool]string{true: "now waits on", false: "no longer waits on"}[add]
			if !ch.Changed {
				verb = map[bool]string{true: "already waited on", false: "wasn't waiting on"}[add]
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s\n", args[0], verb, on)
			return err
		},
	}
	c.Flags().StringVar(&on, "on", "", "the blocking ticket (required)")
	_ = c.MarkFlagRequired("on")
	return agentCmd(c)
}

func (a *app) ticketCancelCmd() *cobra.Command {
	var withChildren bool
	var dependents dependentsFlags
	c := &cobra.Command{
		Use:   "cancel <id>",
		Short: "Cancel a ticket (agents: their own, unless it is in discussion, or one they filed)",
		Long: "Cancel a ticket. A cancelled blocker still blocks, so when unfinished tickets wait on it this is refused, " +
			"and nothing changed, until you say what they do: --keep-blocked, --unblock-dependents or --replace-with. " +
			"The refusal names them; with -o json it is an object with their ids and the choices open to you.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cancelled := "cancelled"
			t, err := call(a, cmd, api.UpdateTicketRoute, &api.TicketChange{Status: &cancelled, WithChildren: withChildren, Dependents: dependents.decision(cmd)}, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, t, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s cancelled\n", t.ID)
				return err
			})
		},
	}
	c.Flags().BoolVar(&withChildren, "with-children", false, "also cancel the epic's open children (explicit choice)")
	dependents.add(c)
	return agentCmd(c)
}

// errDeleteNotConfirmed is a delete the user didn't confirm.
var errDeleteNotConfirmed = errors.New("not confirmed; the ticket wasn't deleted")

// ticketDeleteCmd is the user's: the daemon refuses an agent's token, and
// applies the safe deletion settings, as it does for the page and the MCP
// tool.
func (a *app) ticketDeleteCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a ticket and its history for good (the user's; `ticket cancel` is the usual way to drop one)",
		Long: "Delete a ticket, its comments and its history for good. Cancelling it (`slop-bot ticket cancel`) is " +
			"the usual way to drop a ticket, and keeps the record. It shows the ticket and asks first. The safe " +
			"deletion settings (ticketing.safe_linked_ticket_deletion, ticketing.safe_github_backed_ticket_deletion) " +
			"refuse deleting a ticket others wait on, or a GitHub issue's ticket.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := &errWriter{w: cmd.OutOrStdout()}
			if !yes {
				t, err := call(a, cmd, api.GetTicketRoute, nil, control.Params(args[0]))
				if err != nil {
					return err
				}
				out.printf("%s %q (%s)\ntype 'delete' to delete it for good: ", t.ID, t.Title, t.Status)
				if !confirmed(cmd.Context(), a.deps.Stdin, "delete") {
					return errDeleteNotConfirmed
				}
			}
			res, err := call(a, cmd, api.DeleteTicketRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			out.printf("%s deleted\n", args[0])
			if res.Note != "" {
				out.printf("%s\n", res.Note)
			}
			return out.err
		},
	}
	c.Flags().BoolVar(&yes, "yes", false, "delete without showing the ticket and asking")
	return c
}

func (a *app) ticketDecisionCmd(action string) *cobra.Command {
	var comment string
	var commits []string
	var yes bool
	use := map[string]string{"approve": "approve", "request-changes": "request-changes"}[action]
	short := map[string]string{
		"approve":         "Approve a ticket waiting for review (an epic human review, or a task human override; tasks review automatically)",
		"request-changes": "Request changes on a ticket waiting for review (epic human review, or a task human override)",
	}[action]
	c := &cobra.Command{
		Use:   use + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			decision := &api.ReviewDecision{Action: action, Comment: comment}
			if action == "approve" {
				if err := nameApprovedCommits(a, cmd, args[0], decision, commits, yes); err != nil {
					return err
				}
			}
			t, err := call(a, cmd, api.ReviewDecisionRoute, decision, control.Params(args[0]))
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", t.ID, map[string]string{"approve": "approved", "request-changes": "changes requested"}[action])
			return err
		},
	}
	c.Flags().StringVar(&comment, "comment", "", "optional comment for the ticket")
	c.Flags().StringArrayVar(&commits, "commit", nil, "approve PR=HEAD (repeat for each pull request)")
	c.Flags().BoolVar(&yes, "yes", false, "approve the commits shown without asking")
	return agentCmd(c)
}

// nameApprovedCommits fills decision.Reviewed with the commits the person
// names or confirms, from the ticket's shown pull request heads.
func nameApprovedCommits(a *app, cmd *cobra.Command, id string, decision *api.ReviewDecision, commits []string, yes bool) error {
	shown, err := call(a, cmd, api.GetTicketRoute, nil, control.Params(id))
	if err != nil {
		return err
	}
	heads := reviewedFromWorkflow(shown.Workflow)
	if len(heads) == 0 {
		return nil
	}
	named, err := decideCommits(heads, commits, yes, cmd.OutOrStdout(), func(prompt string) (bool, error) {
		return confirm(cmd, prompt)
	})
	if err != nil {
		return err
	}
	decision.Reviewed = named
	return nil
}

// decideCommits names the shown heads from --commit flags, or shows them and
// asks before approving.
func decideCommits(heads map[string]string, commits []string, yes bool, out io.Writer, ask func(string) (bool, error)) (map[string]string, error) {
	if len(heads) == 0 {
		return nil, nil
	}
	if len(commits) > 0 {
		return namedCommits(heads, commits)
	}
	if err := writeCommits(out, heads); err != nil {
		return nil, err
	}
	if !yes {
		ok, err := ask("Approve these commits? [y/N] ")
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("not approved: the commits were not confirmed")
		}
	}
	return heads, nil
}

// namedCommits checks a person's --commit flags name each shown head.
func namedCommits(heads map[string]string, flags []string) (map[string]string, error) {
	out := map[string]string{}
	for _, flag := range flags {
		id, head, ok := strings.Cut(flag, "=")
		if !ok || id == "" || head == "" {
			return nil, fmt.Errorf("--commit wants PR=HEAD, got %q", flag)
		}
		shown, exists := heads[id]
		if !exists {
			return nil, fmt.Errorf("--commit names %s, which isn't a pull request shown on this ticket", id)
		}
		if head != shown {
			return nil, fmt.Errorf("--commit names %s at %s; the ticket shows %s", id, head, shown)
		}
		out[id] = head
	}
	for id := range heads {
		if _, ok := out[id]; !ok {
			return nil, fmt.Errorf("--commit is missing %s at %s", id, heads[id])
		}
	}
	return out, nil
}

func writeCommits(w io.Writer, heads map[string]string) error {
	ids := make([]string, 0, len(heads))
	for id := range heads {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, err := fmt.Fprintf(w, "commit %s @ %s\n", id, heads[id]); err != nil {
			return err
		}
	}
	return nil
}

func confirm(cmd *cobra.Command, prompt string) (bool, error) {
	if _, err := fmt.Fprint(cmd.OutOrStdout(), prompt); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

// reviewedFromWorkflow names the pull request heads the ticket shows.
func reviewedFromWorkflow(wf *api.Workflow) map[string]string {
	out := map[string]string{}
	if wf == nil {
		return out
	}
	for _, pr := range wf.PRs {
		if pr.Closed {
			continue
		}
		head := pr.Head
		if pr.Merged && pr.MergedHead != "" {
			head = pr.MergedHead
		}
		if head != "" {
			out[pr.ID] = head
		}
	}
	return out
}

func (a *app) ticketRefreshReviewsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh-reviews <id>",
		Short: "Look a ticket's reviews (pull requests) up on its repos' forges now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rs, err := call(a, cmd, api.RefreshReviewsRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, rs, func(w io.Writer) error {
				var b strings.Builder
				if len(*rs) == 0 {
					fmt.Fprintf(&b, "ticket %s has no review found\n", args[0])
				}
				writeReviews(&b, *rs)
				_, err := io.WriteString(w, b.String())
				return err
			})
		},
	}
}

// ticketMoveCmd is the user's: an agent moving its own ticket would leave
// it for a harness the user didn't choose.
func (a *app) ticketMoveCmd() *cobra.Command {
	var s specFlags
	var off offHostFlags
	c := &cobra.Command{
		Use:   "move <id> (--harness <name> | --off-host)",
		Short: "Move a started ticket to another harness, or off this host for another to work",
		Long: "Move a started ticket to another harness. Its agent stops (a turn under way gets agents.move_grace to " +
			"end), its worktrees and branch are kept, and a new agent starts on the harness given, briefed with a " +
			"handover. A blank --model or --effort is the new harness's default.\n\n" +
			"With --off-host, let a ticket go to another host that shares its tickets and has what it needs (say what with " +
			"`slop-bot ticket set <id> --need`). Its agent is paused when its turn ends: --timeout interrupts a turn still " +
			"running after that long, and a person attached to it is waited for. Then its branches are pushed, a handover " +
			"is posted on it, its claim is released, and its agent and worktrees here go. This host doesn't take it back " +
			"by itself, and its other agents carry on. It stays, with its agent, when something of its work would be " +
			"lost: --wip commits and pushes uncommitted work, which can't be taken back from a public repo.\n\n" +
			"The command waits to say how it went. Interrupted, the move goes on without it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := off.check(cmd); err != nil {
				return err
			}
			if off.set {
				return a.moveOffHost(cmd, args[0], &api.MoveOffHost{WIP: off.wip, TimeoutMS: off.timeout.Milliseconds()})
			}
			m, err := call(a, cmd, api.MoveTicketRoute, new(s.spec()), control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emit(cmd, m, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "moving ticket %s from %s to %s: agent %s is stopping, and a new agent starts on %s with a handover\n",
					args[0], m.From, specText(m.To), m.Agent, m.To.Harness)
				return err
			})
		},
	}
	c.Flags().StringVar(&s.harness, "harness", "", "harness to move it to")
	s.addModelEffort(c)
	c.Flags().BoolVar(&off.set, "off-host", false, "let it go to another host")
	c.Flags().BoolVar(&off.wip, "wip", false, "with --off-host: commit uncommitted work and push it too")
	c.Flags().DurationVar(&off.timeout, "timeout", 0, "with --off-host: interrupt a turn still running after this long, e.g. 10m")
	c.MarkFlagsOneRequired("harness", "off-host")
	for _, f := range []string{"harness", "model", "effort"} {
		c.MarkFlagsMutuallyExclusive(f, "off-host")
	}
	return c
}

// offHostFlags are `ticket move --off-host`'s.
type offHostFlags struct {
	set, wip bool
	timeout  time.Duration
}

func (f *offHostFlags) check(cmd *cobra.Command) error {
	timed := cmd.Flags().Changed("timeout")
	switch {
	case f.wip && !f.set:
		return withExit(exitUsage, errors.New("ticket move: --wip goes with --off-host"))
	case timed && !f.set:
		return withExit(exitUsage, errors.New("ticket move: --timeout goes with --off-host"))
	case timed && f.timeout < time.Millisecond:
		return withExit(exitUsage, errors.New("ticket move: --timeout must be more than zero"))
	}
	return nil
}

// moveOffCommand is what lets another host take ticket id.
func moveOffCommand(id string) string { return "`slop-bot ticket move " + id + " --off-host`" }

func (a *app) moveOffHost(cmd *cobra.Command, id string, req *api.MoveOffHost) error {
	m, err := a.letGo(cmd, id, req)
	if err != nil {
		return err
	}
	return a.emit(cmd, m, func(w io.Writer) error {
		_, err := fmt.Fprintln(w, movedOffText(id, m))
		return err
	})
}

// letGo has the daemon let ticket id go, and waits until it has, or says why
// the ticket stays.
func (a *app) letGo(cmd *cobra.Command, id string, req *api.MoveOffHost) (*api.MovedOffHost, error) {
	m, err := call(a, cmd, api.MoveOffHostRoute, req, control.Params(id))
	if err != nil || m.Waits == nil {
		return m, err
	}
	o := &errWriter{w: cmd.ErrOrStderr()}
	o.printf("ticket %s leaves this host once its agent is paused: %s\n", id, statusview.HostAgent(m.Waits, a.clock().Now()))
	o.printf("interrupting this command doesn't stop the move\n")
	if o.err != nil {
		return nil, o.err
	}
	return a.awaitLetGo(cmd, id, m)
}

// awaitLetGo follows the event log from before the move, so neither a quick
// move nor a daemon restart hides how it went.
func (a *app) awaitLetGo(cmd *cobra.Command, id string, asked *api.MovedOffHost) (*api.MovedOffHost, error) {
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	var out *api.MovedOffHost
	seq := asked.EventsAfter
	err = follow(a, cmd, &control.FollowOptions[api.Event]{
		Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
			q := url.Values{"follow": {""}, "after": {strconv.FormatInt(seq, 10)}}
			return control.OpenStream(ctx, c, api.EventsRoute, nil, control.Query(q))
		},
		Each: func(ev *api.Event, _ []byte) error {
			seq = ev.Seq
			if ev.Ticket != id {
				return nil
			}
			switch ev.Type {
			case api.EventMovedOffHost:
				var p api.MovedOffHostPayload
				if err := json.Unmarshal(ev.Payload, &p); err != nil {
					return err
				}
				out = &api.MovedOffHost{Agent: ev.Agent, Pushed: p.Pushed, Needs: p.Needs, Artifacts: p.Artifacts}
				return errLetGo
			case api.EventStaysOnHost:
				var p api.StaysOnHostPayload
				if err := json.Unmarshal(ev.Payload, &p); err != nil {
					return err
				}
				return errors.New(p.Why)
			}
			return nil
		},
	})
	switch {
	case errors.Is(err, errLetGo):
		return out, nil
	case err != nil:
		return nil, err
	case cmd.Context().Err() != nil:
		return nil, cmd.Context().Err()
	}
	return nil, errors.New("the daemon closed the event stream; `slop-bot status` shows whether the ticket has left")
}

// errLetGo ends a wait whose ticket has left.
var errLetGo = errors.New("the ticket has left this host")

// movedOffText is what became of ticket id, let go for another host.
func movedOffText(id string, m *api.MovedOffHost) string {
	out := fmt.Sprintf("ticket %s is off this host, and waits for one that can work it", id)
	if len(m.Needs) > 0 {
		out += " (it needs " + strings.Join(m.Needs, ", ") + ")"
	}
	if len(m.Pushed) > 0 {
		out += "; " + pushedText(m.Pushed)
	}
	if m.Artifacts > 0 {
		out += fmt.Sprintf("; %d artifact revision(s) stay in this host's store", m.Artifacts)
	}
	return out
}

func pushedText(bs []api.PushedBranch) string {
	if len(bs) == 0 {
		return ""
	}
	names := make([]string, len(bs))
	for i, b := range bs {
		names[i] = b.Repo + " " + b.Branch
	}
	return "pushed " + strings.Join(names, ", ")
}

// specText is a spec as one phrase: the harness, then its model and effort
// when set.
func specText(s api.AgentSpec) string {
	out := s.Harness
	if s.Model != "" {
		out += " " + s.Model
	}
	if s.Effort != "" {
		out += " (" + s.Effort + ")"
	}
	return out
}

func writeHarnessHistory(b *strings.Builder, runs []api.HarnessRun) {
	if len(runs) == 0 {
		return
	}
	b.WriteString("- harnesses:\n")
	for _, r := range runs {
		fmt.Fprintf(b, "  - %s: %s, %s %s", r.Started.Format("2006-01-02 15:04"), specText(r.Spec), r.Agent, r.State)
		if r.MovedTo != "" {
			fmt.Fprintf(b, ", moved to %s", r.MovedTo)
		}
		b.WriteString("\n")
	}
}

func writeReviews(b *strings.Builder, rs []api.Review) {
	for _, r := range rs {
		fmt.Fprintf(b, "- review (%s): %s, %s\n", r.Repo, r.URL, r.State)
	}
}

func flags(t *api.Ticket) string {
	var fs []string
	if t.Urgent {
		fs = append(fs, "urgent")
	}
	if t.Background {
		fs = append(fs, "background")
	}
	if t.PutOff {
		fs = append(fs, "put-off")
	}
	if t.AutoMerge {
		fs = append(fs, "auto-merge")
	}
	if len(t.BlockedBy) > 0 {
		fs = append(fs, "blocked")
	}
	for _, n := range t.Needs {
		fs = append(fs, "needs:"+n)
	}
	if t.UnmetNeeds != "" {
		fs = append(fs, "not-here")
	}
	if t.OutgrewHost != "" {
		fs = append(fs, "needs-move")
	}
	if t.WorkedOn != "" {
		fs = append(fs, "on:"+t.WorkedOn)
	}
	if t.SpecError != "" {
		fs = append(fs, "bad-spec")
	}
	return strings.Join(fs, ",")
}

func printTicketTable(w io.Writer, ts []api.Ticket) error {
	rows := [][]string{{"ID", "STATUS", "ASSIGNEE", "FLAGS", "TITLE"}}
	for i := range ts {
		t := &ts[i]
		rows = append(rows, []string{t.ID, t.Status, dash(t.Assignee), dash(flags(t)), t.Title})
	}
	return textfmt.Table(w, "", rows)
}

// dash is textfmt.Dash, short for the many cells that use it.
func dash(s string) string { return textfmt.Dash(s) }

func who(p api.Principal) string {
	if p.Kind == "agent" {
		return "agent " + p.Agent
	}
	return "user"
}

func (a *app) printTicket(cmd *cobra.Command, t *api.Ticket) error {
	return a.emit(cmd, t, func(w io.Writer) error { return writeTicket(w, t) })
}

func putOffLine(t *api.Ticket) string {
	switch {
	case !t.PutOff:
		return ""
	case t.PutOffReason == "":
		return "\n- put off: true"
	}
	return "\n- put off: true (" + t.PutOffReason + ")"
}

func writeWorkflowCommits(b *strings.Builder, wf *api.Workflow) {
	if wf == nil {
		return
	}
	fmt.Fprintf(b, "- workflow: %s/%s\n", wf.Kind, wf.Stage)
	for _, pr := range wf.PRs {
		head := pr.Head
		state := "open"
		if pr.Merged {
			state = "merged"
			if pr.MergedHead != "" {
				head = pr.MergedHead
			}
		} else if pr.Closed {
			state = "closed"
		}
		fmt.Fprintf(b, "- commit %s @ %s (%s)\n", pr.ID, head, state)
	}
}

// writeWorkflowChoice says, on filing, whether the ticket started in the
// team workflow and what decided it, so a default from the primary repo or
// the Settings page is never a surprise.
func writeWorkflowChoice(b *strings.Builder, c *api.WorkflowChoice) {
	if c == nil {
		return
	}
	in := "out"
	if c.In {
		in = "in"
	}
	fmt.Fprintf(b, "- team workflow: %s (%s)\n", in, workflowSourceText(c))
}

func workflowSourceText(c *api.WorkflowChoice) string {
	switch c.Source {
	case "choice":
		return "your choice"
	case "hint":
		return "a workflow kind or parent"
	case "parent":
		return "follows the ticket it was filed from"
	case "repo":
		return "repo " + c.Repo + "'s default, repos[].workflow.enabled"
	case "override":
		return "the default, workflow.enabled, set on the Settings page"
	case "file":
		return "the default, workflow.enabled, from the config file"
	}
	return "the default, workflow.enabled, not set"
}

// writeWhere is what there is to say of the hosts that work the ticket, or may.
func writeWhere(b *strings.Builder, t *api.Ticket) {
	if t.UnmetNeeds != "" {
		fmt.Fprintf(b, "- **won't start here:** %s\n", t.UnmetNeeds)
	}
	if t.OutgrewHost != "" {
		fmt.Fprintf(b, "- **needs another host:** %s. Its agent carries on here; to let another host take it: %s\n",
			t.OutgrewHost, moveOffCommand(t.ID))
	}
	if t.WorkedOn != "" {
		fmt.Fprintf(b, "- **worked on:** %s, where its agent is\n", t.WorkedOn)
	}
}

func writeTicket(w io.Writer, t *api.Ticket) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", t.ID, t.Title)
	fmt.Fprintf(&b, "- status: %s\n- assignee: %s\n", t.Status, dash(t.Assignee))
	fmt.Fprintf(&b, "- agent: harness=%s model=%s effort=%s\n", dash(t.Agent.Harness), dash(t.Agent.Model), dash(t.Agent.Effort))
	fmt.Fprintf(&b, "- auto-merge: %v\n- urgent: %v", t.AutoMerge, t.Urgent)
	if t.UrgentReason != "" {
		fmt.Fprintf(&b, " (%s)", t.UrgentReason)
	}
	if t.Background {
		b.WriteString("\n- background: true")
	}
	b.WriteString(putOffLine(t))
	fmt.Fprintf(&b, "\n- filed by: %s", who(t.CreatedBy))
	if t.Parent != "" {
		fmt.Fprintf(&b, " (from ticket %s)", t.Parent)
	}
	b.WriteString("\n")
	if len(t.Repos) > 0 {
		fmt.Fprintf(&b, "- repos: %s\n", strings.Join(t.Repos, ", "))
	}
	if len(t.Needs) > 0 {
		fmt.Fprintf(&b, "- needs: %s\n", strings.Join(t.Needs, ", "))
	}
	writeShare(&b, t.Share)
	writeWorkflowCommits(&b, t.Workflow)
	writeWorkflowChoice(&b, t.WorkflowChoice)
	writeReviews(&b, t.Reviews)
	writeHarnessHistory(&b, t.Harnesses)
	writeTicketDebt(&b, t.Debt)
	if t.SpecError != "" {
		fmt.Fprintf(&b, "- **won't be scheduled:** %s\n", t.SpecError)
	}
	writeWhere(&b, t)
	if t.StoppedAgent != "" {
		fmt.Fprintf(&b, "- **agent stopped:** %s, as the ticket is %s: `slop-bot ticket assign %s` carries on, `slop-bot ticket cancel %s` ends it\n",
			t.StoppedAgent, api.AssignmentText(t.Assignee), t.ID, t.ID)
	}
	if t.Blockers != nil {
		for _, e := range t.Blockers.BlockedBy {
			fmt.Fprintf(&b, "- waits on %s (%s, %s), added by %s\n", e.Ticket.ID, e.Ticket.Status, e.Ticket.Title, who(e.AddedBy))
		}
		for _, e := range t.Blockers.Blocks {
			fmt.Fprintf(&b, "- blocks %s (%s, %s)\n", e.Ticket.ID, e.Ticket.Status, e.Ticket.Title)
		}
	}
	if t.Body != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimRight(t.Body, "\n"))
	}
	for _, c := range t.Comments {
		fmt.Fprintf(&b, "\n## %s, %s\n\n%s\n", who(c.Author), c.CreatedAt.Format("2006-01-02 15:04"), c.Body)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
