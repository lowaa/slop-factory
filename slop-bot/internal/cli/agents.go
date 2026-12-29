package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/msgfmt"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

func (a *app) agentCmds() []*cobra.Command {
	return []*cobra.Command{
		a.tellCmd(), a.inboxCmd(), a.askCmd(), a.asksCmd(), a.permitCmd(true), a.permitCmd(false), a.discussCmd(), a.discussionsCmd(),
		a.readyToMergeCmd(), a.doneCmd(), a.reviewCmd(), a.waitCmd(), a.statusCmd(), a.eventsCmd(), a.autonomyCmd(), a.concurrencyCmd(), a.transcriptCmd(), a.watchCmd(),
		a.attachCmd(), a.detachCmd(),
	}
}

func (a *app) printOK(cmd *cobra.Command, format string, args ...any) error {
	_, err := fmt.Fprintf(cmd.OutOrStdout(), format+"\n", args...)
	return err
}

func (a *app) tellCmd() *cobra.Command {
	var all, interrupt, merge bool
	c := &cobra.Command{
		Use:   "tell <agent|ticket|user> <text>",
		Short: "Message an agent, every agent (--all), or the user",
		Long: "Message an agent (by id, or by its ticket's id), every working agent with --all, " +
			"or the user. A user's message to an agent waiting on an ask is its answer. " +
			"The user's --merge (or just \"merge\" to an agent in waiting_merge) authorises the agent to merge " +
			"its ticket's work, which a ticket without AutoMerge needs.",
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case all:
				return cobra.ExactArgs(1)(cmd, args)
			case merge:
				return cobra.RangeArgs(1, 2)(cmd, args)
			}
			return cobra.ExactArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			in := api.Tell{All: all, Interrupt: interrupt, Merge: merge}
			if !all {
				in.To = args[0]
			}
			if len(args) > 1 || all {
				in.Text = args[len(args)-1]
			}
			out, err := call(a, cmd, api.TellRoute, &in)
			if err != nil {
				return err
			}
			return a.emit(cmd, out, func(w io.Writer) error { _, err := fmt.Fprintf(w, "told %d\n", out.Recipients); return err })
		},
	}
	c.Flags().BoolVar(&all, "all", false, "every working agent")
	c.Flags().BoolVar(&interrupt, "interrupt", false, "stop the agent's current turn first (user, or the epic lead for its own child)")
	c.Flags().BoolVar(&merge, "merge", false, "authorise the agent to merge its ticket's work; the text is optional (user only)")
	return agentCmd(c)
}

func (a *app) inboxCmd() *cobra.Command {
	var follow, log bool
	var target string
	c := &cobra.Command{
		Use:   "inbox",
		Short: "Read your messages (with --log, the history)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if log {
				q := url.Values{}
				if target != "" {
					q.Set("target", target)
				}
				msgs, err := call(a, cmd, api.InboxLogRoute, nil, control.Query(q))
				if err != nil {
					return err
				}
				return a.printMessages(cmd, *msgs, true)
			}
			if !follow {
				return a.readInbox(cmd, true)
			}
			return a.followInbox(cmd)
		},
	}
	c.Flags().BoolVar(&follow, "follow", false, "keep reading as messages arrive")
	c.Flags().BoolVar(&log, "log", false, "the message history (user only)")
	c.Flags().StringVar(&target, "target", "", "with --log, only messages to or from this agent")
	return agentCmd(c)
}

// readInbox prints the caller's unread messages, then marks them read: a
// read cut short between the two shows them again, rather than losing them.
func (a *app) readInbox(cmd *cobra.Command, sayEmpty bool) error {
	msgs, err := call(a, cmd, api.InboxRoute, nil)
	if err != nil {
		return err
	}
	if err := a.printMessages(cmd, *msgs, sayEmpty); err != nil || len(*msgs) == 0 {
		return err
	}
	ack := &api.InboxAck{}
	for _, m := range *msgs {
		ack.IDs = append(ack.IDs, m.ID)
	}
	_, err = call(a, cmd, api.InboxAckRoute, ack)
	return err
}

