package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// The observation commands are the user's: they aren't annotated as agent
// commands, so the briefing doesn't offer them, and the daemon refuses an
// agent's token.

func (a *app) transcriptCmd() *cobra.Command {
	var tail int
	var since, format string
	var followFlag, full bool
	c := &cobra.Command{
		Use:   "transcript <agent|ticket>",
		Short: "Show an agent's conversation: turns, tool calls (long output cut unless --full), usage",
		Long: "Show an agent's conversation, from its harness's own transcript, or slop-bot's retained copy once " +
			"the harness has pruned it. A ticket id means the ticket's latest agent.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if format != "text" && format != "jsonl" {
				return withExit(exitUsage, fmt.Errorf("--format: %q isn't text or jsonl", format))
			}
			q, err := transcriptQuery(tail, since, followFlag, full, a.clock().Now())
			if err != nil {
				return err
			}
			c, err := a.client()
			if err != nil {
				return err
			}
			pos := 0
			return follow(a, cmd, &control.FollowOptions[api.TranscriptEntry]{
				// A follow lost to a restart resumes after the last entry
				// shown.
				Open: func(ctx context.Context) (*control.StreamReader[api.TranscriptEntry], error) {
					if pos > 0 {
						q.Set("after", strconv.Itoa(pos))
					}
					return control.OpenStream(ctx, c, api.TranscriptRoute, nil, control.Params(args[0]), control.Query(q))
				},
				Each: func(e *api.TranscriptEntry, line []byte) error {
					pos = e.Pos
					if format == "jsonl" || a.out.JSON() {
						_, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\n", line)
						return err
					}
					return transcript.Render(cmd.OutOrStdout(), &e.Entry)
				},
			})
		},
	}
	c.Flags().IntVar(&tail, "tail", 0, "only the last N entries")
	c.Flags().StringVar(&since, "since", "", "only entries since a time (RFC 3339) or a duration ago (e.g. 30m)")
	c.Flags().BoolVar(&followFlag, "follow", false, "keep printing as the conversation goes on, until the agent ends")
	c.Flags().StringVar(&format, "format", "text", "text or jsonl")
	c.Flags().BoolVar(&full, "full", false, "don't cut long tool input and output")
	return c
}

// transcriptQuery is the transcript route's query for the flags.
func transcriptQuery(tail int, since string, follow, full bool, now time.Time) (url.Values, error) {
	q := url.Values{}
	if tail > 0 {
		q.Set("tail", strconv.Itoa(tail))
	}
	if since != "" {
		t, err := parseSince(since, now)
		if err != nil {
			return nil, err
		}
		q.Set("since", t.Format(time.RFC3339Nano))
	}
	if follow {
		q.Set("follow", "")
	}
	if full {
		q.Set("full", "")
	}
	return q, nil
}

// parseSince reads --since: a time, or a duration before now.
func parseSince(s string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return time.Time{}, withExit(exitUsage, fmt.Errorf("--since: %q is neither an RFC 3339 time nor a duration like 30m", s))
	}
	return now.Add(-d), nil
}

func (a *app) watchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "watch <agent|ticket>",
		Short: "Follow an agent live: its turns, tool calls, text and state changes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			var seq int64
			started := false
			return follow(a, cmd, &control.FollowOptions[api.Event]{
				// A watch lost to a restart resumes after the last event
				// it saw, so nothing between is missed.
				Open: func(ctx context.Context) (*control.StreamReader[api.Event], error) {
					var q url.Values
					if started {
						q = url.Values{"after": {strconv.FormatInt(seq, 10)}}
					}
					return control.OpenStream(ctx, c, api.WatchRoute, nil, control.Params(args[0]), control.Query(q))
				},
				Each: func(ev *api.Event, line []byte) error {
					seq = ev.Seq
					if ev.Type == api.EventWatchStarted {
						if started {
							return nil // a resumed watch says whom again
						}
						started = true
					}
					return a.emitLine(cmd, ev, line, func(w io.Writer) error {
						_, err := io.WriteString(w, describe(ev, time.Local))
						return err
					})
				},
			})
		},
	}
}

