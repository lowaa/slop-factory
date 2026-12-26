package agents

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// notifier records events for `slop-bot events`, and puts slop-bot's own
// notes in the user's inbox. Anything may call it, from any goroutine: it
// holds no state, and calls only its stores.
type notifier struct {
	events   eventLog
	messages userInbox
	logger   *slog.Logger
}

// eventLog is where events are recorded (state.Events).
type eventLog interface {
	Append(ctx context.Context, n *state.NewEvent) (int64, error)
}

// userInbox is where the user's notes are queued (state.Messages).
type userInbox interface {
	Enqueue(ctx context.Context, n *state.NewMessage) (*state.Message, error)
	EnqueueOnce(ctx context.Context, n *state.NewMessage) (bool, error)
}

func (m *Manager) newNotifier(messages *state.Messages) *notifier {
	n := &notifier{messages: messages, logger: m.opts.Logger}
	if m.opts.State != nil {
		n.events = m.opts.State.Events
	}
	return n
}

// event records something for `slop-bot events` and the tests that follow it.
func (n *notifier) event(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any) {
	if err := n.appendEvent(ctx, typ, agent, ticket, payload); err != nil {
		n.logger.Warn("agents: recording an event", "type", typ, "err", err)
	}
}

// appendEvent is event, giving back a failure.
func (n *notifier) appendEvent(ctx context.Context, typ string, agent ident.AgentID, ticket ident.TicketID, payload any) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err == nil {
			raw = b
		}
	}
	_, err := n.events.Append(ctx, &state.NewEvent{Type: state.EventType(typ), Agent: agent, Ticket: ticket, Payload: raw})
	return err
}

// tellUser puts a system message in the user's inbox.
func (n *notifier) tellUser(ctx context.Context, from ident.AgentID, body string) {
	if err := n.queueUserNote(ctx, from, body); err != nil {
		n.logger.Warn("agents: telling the user", "err", err)
	}
}

// tellUserOnce is tellUser for a notice that may repeat while nothing has
// changed (state.Messages.EnqueueOnce).
func (n *notifier) tellUserOnce(ctx context.Context, from ident.AgentID, body string) {
	if err := n.queueUserNoteOnce(ctx, from, body); err != nil {
		n.logger.Warn("agents: telling the user", "err", err)
	}
}

// queueUserNote is tellUser, giving back a failure to queue the message:
// one not queued isn't logged as told.
func (n *notifier) queueUserNote(ctx context.Context, from ident.AgentID, body string) error {
	if _, err := n.messages.Enqueue(ctx, userNote(from, body)); err != nil {
		return err
	}
	n.userTold(ctx, from, body)
	return nil
}

// queueUserNoteOnce is tellUserOnce, giving back a failure to queue the
// message. One that already stands isn't logged as told again.
func (n *notifier) queueUserNoteOnce(ctx context.Context, from ident.AgentID, body string) error {
	queued, err := n.messages.EnqueueOnce(ctx, userNote(from, body))
	if err != nil || !queued {
		return err
	}
	n.userTold(ctx, from, body)
	return nil
}

// userTold records that a note is in the user's inbox.
func (n *notifier) userTold(ctx context.Context, from ident.AgentID, body string) {
	n.event(ctx, EventUserTold, from, "", &api.UserToldPayload{Body: body})
}

// userNote is a system message to the user about agent from, or from
// slop-bot itself when that is empty.
func userNote(from ident.AgentID, body string) *state.NewMessage {
	sender := state.UserParty
	if from != "" {
		sender = state.AgentParty(from)
	}
	return &state.NewMessage{From: sender, To: state.UserParty, Kind: state.KindSystem, Body: body}
}