func (a *app) printMessages(cmd *cobra.Command, msgs []api.Message, sayEmpty bool) error {
	w := cmd.OutOrStdout()
	if a.out.JSON() {
		if sayEmpty {
			return printJSON(w, msgs)
		}
		// A follow's reads are a stream: one message a line, so a reader
		// can take each as it comes.
		for i := range msgs {
			if err := a.emitLine(cmd, &msgs[i], nil, nil); err != nil {
				return err
			}
		}
		return nil
	}
	if len(msgs) == 0 && sayEmpty {
		_, err := fmt.Fprintln(w, "no new messages")
		return err
	}
	for _, m := range msgs {
		body := m.Body
		if a.deps.Token != "" {
			// An agent weighs a message by its header, so a body mustn't be
			// able to print one (a TUI agent reads all its messages here).
			body = msgfmt.Quote(body)
		}
		if _, err := fmt.Fprintf(w, "[%s] from %s (%s):\n%s\n\n", m.CreatedAt.Format("15:04"), sender(&m), m.Kind, body); err != nil {
			return err
		}
	}
	return nil
}

// sender names who a message is from: slop-bot's own system and nudge
// messages are recorded as from the user.
func sender(m *api.Message) string {
	if m.Kind == "system" || m.Kind == "nudge" {
		return "slop-bot"
	}
	return m.From
}

// inboxWakers are the events that may mean a message for the reader.
var inboxWakers = map[api.EventType]bool{api.EventQueued: true, api.EventUserTold: true, api.EventAsked: true}

// followInbox prints new messages as they arrive. It waits on the daemon's
// event log, from now, and re-reads the inbox when a message is queued,
// rather than polling; through a daemon restart it picks the log up where
// it left it.
func (a *app) followInbox(cmd *cobra.Command) error {
	c, err := a.client()
	if err != nil {
		return err
	}
	var seq int64
	return follow(a, cmd, &control.FollowOptions[api.Event]{
		Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
			after := "now"
			if seq > 0 {
				after = strconv.FormatInt(seq, 10)
			}
			return control.OpenStream(ctx, c, api.EventsRoute, nil, control.Query(url.Values{"follow": {""}, "after": {after}}))
		},
		// "now" is fixed once the stream is open, so a message queued before
		// it is in this read and one queued after it arrives as an event. A
		// stream lost before its first event resumes from "now" too: what
		// came while it was away is read here then.
		Opened: func(context.Context, bool) error { return control.AsLost(a.readInbox(cmd, false)) },
		// The inbox's own reads may meet the daemon going away too: that is
		// the stream lost, not the follow's end.
		Each: func(ev *api.Event, _ []byte) error {
			seq = ev.Seq
			if inboxWakers[ev.Type] {
				return control.AsLost(a.readInbox(cmd, false))
			}
			return nil
		},
	})
}

func (a *app) askCmd() *cobra.Command {
	var in api.NewAsk
	c := &cobra.Command{
		Use:   "ask <question>",
		Short: "Ask the user a question; returns at once, the answer arrives as a message",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Question = args[0]
			if _, err := call(a, cmd, api.AskRoute, &in); err != nil {
				return err
			}
			return a.printOK(cmd, "asked. Carry on with what doesn't depend on the answer, then end your turn: the answer arrives as a message.")
		},
	}
	c.Flags().StringArrayVar(&in.Options, "option", nil, "a choice; repeat")
	c.Flags().StringVar(&in.Recommend, "recommend", "", "the option you recommend")
	return agentCmd(c)
}

func (a *app) asksCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "asks",
		Short: "List agents' open questions, oldest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			got, err := call(a, cmd, api.AsksRoute, nil)
			if err != nil {
				return err
			}
			asks := *got
			if a.out.JSON() {
				return printJSON(cmd.OutOrStdout(), asks)
			}
			if len(asks) == 0 {
				return a.printOK(cmd, "no open questions")
			}
			var b strings.Builder
			for _, q := range asks {
				ago := textfmt.Duration(clock.Since(a.clock(), q.CreatedAt))
				if q.Permission != nil {
					// The question already shows the whole call, and how to
					// answer it.
					fmt.Fprintf(&b, "%s asks permission (ask %d, %s ago):\n%s\n\n", q.Agent, q.ID, ago, indent(q.Question))
					continue
				}
				fmt.Fprintf(&b, "%s asks (%s ago): %s\n", q.Agent, ago, q.Question)
				for i, o := range q.Options {
					fmt.Fprintf(&b, "  %d. %s\n", i+1, o)
				}
				if q.Recommend != "" {
					fmt.Fprintf(&b, "  recommends: %s\n", q.Recommend)
				}
				fmt.Fprintf(&b, "  answer: slop-bot tell %s \"...\"\n\n", q.Agent)
			}
			_, err = io.WriteString(cmd.OutOrStdout(), b.String())
			return err
		},
	}
}