// describeLimit is a harness's plan allowance as of now, for `status`. A
// window that has lapsed since its report shows its figure as the last one
// seen, not as the window's use now.
func describeLimit(l *api.HarnessLimit, now time.Time) string {
	name := l.Name()
	if l.Lapsed(now) {
		if l.ResetsAt.IsZero() {
			return fmt.Sprintf("plan %s: no report since %s (last %.0f%%)\n", name, limitTime(l.ReportedAt), l.UsedPercent)
		}
		return fmt.Sprintf("plan %s: reset %s; no report since (last %.0f%%)\n", name, limitTime(l.ResetsAt), l.UsedPercent)
	}
	s := fmt.Sprintf("plan %s: %.0f%% used (new agents wait at %.0f%%)", name, l.UsedPercent, l.Threshold)
	if !l.ResetsAt.IsZero() {
		s += ", resets " + limitTime(l.ResetsAt)
	}
	if !l.ReportedAt.IsZero() {
		s += ", reported " + textfmt.Duration(now.Sub(l.ReportedAt)) + " ago"
	}
	if l.Held {
		s += ": holding new agents"
	}
	return s + "\n"
}

func limitTime(t time.Time) string { return t.Local().Format("Jan 2 15:04") }

// describe is one watched event as a line for a person, its times in loc.
func describe(ev *api.Event, loc *time.Location) string {
	stamp := "--:--:--"
	if !ev.At.IsZero() {
		stamp = ev.At.In(loc).Format("15:04:05")
	}
	return fmt.Sprintf("[%s] %s\n", stamp, describeEvent(ev, loc))
}

// payload decodes ev's payload as T; a payload it can't read reads as
// empty, which describes the event by its type alone.
func payload[T any](ev *api.Event) *T {
	v := new(T)
	_ = json.Unmarshal(ev.Payload, v)
	return v
}

func describeEvent(ev *api.Event, loc *time.Location) string {
	switch ev.Type {
	case api.EventWatchStarted:
		p := payload[api.WatchTarget](ev)
		what := fmt.Sprintf("watching %s (ticket %s), %s", ev.Agent, ev.Ticket, p.State)
		if p.Ended {
			what += ": it has ended; `slop-bot transcript " + ev.Agent + "` shows what it did"
		}
		return what
	case api.EventTurnStarted:
		return "turn started"
	case api.EventTurnEnded:
		p := payload[api.HarnessPayload](ev)
		what := "turn ended: " + p.Outcome
		if p.Text != "" {
			what += ": " + p.Text
		}
		return what
	case api.EventToolStarted:
		return "tool " + payload[api.HarnessPayload](ev).Tool
	case api.EventToolEnded:
		return "tool done " + payload[api.HarnessPayload](ev).Tool
	case api.EventText:
		return describeText(payload[api.HarnessPayload](ev))
	case api.EventUsage:
		p := payload[api.HarnessPayload](ev)
		return fmt.Sprintf("usage: input %d, output %d", p.InputTokens, p.OutputTokens)
	case api.EventLimit:
		return describeLimitEvent(payload[api.HarnessPayload](ev), loc)
	case api.EventReconnecting:
		return withDetail("waiting for the network", payload[api.HarnessPayload](ev).Text)
	case api.EventWarning:
		return "warning: " + payload[api.HarnessPayload](ev).Text
	case api.EventState:
		p := payload[api.StatePayload](ev)
		what := fmt.Sprintf("state %s → %s", p.From, p.To)
		if p.Reason != "" {
			what += " (" + p.Reason + ")"
		}
		return what
	default:
		return describeLogged(ev, loc)
	}
}

// renderer describes one type of event the agent manager logs.
type renderer func(ev *api.Event, loc *time.Location) string

// typed is a renderer of T's payloads. A payload that isn't a T is left to
// describeUnknown, which shows it as it is.
func typed[T any](f func(p *T, ev *api.Event, loc *time.Location) string) renderer {
	return func(ev *api.Event, loc *time.Location) string {
		p := new(T)
		if len(ev.Payload) > 0 && json.Unmarshal(ev.Payload, p) != nil {
			return describeUnknown(ev)
		}
		return f(p, ev, loc)
	}
}

// plain is a renderer of an event with nothing more to say.
func plain(what string) renderer {
	return func(*api.Event, *time.Location) string { return what }
}

// withDetail is what, then detail in parentheses if there is any.
func withDetail(what, detail string) string {
	if detail == "" {
		return what
	}
	return what + " (" + detail + ")"
}

