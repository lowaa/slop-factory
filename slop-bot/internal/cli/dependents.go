package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// dependentsFlags say what becomes of the unfinished tickets that wait on one
// being cancelled.
type dependentsFlags struct {
	keep, unblock bool
	replaceWith   string
}

const (
	keepBlockedFlag = "keep-blocked"
	unblockFlag     = "unblock-dependents"
	replaceFlag     = "replace-with"
)

// dependentsHelp is what each choice does, for its flag's help and for a
// refusal that offers it.
var dependentsHelp = map[tickets.DependentsChoice]struct{ flag, does string }{
	tickets.DependentsKeepBlocked: {"--" + keepBlockedFlag, "leave them waiting on the cancelled ticket; \"Needs attention\" lists it until that is settled"},
	tickets.DependentsUnblock:     {"--" + unblockFlag, "lift this blocker from them, and no other they have"},
	tickets.DependentsReplace:     {"--" + replaceFlag + " <id>", "have them wait on that ticket instead"},
}

func (d *dependentsFlags) add(c *cobra.Command) {
	usage := func(choice tickets.DependentsChoice) string {
		return "when unfinished tickets wait on the one you cancel: " + dependentsHelp[choice].does
	}
	f := c.Flags()
	f.BoolVar(&d.keep, keepBlockedFlag, false, usage(tickets.DependentsKeepBlocked))
	f.BoolVar(&d.unblock, unblockFlag, false, usage(tickets.DependentsUnblock))
	f.StringVar(&d.replaceWith, replaceFlag, "", usage(tickets.DependentsReplace)+" (its `id`)")
	c.MarkFlagsMutuallyExclusive(keepBlockedFlag, unblockFlag, replaceFlag)
}

// decision is the choice the flags make, nil for none.
func (d *dependentsFlags) decision(c *cobra.Command) *api.DependentsDecision {
	switch {
	case d.keep:
		return &api.DependentsDecision{Choice: string(tickets.DependentsKeepBlocked)}
	case d.unblock:
		return &api.DependentsDecision{Choice: string(tickets.DependentsUnblock)}
	case c.Flags().Changed(replaceFlag):
		// Sent blank too, for the daemon to refuse, not drop.
		return &api.DependentsDecision{Choice: string(tickets.DependentsReplace), ReplaceWith: d.replaceWith}
	}
	return nil
}

// tellDependents explains a cancellation refused for want of a decision: to a
// person, the flags that make one, and to a script the whole refusal as JSON.
func (a *app) tellDependents(err error) {
	refused := (*control.APIError)(nil)
	if !errors.As(err, &refused) || refused.Dependents == nil {
		return
	}
	if a.out.JSON() {
		_ = printJSON(a.deps.Stdout, refused.Body())
	}
	writeDependentsHelp(a.deps.Stderr, refused.Dependents)
}

func writeDependentsHelp(w io.Writer, d *api.CancelDependents) {
	_, _ = fmt.Fprintf(w, "\nThese wait on what you would cancel:\n")
	for _, t := range d.Dependents {
		_, _ = fmt.Fprintf(w, "  %s %q (%s) waits on %s\n", t.Ticket.ID, t.Ticket.Title, t.Ticket.Status, t.WaitsOn)
	}
	_, _ = fmt.Fprintf(w, "Nothing was changed. Cancel it again with one of:\n")
	for _, c := range d.Choices {
		// One a newer daemon offers has no flag here.
		if h, ok := dependentsHelp[tickets.DependentsChoice(c)]; ok {
			_, _ = fmt.Fprintf(w, "  %-22s %s\n", h.flag, h.does)
		}
	}
}