// indent indents every line of s by two spaces.
func indent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// permitCmd is `allow` (allow true) or `deny`: the user's answer to a
// permission ask, bound to the one request it was asked for.
func (a *app) permitCmd(allow bool) *cobra.Command {
	use, short, args := "deny <ask> [reason]", "Deny a permission ask's tool call; the reason goes to the agent", cobra.RangeArgs(1, 2)
	if allow {
		use, short, args = "allow <ask>", "Allow a permission ask's tool call to run", cobra.ExactArgs(1)
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + ". The ask is the id `slop-bot asks` and the inbox show; " +
			"the answer reaches only the request that ask was for, and is refused once it has closed.",
		Args: args,
		RunE: func(cmd *cobra.Command, args []string) error {
			in := &api.Permit{Allow: allow}
			if len(args) == 2 {
				in.Reason = args[1]
			}
			if _, err := call(a, cmd, api.PermitRoute, in, control.Params(args[0])); err != nil {
				return err
			}
			verb := "denied"
			if allow {
				verb = "allowed"
			}
			return a.printOK(cmd, "%s: ask %s answered", verb, args[0])
		},
	}
}

func (a *app) discussCmd() *cobra.Command {
	var in api.Discuss
	c := &cobra.Command{
		Use:   "discuss <decision>",
		Short: "Raise a risky, costly-to-undo decision for human review, then end your turn",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Decision = args[0]
			if _, err := call(a, cmd, api.DiscussRoute, &in); err != nil {
				return err
			}
			return a.printOK(cmd, "raised for review. End your turn: the resolution arrives as a message.")
		},
	}
	c.Flags().StringArrayVar(&in.Options, "option", nil, "an option; repeat")
	c.Flags().StringVar(&in.Recommend, "recommend", "", "the option you recommend")
	return agentCmd(c)
}

func (a *app) discussionsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "discussions",
		Short: "The review stream: tickets waiting on a risky decision",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			got, err := call(a, cmd, api.DiscussionsRoute, nil)
			if err != nil {
				return err
			}
			ts := *got
			if a.out.JSON() {
				return printJSON(cmd.OutOrStdout(), ts)
			}
			if len(ts) == 0 {
				return a.printOK(cmd, "nothing waiting for review")
			}
			var b strings.Builder
			for i := range ts {
				t := &ts[i]
				fmt.Fprintf(&b, "# %s: %s\n", t.ID, t.Title)
				if t.Decision != "" {
					fmt.Fprintf(&b, "%s\n", t.Decision)
				}
				fmt.Fprintf(&b, "resolve: slop-bot discussions resolve %s \"...\"\n\n", t.ID)
			}
			_, err = io.WriteString(cmd.OutOrStdout(), b.String())
			return err
		},
	}
	c.AddCommand(&cobra.Command{
		Use:   "resolve <ticket> <resolution>",
		Short: "Resolve a discussion: the agent carries on with your decision",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := call(a, cmd, api.ResolveRoute, &api.Resolve{Resolution: args[1]}, control.Params(args[0])); err != nil {
				return err
			}
			return a.printOK(cmd, "resolved %s", args[0])
		},
	})
	return c
}

func (a *app) readyToMergeCmd() *cobra.Command {
	var pr string
	c := &cobra.Command{
		Use:   "ready-to-merge",
		Short: "Say the work is ready to merge (tickets without AutoMerge), then end your turn",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.ReadyToMergeRoute, &api.ReadyToMerge{PR: pr}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted. End your turn: you'll be told when to merge.")
		},
	}
	c.Flags().StringVar(&pr, "pr", "", "the review's URL (pull request), checked against the ticket's repos and branches where their forge is known")
	return agentCmd(c)
}