// indented is s with its continuation lines indented under a "label: ".
func indented(s string) string { return strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ") }

// attached is both of EventAttached's payloads.
type attached struct {
	api.AttachPayload
	Released bool `json:"released"`
}

var loggedRenderers = map[api.EventType]renderer{
	api.EventPermissionAsked: typed(func(p *api.HarnessPayload, _ *api.Event, _ *time.Location) string {
		return "asked permission to run " + p.Tool + ": `slop-bot asks` shows it"
	}),
	api.EventPermissionClosed: typed(func(p *api.HarnessPayload, _ *api.Event, _ *time.Location) string {
		return "permission request closed: " + p.Text
	}),
	api.EventSpawned: typed(func(p *api.SpawnedPayload, _ *api.Event, _ *time.Location) string {
		return "spawned (" + p.Harness + ", " + p.Driver + ")"
	}),
	api.EventResumed: typed(func(p *api.ResumedPayload, _ *api.Event, _ *time.Location) string {
		if p.Adopted {
			return "resumed (adopted a running conversation)"
		}
		return "resumed"
	}),
	api.EventState: typed(func(p *api.StatePayload, _ *api.Event, _ *time.Location) string {
		return withDetail(fmt.Sprintf("state %s → %s", p.From, p.To), p.Reason)
	}),
	api.EventDelivered: typed(func(p *api.DeliveredPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("delivered %d message(s) via %s", p.Count, p.Path)
	}),
	api.EventQueued: typed(func(p *api.QueuedPayload, ev *api.Event, _ *time.Location) string {
		from := p.From
		if from == "" {
			from = ev.Agent
		}
		return fmt.Sprintf("message queued: %s → %s", from, p.To)
	}),
	api.EventNudged: typed(func(p *api.NudgedPayload, _ *api.Event, _ *time.Location) string {
		if p.Nudge == 0 {
			return "nudged"
		}
		return fmt.Sprintf("nudged (%d)", p.Nudge)
	}),
	api.EventUserTold: typed(func(p *api.UserToldPayload, _ *api.Event, _ *time.Location) string {
		return "told you: " + indented(p.Body)
	}),
	api.EventAsked: typed(func(p *api.AskedPayload, _ *api.Event, _ *time.Location) string {
		return "asked: " + indented(p.Question)
	}),
	api.EventFinished: typed(func(p *api.EndedPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("finished", p.Reason)
	}),
	api.EventReleased: typed(func(p *api.EndedPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("released", p.Reason)
	}),
	api.EventSpawnFailed: typed(func(p *api.ErrorPayload, _ *api.Event, _ *time.Location) string {
		return "spawn failed: " + p.Error
	}),
	api.EventMisconfigure: typed(func(p *api.ErrorPayload, _ *api.Event, _ *time.Location) string {
		return "ticket misconfigured: " + p.Error
	}),
	api.EventHeld: typed(func(p *api.HeldPayload, _ *api.Event, loc *time.Location) string {
		return fmt.Sprintf("ticket held: %s's plan window is used up until %s", p.Harness, p.Until.In(loc).Format("Jan 2 15:04"))
	}),
	api.EventMoved: typed(func(p *api.MovedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("ticket moved: %s → %s (%s)", p.From, p.To, p.Why)
	}),
	api.EventUnassigned: typed(func(p *api.AssignmentPayload, _ *api.Event, _ *time.Location) string {
		if p.Assignee == "" {
			return "stopped: its ticket is unassigned"
		}
		return "stopped: its ticket is assigned to " + p.Assignee
	}),
	api.EventReassigned: plain("carrying on: its ticket is assigned to you again"),
	api.EventMovedOffHost: typed(func(p *api.MovedOffHostPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("ticket moved off this host", pushedText(p.Pushed))
	}),
	api.EventStaysOnHost: typed(func(p *api.StaysOnHostPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("ticket stays on this host", p.Why)
	}),
	api.EventSyncFailed: typed(func(p *api.SyncFailedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("ticket sync failed: %s (retry in %s)", p.Error, p.RetryIn)
	}),
	api.EventRetained: plain("transcript retained"),
	api.EventParked: typed(func(p *api.ParkedPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("parked", "was "+p.State)
	}),
	api.EventParkRefused: plain("park refused: its session refused (a person may be in it)"),
	api.EventAskReminded: typed(func(p *api.AskRemindedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("ask %d: you were reminded of it", p.Ask)
	}),
	api.EventConcurrencyChanged: typed(func(p *api.ConcurrencyChangedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("%s: %d → %d (%s), by %s", p.Key, p.Old, p.New, p.Source, p.By)
	}),
	api.EventHostCordoned: plain("host cordoned: no new tickets start"),
	api.EventHostDraining: typed(func(p *api.HostPayload, _ *api.Event, loc *time.Location) string {
		if p.Deadline.IsZero() {
			return "host draining: agents pause as their turns end"
		}
		return "host draining: agents pause as their turns end, cut short at " + p.Deadline.In(loc).Format("Jan 2 15:04")
	}),
	api.EventHostDrained:    plain("host drained: safe to switch off"),
	api.EventHostUncordoned: plain("host back in service"),
	api.EventDefaultHarnessChanged: typed(func(p *api.DefaultHarnessChangedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("default harness: %s → %s (%s), by %s", p.Old, p.New, p.Source, p.By)
	}),
	api.EventSettingChanged: typed(func(p *api.SettingChangedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("%s: %t → %t (%s), by %s", p.Key, p.Old, p.New, p.Source, p.By)
	}),
	api.EventConfigReloaded: typed(func(p *api.ConfigReloadedPayload, _ *api.Event, _ *time.Location) string {
		s := "config reloaded by " + p.By + ": "
		if len(p.Applied) == 0 {
			s += "nothing applied"
		} else {
			s += strings.Join(p.Applied, ", ")
		}
		if len(p.Pending) > 0 {
			s += "; needs a restart: " + strings.Join(p.Pending, ", ")
		}
		return s
	}),
	api.EventMergeAuthorised: plain("merge authorised"),
	api.EventMergeRefused: typed(func(p *api.MergeRefusedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("merge refused (%s): %s", p.Kind, p.Detail)
	}),
	api.EventAttaching: typed(func(p *api.AttachPayload, _ *api.Event, _ *time.Location) string {
		return withDetail("attaching for "+p.Holder, nowOrWait(p.Now))
	}),
	api.EventAttached: typed(func(p *attached, _ *api.Event, _ *time.Location) string {
		if p.Released {
			return "released to " + p.Holder
		}
		return withDetail("attached by "+p.Holder, nowOrWait(p.Now))
	}),
	api.EventReattached: typed(func(p *api.ReattachedPayload, _ *api.Event, _ *time.Location) string {
		return "reattached by " + p.Holder
	}),
	api.EventHandedBack: typed(func(p *api.HandedBackPayload, _ *api.Event, _ *time.Location) string {
		what := fmt.Sprintf("handed back (%s): %s", p.Why, p.Outcome)
		if p.ConversationWas != "" {
			what += ", conversation id changed from " + p.ConversationWas
		}
		return what
	}),
	api.EventTUILaunched: typed(func(p *api.TUILaunchedPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("tui launched (pid %d)", p.PID)
	}),
	api.EventJoinedExit: typed(func(p *api.JoinedExitPayload, _ *api.Event, _ *time.Location) string {
		return fmt.Sprintf("joined session exited (%d)", p.Exit)
	}),
}

func nowOrWait(now bool) string {
	if now {
		return "interrupting its turn"
	}
	return "after its turn"
}

// describeLogged is an event the agent manager logged, or one this CLI
// predates: shown with its payload as it is, so a newer daemon's events are
// never hidden.
func describeLogged(ev *api.Event, loc *time.Location) string {
	if r, ok := loggedRenderers[ev.Type]; ok {
		return r(ev, loc)
	}
	return describeUnknown(ev)
}

// describeUnknown is ev's type and its payload on one line.
func describeUnknown(ev *api.Event) string {
	if len(ev.Payload) == 0 {
		return string(ev.Type)
	}
	var b bytes.Buffer
	if json.Compact(&b, ev.Payload) != nil {
		b.Reset()
		b.WriteString(strings.Join(strings.Fields(string(ev.Payload)), " "))
	}
	return string(ev.Type) + " " + b.String()
}

func describeText(p *api.HarnessPayload) string {
	what := "text: " + strings.ReplaceAll(strings.TrimRight(p.Text, "\n"), "\n", "\n    ")
	if p.Truncated > 0 {
		what += fmt.Sprintf(" … (%d more bytes)", p.Truncated)
	}
	return what
}

func describeLimitEvent(p *api.HarnessPayload, loc *time.Location) string {
	what := fmt.Sprintf("plan: %.0f%% used", p.UsedPercent)
	if p.Window != "" {
		what = fmt.Sprintf("plan %s: %.0f%% used", p.Window, p.UsedPercent)
	}
	if !p.ResetsAt.IsZero() {
		what += ", resets " + p.ResetsAt.In(loc).Format("Jan 2 15:04")
	}
	return what
}
