package control

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
)

// dependentsError is a refusal that tells its caller what waits on the ticket.
type dependentsError struct {
	error
	dependents *api.CancelDependents
}

func (e *dependentsError) Unwrap() error { return e.error }

// WithDependents is err, answered with d beside its code: what the caller
// needs to decide.
func WithDependents(err error, d *api.CancelDependents) error { return &dependentsError{err, d} }

func dependentsToWire(d *api.CancelDependents) *pb.CancelDependents {
	out := &pb.CancelDependents{Ticket: d.Ticket, Choices: d.Choices}
	for _, w := range d.Dependents {
		out.Dependents = append(out.Dependents, &pb.Dependent{WaitsOn: w.WaitsOn,
			Ticket: &pb.TicketRef{Id: w.Ticket.ID, Title: w.Ticket.Title, Status: w.Ticket.Status}})
	}
	return out
}

func dependentsFromWire(d *pb.CancelDependents) *api.CancelDependents {
	if d == nil {
		return nil
	}
	out := &api.CancelDependents{Ticket: d.GetTicket(), Choices: d.GetChoices()}
	for _, w := range d.GetDependents() {
		t := w.GetTicket()
		out.Dependents = append(out.Dependents, api.Dependent{WaitsOn: w.GetWaitsOn(),
			Ticket: api.TicketRef{ID: t.GetId(), Title: t.GetTitle(), Status: t.GetStatus()}})
	}
	return out
}