func (a *app) doneCmd() *cobra.Command {
	var summary string
	c := &cobra.Command{
		Use:   "done --summary <text>",
		Short: "Say the ticket's goal is met; it finishes when your turn ends",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.DoneRoute, &api.Done{Summary: summary}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted: the ticket finishes when this turn ends.")
		},
	}
	c.Flags().StringVar(&summary, "summary", "", "what was done, for the ticket (required)")
	_ = c.MarkFlagRequired("summary")
	return agentCmd(c)
}

func (a *app) waitCmd() *cobra.Command {
	var note string
	c := &cobra.Command{
		Use:   "wait",
		Short: "Park between turns, waiting for the workflow to wake you (leads wait for child PRs)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.WaitRoute, &api.Note{Note: note}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted: waiting. End your turn.")
		},
	}
	c.Flags().StringVar(&note, "note", "", "progress note shown in status")
	return agentCmd(c)
}

func (a *app) reviewCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "review",
		Short: "Team-workflow hand-off: submit, approve or request-changes",
	}
	var pr, note string
	submit := &cobra.Command{
		Use:   "submit",
		Short: "Dev: hand the ticket to a fresh reviewer; Lead: submit the epic for human review",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.ReviewRoute, &api.ReviewCommand{Action: "submit", PR: pr, Note: note}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted: handing this ticket to review. End your turn.")
		},
	}
	submit.Flags().StringVar(&pr, "pr", "", "pull request URL")
	submit.Flags().StringVar(&note, "note", "", "note to record on the ticket")
	approve := &cobra.Command{
		Use:   "approve",
		Short: "Reviewer: approve the PR and wake the lead to merge",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.ReviewRoute, &api.ReviewCommand{Action: "approve", Note: note}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted: approved. The lead will merge. End your turn.")
		},
	}
	approve.Flags().StringVar(&note, "note", "", "note to record on the ticket")
	request := &cobra.Command{
		Use:   "request-changes",
		Short: "Reviewer: send the ticket back to the dev (their context is resumed) for fixes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := call(a, cmd, api.ReviewRoute, &api.ReviewCommand{Action: "request-changes", Note: note}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted: changes requested. End your turn.")
		},
	}
	request.Flags().StringVar(&note, "note", "", "note to record on the ticket")
	c.AddCommand(submit, approve, request)
	return agentCmd(c)
}

func (a *app) statusCmd() *cobra.Command {
	var settings bool
	c := &cobra.Command{
		Use:   "status",
		Short: "Show every agent: its ticket, state, last activity, and progress note",
		Long: "First, if you have cordoned or drained the host, that, since when, and who a drain still waits for. " +
			"Then what needs you: open questions and permission asks, discussions, merges waiting for your go-ahead, " +
			"stalled agents, agent-filed tickets no one has taken and unread messages, each kind with its count and the command that acts on it (an agent's status has none of it). " +
			"Then every agent: its ticket and the ticket's status, its state and how long it has held it, " +
			"when it last did anything and its last tool, harness, model and effort, pool, open blockers and " +
			"note; and above them the pools' use, autonomy and its budget, and each harness's plan allowance. " +
			"With --settings, the values the daemon runs with too, and where each came from.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := call(a, cmd, api.StatusRoute, nil)
			if err != nil {
				return err
			}
			localFeed(st.TicketFeed)
			return a.emit(cmd, st, func(w io.Writer) error { return writeStatus(w, st, a.clock().Now(), settings) })
		},
	}
	c.Flags().BoolVar(&settings, "settings", false, "also show the daemon's settings, and where each came from")
	c.AddCommand(agentCmd(&cobra.Command{
		Use:   "set <note>",
		Short: "Set your one-line progress note",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := call(a, cmd, api.NoteRoute, &api.Note{Note: args[0]}); err != nil {
				return err
			}
			return a.printOK(cmd, "noted")
		},
	}))
	return agentCmd(c)
}

// writeStatus is `status` for a person: the TUI's summary and rows, and
// each plan window in full.
func writeStatus(w io.Writer, st *api.Status, now time.Time, settings bool) error {
	out := &errWriter{w: w}
	if host := statusview.Host(st.Host, now); host != "" {
		out.printf("%s\n", host)
	}
	if away := statusview.TicketsAway(st, now); away != "" {
		out.printf("%s\n", away)
	}
	if st.Attention != nil {
		out.printf("%s\n", statusview.Attention(st.Attention))
	}
	if st.Revision != "" {
		out.printf("revision %s\n", shortRevision(st.Revision))
	}
	out.printf("%s\n", statusview.Summary(st))
	if d := st.DefaultHarness; d != nil && (d.Source == string(config.Override) || d.Ignored != "") {
		out.printf("default harness: %s\n", describeDefault(d))
	}
	for _, l := range st.Limits {
		out.printf("%s", describeLimit(&l, now))
	}
	if len(st.Agents) == 0 {
		out.printf("no live agents\n")
	} else if out.err == nil {
		out.err = textfmt.Table(out, "", append([][]string{statusview.Columns}, statusview.Rows(st, now)...))
	}
	if len(st.Unstartable) > 0 {
		out.printf("\nwaiting for another host:\n")
		for _, t := range st.Unstartable {
			out.printf("  %s %s: %s\n", t.ID, t.Title, t.Why)
		}
	}
	writeOutgrown(out, st.Agents)
	if settings {
		out.printf("\nsettings:\n")
		writeSettings(out, st.Settings)
	}
	return out.err
}

// writeOutgrown lists the tickets worked here that have come to need what
// this host lacks.
func writeOutgrown(out *errWriter, agents []api.AgentStatus) {
	said := false
	for i := range agents {
		a := &agents[i]
		if a.OutgrewHost == "" || a.LeavingHost {
			continue
		}
		if !said {
			out.printf("\nworked here, but need another host (agents carry on until you move them):\n")
			said = true
		}
		out.printf("  %s %s: %s: %s\n", a.Ticket, a.Title, a.OutgrewHost, moveOffCommand(a.Ticket))
	}
}

func (a *app) eventsCmd() *cobra.Command {
	var followFlag bool
	var after int64
	c := &cobra.Command{
		Use:   "events",
		Short: "Print the daemon's event log, as JSON lines",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			seq := after
			return follow(a, cmd, &control.FollowOptions[api.Event]{
				Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
					q := url.Values{"after": {strconv.FormatInt(seq, 10)}}
					if followFlag {
						q.Set("follow", "")
					}
					return control.OpenStream(ctx, c, api.EventsRoute, nil, control.Query(q))
				},
				Each: func(ev *api.Event, line []byte) error {
					seq = ev.Seq
					_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\n", line)
					return err
				},
			})
		},
	}
	c.Flags().BoolVar(&followFlag, "follow", false, "keep streaming new events")
	c.Flags().Int64Var(&after, "after", 0, "start after this event")
	return c
}

func (a *app) autonomyCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "autonomy [on|off|status]",
		Short:     "Whether agent-filed tickets are worked without a person",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off", "status"},
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *api.Autonomy
			var err error
			switch {
			case len(args) == 0 || args[0] == "status":
				out, err = call(a, cmd, api.AutonomyRoute, nil)
			case args[0] == "on" || args[0] == "off":
				out, err = call(a, cmd, api.SetAutonomyRoute, &api.Autonomy{Enabled: args[0] == "on"})
			default:
				return withExit(exitUsage, fmt.Errorf("autonomy: %q isn't on, off or status", args[0]))
			}
			if err != nil {
				return err
			}
			return a.emit(cmd, out, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "autonomy %s\n", map[bool]string{true: "on", false: "off"}[out.Enabled])
				return err
			})
		},
	}
}

// AgentReference builds both lists at startup so agents never read the live
// command tree as their briefings change.
func AgentReference(root *cobra.Command) briefing.Commands {
	return briefing.Commands{All: agentCommands(root, true), WithoutDebtAdd: agentCommands(root, false)}
}

func agentCommands(root *cobra.Command, debtEnabled bool) string {
	var b strings.Builder
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Annotations[agentAnnotation] != "yes" || sub.Hidden {
				continue
			}
			if !debtEnabled && sub.Name() == "add" && c.Name() == "debt" {
				continue
			}
			if sub.Runnable() {
				usage := sub.CommandPath()
				if _, args, ok := strings.Cut(sub.Use, " "); ok {
					usage += " " + args
				}
				fmt.Fprintf(&b, "- `%s`: %s\n", usage, sub.Short)
			}
			walk(sub)
		}
	}
	walk(root)
	return b.String()
}
