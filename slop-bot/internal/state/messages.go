package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// LeadSweepPrefix starts every periodic lead sweep notice's body. A sweep is
// a system notice from slop-bot (UserParty); older databases also hold sweep
// piles queued as tells before sweeps had their own kind.
const LeadSweepPrefix = "Periodic sweep"

// IsLeadSweep reports whether m is a periodic lead sweep notice.
func IsLeadSweep(m *Message) bool {
	return m.Kind == KindSystem && m.From == UserParty && strings.HasPrefix(m.Body, LeadSweepPrefix)
}

// legacyLeadSweepBody matches the whole body of a sweep notice queued before
// sweep notices had their own kind. A tell that merely starts with the same
// words is not a sweep.
//
// compat-shim: remove after 2027-02-01, with isLegacyLeadSweep (debt 145).
var legacyLeadSweepBody = regexp.MustCompile(
	`^` + regexp.QuoteMeta(LeadSweepPrefix) +
		` \(every [0-9]+(?:\.[0-9]+)?(?:ns|us|µs|μs|ms|s|m|h)(?:[0-9]+(?:\.[0-9]+)?(?:ns|us|µs|μs|ms|s|m|h))*\):` +
		` epic [A-Za-z0-9._~:-]{1,64} is still open` +
		`(?: with active tickets: (#[A-Za-z0-9._~:-]{1,64} [a-z_]+/[a-z_]+)(?:, #[A-Za-z0-9._~:-]{1,64} [a-z_]+/[a-z_]+)*)?` +
		`\. Check whether anything is unexpectedly stuck \(waiting on a human, an unmerged PR, a failed step\) and progress it; leave deliberate waits alone\.$`)

func isLegacyLeadSweep(m *Message) bool {
	return m.Kind == KindTell && m.From == UserParty && legacyLeadSweepBody.MatchString(m.Body)
}

// LeadSweepCompaction says what CompactLeadSweeps did for one lead.
type LeadSweepCompaction struct {
	Lead    Party
	KeptID  int64
	Removed int
	Updated bool
}

// Party is a message's sender or recipient: the user, or an agent.
type Party string

// UserParty is the user. No agent id may equal it (the agents table refuses
// one), so a Party is never ambiguous.
const UserParty Party = "user"

// AgentParty is the agent with id.
func AgentParty(id ident.AgentID) Party { return Party(id) }

// PartyOf is the party a caller sends as: who sent a message comes from the
// caller, never from an argument.
func PartyOf(p ident.Principal) Party {
	if p.IsUser() {
		return UserParty
	}
	return AgentParty(p.Agent)
}

// MessageKind says what a message is for.
type MessageKind string

const (
	KindTell MessageKind = "tell"
	// KindAsk is an agent's question to the user; see Messages.Ask.
	KindAsk MessageKind = "ask"
	// KindAnswer is the user's reply to an agent with open asks; see
	// Messages.Answer.
	KindAnswer MessageKind = "answer"
	KindNudge  MessageKind = "nudge"
	KindSystem MessageKind = "system"
)

// MessageStatus is how far a message has got to its recipient.
type MessageStatus string

const (
	StatusQueued    MessageStatus = "queued"
	StatusDelivered MessageStatus = "delivered"
	StatusRead      MessageStatus = "read"
)

// DeliveryPath is how a message reached its recipient. It is recorded for
// the audit trail; the delivery policy that picks one lives with the
// harness driver.
type DeliveryPath string

const (
	// DeliverySteer is mid-turn, where the protocol can steer.
	DeliverySteer DeliveryPath = "steer"
	// DeliveryTurn is as the next turn.
	DeliveryTurn DeliveryPath = "turn"
	// DeliveryHook is through a harness hook, e.g. PostToolUse.
	DeliveryHook DeliveryPath = "hook"
	// DeliveryAttach is shown to the person attaching or handing back.
	DeliveryAttach DeliveryPath = "attach"
	// DeliveryInbox is the recipient pulling it with `slop-bot inbox`.
	DeliveryInbox DeliveryPath = "inbox"
	// DeliveryPointer is a TUI agent told to run `slop-bot inbox`, its text
	// not typed: the message stays in the agent's inbox until it reads it.
	DeliveryPointer DeliveryPath = "pointer"
)

// Message is one inbox message.
type Message struct {
	Files *MessageFiles
	// Links are slop-bot's, for the reader to follow: unlike a URL in the
	// body, which may be anyone's words.
	Links []MessageLink
	ID    int64
	From  Party
	To    Party
	Kind  MessageKind
	// QuotesStrangers says Body quotes words from GitHub whose author isn't
	// one whose words are passed to agents.
	QuotesStrangers bool
	// FollowsTicket says a system notice is about the ticket, so it moves
	// with the role to a successor; notices about the agent stay behind.
	FollowsTicket bool
	Body          string
	CreatedAt     time.Time
	Status        MessageStatus
	DeliveryPath  DeliveryPath
	DeliveredAt   *time.Time
	ReadAt        *time.Time
}

// NewMessage is what Enqueue and Answer need.
type NewMessage struct {
	Files *MessageFiles
	Links []MessageLink
	From  Party
	To    Party
	Kind  MessageKind
	Body  string
	// QuotesStrangers is Message.QuotesStrangers.
	QuotesStrangers bool
	// FollowsTicket is Message.FollowsTicket.
	FollowsTicket bool
}

// NewAsk is an agent's question to the user.
type NewAsk struct {
	From           ident.AgentID
	Question       string
	Options        []string
	Recommendation string
	// Permission makes it a permission ask (permissions.go).
	Permission *Permission
	// Render, when set, writes the question once the ask's id is known,
	// for a question that names it.
	Render func(id int64) string
}

// Ask is a question, with whether it is still open.
type Ask struct {
	Message
	Options        []string
	Recommendation string
	// ClosedAt is when the user answered it, or its agent ended.
	ClosedAt *time.Time
	// AnswerID is the answering message, or 0: for an ask closed because
	// its agent ended, and once pruning removes the answer.
	AnswerID int64
	// Permission is set on a permission ask.
	Permission *Permission
	// ClosedNote says how a permission ask closed.
	ClosedNote string
}

// LogQuery filters Messages.Log.
type LogQuery struct {
	// Party, when set, keeps the messages it sent or received.
	Party Party
	// BeforeID, when set, pages back: only messages older than it.
	BeforeID int64
	// Limit caps the page; 0 means DefaultLogLimit.
	Limit int
}

// DefaultLogLimit is a Log page when LogQuery.Limit is 0.
const DefaultLogLimit = 100

type MessageFiles struct {
	Ticket ident.TicketID    `json:"ticket"`
	Refs   []harness.FileRef `json:"refs"`
}

// MessageLink is a link slop-bot puts with a message.
type MessageLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type messageCols struct {
	Files         *MessageFiles `bun:"files,type:json"`
	Links         []MessageLink `bun:"links,type:json"`
	ID            int64         `bun:"id,pk,autoincrement"`
	Sender        string        `bun:"sender"`
	Recipient     string        `bun:"recipient"`
	Kind          string        `bun:"kind"`
	Body          string        `bun:"body"`
	Strangers     bool          `bun:"quotes_strangers"`
	FollowsTicket bool          `bun:"follows_ticket"`
	CreatedAt     int64         `bun:"created_at"`
	Status        string        `bun:"status"`
	DeliveryPath  string        `bun:"delivery_path"`
	DeliveredAt   *int64        `bun:"delivered_at"`
	ReadAt        *int64        `bun:"read_at"`
}

func (r *messageCols) message() Message {
	return Message{
		Files: r.Files, Links: r.Links, ID: r.ID, From: Party(r.Sender), To: Party(r.Recipient), Kind: MessageKind(r.Kind), Body: r.Body,
		QuotesStrangers: r.Strangers, FollowsTicket: r.FollowsTicket, CreatedAt: ms.Decode(r.CreatedAt), Status: MessageStatus(r.Status), DeliveryPath: DeliveryPath(r.DeliveryPath),
		DeliveredAt: ms.DecodePtr(r.DeliveredAt), ReadAt: ms.DecodePtr(r.ReadAt),
	}
}

type messageRow struct {
	bun.BaseModel `bun:"table:messages"`
	messageCols
}

type askRow struct {
	bun.BaseModel `bun:"table:asks"`

	MessageID       int64   `bun:"message_id,pk"`
	Options         string  `bun:"options"`
	Recommendation  string  `bun:"recommendation"`
	ClosedAt        *int64  `bun:"closed_at"`
	AnswerMessageID *int64  `bun:"answer_message_id"`
	Permission      *string `bun:"permission"`
}

type askJoinRow struct {
	messageCols
	Options         string  `bun:"options"`
	Recommendation  string  `bun:"recommendation"`
	ClosedAt        *int64  `bun:"closed_at"`
	AnswerMessageID *int64  `bun:"answer_message_id"`
	Permission      *string `bun:"permission"`
	ClosedNote      string  `bun:"closed_note"`
}

// askSelect is an ask's message joined to its extras, open ones only:
// every list of asks starts from it.
func askSelect(q sqlitex.Q) *bun.SelectQuery {
	return anyAskSelect(q).Where("a.closed_at IS NULL")
}

// anyAskSelect is askSelect's join, closed asks too.
func anyAskSelect(q sqlitex.Q) *bun.SelectQuery {
	return q.NewSelect().TableExpr("messages AS m").Join("JOIN asks AS a ON a.message_id = m.id").
		ColumnExpr("m.*").ColumnExpr("a.options, a.recommendation, a.closed_at, a.answer_message_id, a.permission, a.closed_note")
}

// scanAsks runs an askSelect and converts what it finds.
func scanAsks(ctx context.Context, q *bun.SelectQuery) ([]*Ask, error) {
	var rows []askJoinRow
	if err := q.Order("m.id").Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make([]*Ask, len(rows))
	for i := range rows {
		var err error
		if out[i], err = rows[i].ask(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *askJoinRow) ask() (*Ask, error) {
	a := &Ask{Message: r.message(), Recommendation: r.Recommendation, ClosedAt: ms.DecodePtr(r.ClosedAt)}
	if r.AnswerMessageID != nil {
		a.AnswerID = *r.AnswerMessageID
	}
	if err := json.Unmarshal([]byte(r.Options), &a.Options); err != nil {
		return nil, fmt.Errorf("state: options of ask %d: %w", r.ID, err)
	}
	a.ClosedNote = r.ClosedNote
	if r.Permission != nil {
		a.Permission = &Permission{}
		if err := json.Unmarshal([]byte(*r.Permission), a.Permission); err != nil {
			return nil, fmt.Errorf("state: permission of ask %d: %w", r.ID, err)
		}
	}
	return a, nil
}

// Messages is the inbox: tells, asks and their answers, nudges and system
// notices, to agents and to the user.
type Messages struct {
	db    *sqlitex.DB
	clock clock.Clock
}

// Enqueue queues a message for delivery. Asks and answers go through Ask
// and Answer, which keep their bookkeeping in step.
func (m *Messages) Enqueue(ctx context.Context, n *NewMessage) (*Message, error) {
	if n.Kind == KindAsk || n.Kind == KindAnswer {
		return nil, fmt.Errorf("state: an %s goes through Messages.Ask or Messages.Answer", n.Kind)
	}
	var msg *Message
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var err error
		msg, err = m.insert(ctx, tx, n)
		return err
	})
	return msg, err
}

// answeredSince is whether message m's sender was sent anything after it but
// a message of the kind given.
const answeredSince = `EXISTS (SELECT 1 FROM messages AS since
	WHERE since.recipient = m.sender AND since.id > m.id AND since.kind <> ?)`

// EnqueueOnce is Enqueue for a notice about its sender that may repeat: it
// queues nothing, and reports false, while the same notice still stands
// unread. Anything but a nudge sent to the agent since makes it a new one:
// the agent was given something to act on, so its trouble is new even if
// the text isn't. A turn it started itself doesn't count, since a stalled
// agent woken by its own background task only stalls again. A notice from
// UserParty (slop-bot's own, about no agent) stands until it is read.
func (m *Messages) EnqueueOnce(ctx context.Context, n *NewMessage) (queued bool, err error) {
	if n.Kind != KindSystem {
		return false, fmt.Errorf("state: only a system notice is queued once, not a %s", n.Kind)
	}
	err = m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		// Checked and queued in one write, so concurrent repeats can't both
		// find nothing standing.
		standing, err := tx.NewSelect().TableExpr("messages AS m").
			Where("m.recipient = ? AND m.status <> ?", string(n.To), string(StatusRead)).
			Where("m.sender = ? AND m.kind = ? AND m.body = ?", string(n.From), string(n.Kind), n.Body).
			Where("(m.sender = ? OR NOT "+answeredSince+")", string(UserParty), string(KindNudge)).
			Exists(ctx)
		if err != nil {
			return fmt.Errorf("state: looking for a standing notice from %s: %w", n.From, err)
		}
		if standing {
			return nil
		}
		_, err = m.insert(ctx, tx, n)
		queued = err == nil
		return err
	})
	return queued && err == nil, err
}

// EnqueueOnceQueued is EnqueueOnce for a workflow notice to an agent: a
// repeat is a duplicate only while the same notice is still queued for n.To
// or any of also's recipients. A delivered notice has been given to the
// agent and is history, so the same words again are news. also covers a
// hand-over's successor, where a notice addressed to the old agent now waits
// queued.
func (m *Messages) EnqueueOnceQueued(ctx context.Context, n *NewMessage, also ...Party) (queued bool, err error) {
	if n.Kind != KindSystem {
		return false, fmt.Errorf("state: only a system notice is queued once, not a %s", n.Kind)
	}
	recipients := []string{string(n.To)}
	for _, p := range also {
		if p != n.To {
			recipients = append(recipients, string(p))
		}
	}
	err = m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		standing, err := tx.NewSelect().TableExpr("messages AS m").
			Where("m.recipient IN (?) AND m.status = ?", bun.List(recipients), string(StatusQueued)).
			Where("m.sender = ? AND m.kind = ? AND m.body = ?", string(n.From), string(n.Kind), n.Body).
			Exists(ctx)
		if err != nil {
			return fmt.Errorf("state: looking for a queued notice from %s: %w", n.From, err)
		}
		if standing {
			return nil
		}
		_, err = m.insert(ctx, tx, n)
		queued = err == nil
		return err
	})
	return queued && err == nil, err
}

// EnqueueLeadSweep queues a lead's periodic sweep notice. While an earlier
// sweep notice is still queued for that lead, it replaces its body in place
// instead of queueing another, so the lead keeps one sweep at its original
// place in the queue relative to other messages. Only system notices are
// replaced; a user tell that happens to start with the same words is kept.
func (m *Messages) EnqueueLeadSweep(ctx context.Context, n *NewMessage) (*Message, error) {
	if n.Kind != KindSystem || n.From != UserParty || !strings.HasPrefix(n.Body, LeadSweepPrefix) {
		return nil, fmt.Errorf("state: not a lead sweep notice")
	}
	var msg *Message
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		existing := new(messageRow)
		err := tx.NewSelect().Model(existing).
			Where("recipient = ?", string(n.To)).
			Where("sender = ?", string(n.From)).
			Where("kind = ?", string(n.Kind)).
			Where("status = ?", string(StatusQueued)).
			Where("substr(body, 1, ?) = ?", len(LeadSweepPrefix), LeadSweepPrefix).
			Order("id").Limit(1).Scan(ctx)
		switch {
		case err == nil:
			if _, err := tx.NewUpdate().Table("messages").Set("body = ?", n.Body).
				Set("follows_ticket = ?", n.FollowsTicket).
				Where("id = ?", existing.ID).Where("status = ?", string(StatusQueued)).Exec(ctx); err != nil {
				return fmt.Errorf("state: updating queued lead sweep: %w", err)
			}
			existing.Body = n.Body
			existing.FollowsTicket = n.FollowsTicket
			m := existing.message()
			msg = &m
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("state: looking for a queued lead sweep: %w", err)
		}
		msg, err = m.insert(ctx, tx, n)
		return err
	})
	return msg, err
}

// CompactLeadSweeps reduces the queued lead sweep notices piled up for each
// lead before sweep coalescing existed to at most one: the earliest row keeps
// its queue position relative to real messages, takes the latest sweep's
// text, and becomes a system notice so EnqueueLeadSweep coalesces into it
// from now on. It never touches delivered or read rows or non-sweep messages.
// It is idempotent: a second call finds nothing to change.
func (m *Messages) CompactLeadSweeps(ctx context.Context) ([]LeadSweepCompaction, error) {
	var out []LeadSweepCompaction
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		byLead, leads, err := queuedLeadSweeps(ctx, tx)
		if err != nil {
			return err
		}
		for _, lead := range leads {
			c, changed, err := compactLeadSweepRows(ctx, tx, lead, byLead[lead])
			if err != nil {
				return err
			}
			if changed {
				out = append(out, c)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func queuedLeadSweeps(ctx context.Context, tx *sqlitex.Tx) (map[Party][]*messageRow, []Party, error) {
	var rows []messageRow
	err := tx.NewSelect().Model(&rows).
		Where("sender = ?", string(UserParty)).
		Where("status = ?", string(StatusQueued)).
		Where("kind IN (?)", bun.List([]string{string(KindTell), string(KindSystem)})).
		Where("substr(body, 1, ?) = ?", len(LeadSweepPrefix), LeadSweepPrefix).
		Order("id").Scan(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("state: listing queued lead sweeps: %w", err)
	}
	byLead := map[Party][]*messageRow{}
	var leads []Party
	for i := range rows {
		msg := rows[i].message()
		if !IsLeadSweep(&msg) && !isLegacyLeadSweep(&msg) {
			continue
		}
		lead := Party(rows[i].Recipient)
		if _, ok := byLead[lead]; !ok {
			leads = append(leads, lead)
		}
		byLead[lead] = append(byLead[lead], &rows[i])
	}
	return byLead, leads, nil
}

func compactLeadSweepRows(ctx context.Context, tx *sqlitex.Tx, lead Party, sweeps []*messageRow) (LeadSweepCompaction, bool, error) {
	keep, latest := sweeps[0], sweeps[len(sweeps)-1]
	removed := len(sweeps) - 1
	if removed > 0 {
		ids := make([]int64, 0, removed)
		for _, r := range sweeps[1:] {
			ids = append(ids, r.ID)
		}
		if _, err := tx.NewDelete().Table("messages").
			Where("id IN (?)", bun.List(ids)).
			Where("recipient = ?", string(lead)).
			Where("sender = ?", string(UserParty)).
			Where("status = ?", string(StatusQueued)).Exec(ctx); err != nil {
			return LeadSweepCompaction{}, false, fmt.Errorf("state: removing piled lead sweeps for %s: %w", lead, err)
		}
	}
	updated := keep.Kind != string(KindSystem) || keep.Body != latest.Body
	if updated {
		if _, err := tx.NewUpdate().Table("messages").
			Set("kind = ?", string(KindSystem)).Set("body = ?", latest.Body).Set("follows_ticket = ?", true).
			Where("id = ?", keep.ID).
			Where("recipient = ?", string(lead)).
			Where("sender = ?", string(UserParty)).
			Where("status = ?", string(StatusQueued)).Exec(ctx); err != nil {
			return LeadSweepCompaction{}, false, fmt.Errorf("state: compacting lead sweep for %s: %w", lead, err)
		}
	}
	return LeadSweepCompaction{Lead: lead, KeptID: keep.ID, Removed: removed, Updated: updated}, removed > 0 || updated, nil
}

// Ask queues an agent's question to the user, open until answered. An
// agent that has ended can't ask (ErrEnded): ending closes an agent's asks,
// so one written after it would stay open for ever.
func (m *Messages) Ask(ctx context.Context, n *NewAsk) (*Ask, error) {
	// Never nil, so no options reads back the same as it was written: [].
	options := append([]string{}, n.Options...)
	opts, err := json.Marshal(options)
	if err != nil {
		return nil, fmt.Errorf("state: encoding ask options: %w", err)
	}
	perm, err := encodePermission(n.Permission)
	if err != nil {
		return nil, err
	}
	var ask *Ask
	err = m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := requireLive(ctx, tx, n.From); err != nil {
			return err
		}
		msg, err := m.insert(ctx, tx, &NewMessage{From: AgentParty(n.From), To: UserParty, Kind: KindAsk, Body: n.Question})
		if err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(&askRow{MessageID: msg.ID, Options: string(opts), Recommendation: n.Recommendation, Permission: perm}).Exec(ctx); err != nil {
			return fmt.Errorf("state: recording ask: %w", err)
		}
		if n.Render != nil {
			msg.Body = n.Render(msg.ID)
			if _, err := tx.NewUpdate().Table("messages").Set("body = ?", msg.Body).Where("id = ?", msg.ID).Exec(ctx); err != nil {
				return fmt.Errorf("state: writing ask %d: %w", msg.ID, err)
			}
		}
		ask = &Ask{Message: *msg, Options: options, Recommendation: n.Recommendation, Permission: n.Permission}
		return nil
	})
	return ask, err
}

// Answer queues the user's reply to n.To, an agent, and closes every
// question it has open as answered by it, in one transaction: not its
// permission asks, which only an allow or a deny closes. It returns how many asks
// it answered. Asks go to the user, so only the user answers them. Whether
// a message is an answer (the user telling an agent that is waiting on them)
// is the caller's call; this keeps the record straight.
func (m *Messages) Answer(ctx context.Context, n *NewMessage) (*Message, int64, error) {
	if n.From != UserParty || n.To == UserParty {
		return nil, 0, errors.New("state: an answer goes from the user to an agent")
	}
	var (
		msg      *Message
		answered int64
	)
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var err error
		msg, err = m.insert(ctx, tx, &NewMessage{From: n.From, To: n.To, Kind: KindAnswer, Body: n.Body})
		if err != nil {
			return err
		}
		answered, err = closeAsksOf(ctx, tx, n.To, ms.Encode(msg.CreatedAt), &msg.ID, questions)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return msg, answered, nil
}

// Pending returns the messages queued for to and not yet delivered, oldest
// first: what the delivery policy pushes next.
func (m *Messages) Pending(ctx context.Context, to Party) ([]Message, error) {
	return m.list(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("recipient = ?", string(to)).Where("status = ?", string(StatusQueued)).Order("id")
	})
}

// AgentInbox returns what an agent's `slop-bot inbox` shows, oldest first:
// what is still queued for it, and what a pointer sent it to read. The rest
// of what was delivered was put in front of its model already; shown again,
// it would repeat old instructions.
func (m *Messages) AgentInbox(ctx context.Context, agent ident.AgentID) ([]Message, error) {
	return m.list(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("recipient = ?", string(AgentParty(agent))).
			WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
				// A CLI poll cannot consume a queued native input before its driver does.
				return q.Where("status = ? AND files IS NULL", string(StatusQueued)).
					WhereOr("status = ? AND delivery_path = ?", string(StatusDelivered), string(DeliveryPointer))
			}).Order("id")
	})
}

// Requeue puts delivered messages back in the queue, for a driver that had
// taken them but let go of them undelivered (a TUI conversation closed at
// shutdown with messages waiting for a hook): the next delivery sends them.
// Read ones are left as they are.
func (m *Messages) Requeue(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	err := m.exec(ctx, func(tx *sqlitex.Tx) *bun.UpdateQuery {
		return tx.NewUpdate().Table("messages").
			Set("status = ?", string(StatusQueued)).Set("delivery_path = ''").Set("delivered_at = NULL").
			Where("id IN (?)", bun.List(ids)).Where("status = ?", string(StatusDelivered))
	})
	if err != nil {
		return fmt.Errorf("state: queueing messages again: %w", err)
	}
	return nil
}

// MarkPointed records that the agent was pointed at its inbox for these
// messages, delivered or not yet: AgentInbox shows them until it reads them.
// Read ones are left as they are.
func (m *Messages) MarkPointed(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	err := m.exec(ctx, func(tx *sqlitex.Tx) *bun.UpdateQuery {
		return tx.NewUpdate().Table("messages").Set("delivery_path = ?", string(DeliveryPointer)).
			Where("id IN (?)", bun.List(ids)).Where("status <> ?", string(StatusRead))
	})
	if err != nil {
		return fmt.Errorf("state: marking messages pointed at: %w", err)
	}
	return nil
}

// Unread returns to's messages not yet read, delivered or not, oldest first:
// what `slop-bot inbox` shows.
func (m *Messages) Unread(ctx context.Context, to Party) ([]Message, error) {
	return m.list(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("recipient = ?", string(to)).Where("status <> ?", string(StatusRead)).Order("id")
	})
}

type Notice struct {
	Message
	Ticket ident.TicketID
	// Answered is whether its sender has been given something to act on
	// since, a nudge aside: when EnqueueOnce takes the same words for news.
	Answered bool
}

// UnreadNotices includes the original worker's ticket even after a handover.
// Keep messages from senders whose agent records have since been pruned.
func (m *Messages) UnreadNotices(ctx context.Context) ([]Notice, error) {
	type row struct {
		messageCols
		Ticket   string
		Answered bool
	}
	var rows []row
	err := m.db.Reader().NewSelect().TableExpr("messages AS m").
		ColumnExpr("m.*, coalesce(a.ticket_id, '') AS ticket").
		ColumnExpr("("+answeredSince+") AS answered", string(KindNudge)).
		Join("LEFT JOIN agents AS a ON a.id = m.sender").
		Where("m.recipient = ? AND m.status <> ? AND m.kind <> ?", string(UserParty), string(StatusRead), string(KindAsk)).
		Order("m.id").Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	return sqlitex.MapRows(rows, func(r *row) Notice {
		return Notice{Message: r.message(), Ticket: ident.TicketID(r.Ticket), Answered: r.Answered}
	}), nil
}

// MarkDelivered records that a queued message reached its recipient by
// path. A message already delivered or read is ErrConflict, so two
// delivery paths can't both claim it. One a pointer was typed for keeps
// DeliveryPointer, which is how it really went (the pointer is typed during
// the send that path names).
func (m *Messages) MarkDelivered(ctx context.Context, id int64, path DeliveryPath) error {
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("messages").
			Set("status = ?", string(StatusDelivered)).
			Set("delivery_path = CASE WHEN delivery_path = ? THEN delivery_path ELSE ? END", string(DeliveryPointer), string(path)).
			Set("delivered_at = ?", ms.Encode(m.clock.Now())).
			Where("id = ?", id).Where("status = ?", string(StatusQueued)).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: marking message %d delivered: %w", id, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
		exists, err := tx.NewSelect().Table("messages").Where("id = ?", id).Exists(ctx)
		if err != nil {
			return fmt.Errorf("state: reading message %d: %w", id, err)
		}
		if !exists {
			return fmt.Errorf("%w: message %d", ErrNotFound, id)
		}
		return fmt.Errorf("%w: message %d was already delivered", ErrConflict, id)
	})
}

// ReadClosedAsks marks the user's asks that have closed read: there is
// nothing left to answer.
func (m *Messages) ReadClosedAsks(ctx context.Context) error {
	var ids []int64
	err := m.db.Reader().NewSelect().TableExpr("messages AS m").Join("JOIN asks AS a ON a.message_id = m.id").
		ColumnExpr("m.id").Where("m.recipient = ? AND m.status <> ?", string(UserParty), string(StatusRead)).
		Where("a.closed_at IS NOT NULL").Scan(ctx, &ids)
	if err != nil {
		return fmt.Errorf("state: listing closed asks not read: %w", err)
	}
	_, err = m.MarkRead(ctx, UserParty, ids)
	return err
}

// MarkRead marks to's messages ids read and returns how many changed. Ids
// that aren't to's, or are already read, are skipped, so one recipient
// can't mark another's inbox. A message read before any push counts as
// delivered through the inbox.
func (m *Messages) MarkRead(ctx context.Context, to Party, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	at := ms.Encode(m.clock.Now())
	var n int64
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("messages").
			Set("status = ?", string(StatusRead)).Set("read_at = ?", at).
			Set("delivered_at = coalesce(delivered_at, ?)", at).
			Set("delivery_path = CASE WHEN delivery_path = '' THEN ? ELSE delivery_path END", string(DeliveryInbox)).
			Where("recipient = ?", string(to)).Where("id IN (?)", bun.List(ids)).Where("status <> ?", string(StatusRead)).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: marking messages of %s read: %w", to, err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// Log returns a page of the message history, oldest first within the page:
// the newest q.Limit messages before q.BeforeID.
func (m *Messages) Log(ctx context.Context, q *LogQuery) ([]Message, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLogLimit
	}
	msgs, err := m.list(ctx, func(sq *bun.SelectQuery) *bun.SelectQuery {
		if q.Party != "" {
			sq = sq.Where("sender = ? OR recipient = ?", string(q.Party), string(q.Party))
		}
		if q.BeforeID > 0 {
			sq = sq.Where("id < ?", q.BeforeID)
		}
		return sq.OrderExpr("id DESC").Limit(int64(limit))
	})
	slices.Reverse(msgs)
	return msgs, err
}

// countBetween counts the messages either of a and b sent the other since
// since: the loop guard's back-and-forth cap. System messages, slop-bot's
// own notices about a party, aren't the party talking, so they don't count.
func countBetween(ctx context.Context, q sqlitex.Q, a, b Party, since time.Time) (int64, error) {
	n, err := q.NewSelect().Table("messages").
		Where("((sender = ? AND recipient = ?) OR (sender = ? AND recipient = ?))", string(a), string(b), string(b), string(a)).
		Where("kind <> ?", string(KindSystem)).Where("created_at >= ?", ms.Encode(since)).Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("state: counting messages between %s and %s: %w", a, b, err)
	}
	return n, nil
}

// countSentBy counts the messages from sent since since: the loop guard's
// per-agent send rate. System messages don't count, as in countBetween.
func countSentBy(ctx context.Context, q sqlitex.Q, from Party, since time.Time) (int64, error) {
	n, err := q.NewSelect().Table("messages").
		Where("sender = ?", string(from)).Where("kind <> ?", string(KindSystem)).
		Where("created_at >= ?", ms.Encode(since)).Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("state: counting messages from %s: %w", from, err)
	}
	return n, nil
}

// Guard is the loop guard's limits on one message: at most PairLimit
// between its sender and recipient since PairSince (no pair limit when 0),
// and at most SentLimit from its sender since SentSince.
type Guard struct {
	PairSince time.Time
	PairLimit int64
	SentSince time.Time
	SentLimit int64
}

// ErrOverLimit is a message the loop guard refused.
var ErrOverLimit = errors.New("state: over the loop guard's limits")

// OverLimitError is a refused message's counts, as the guard saw them.
type OverLimitError struct {
	Pair, Sent int64
}

func (e *OverLimitError) Error() string {
	return fmt.Sprintf("%v: %d between the pair, %d sent", ErrOverLimit, e.Pair, e.Sent)
}

func (e *OverLimitError) Unwrap() error { return ErrOverLimit }

// EnqueueGuarded is Enqueue under g: it counts and queues in one write
// transaction, so concurrent sends at the limit can't each see room. Past
// a limit it queues nothing and returns an *OverLimitError.
func (m *Messages) EnqueueGuarded(ctx context.Context, n *NewMessage, g *Guard) (*Message, error) {
	if n.Kind == KindAsk || n.Kind == KindAnswer {
		return nil, fmt.Errorf("state: an %s goes through Messages.Ask or Messages.Answer", n.Kind)
	}
	var msg *Message
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var pair int64
		if g.PairLimit > 0 {
			var err error
			if pair, err = countBetween(ctx, tx, n.From, n.To, g.PairSince); err != nil {
				return err
			}
		}
		sent, err := countSentBy(ctx, tx, n.From, g.SentSince)
		if err != nil {
			return err
		}
		if (g.PairLimit > 0 && pair >= g.PairLimit) || sent >= g.SentLimit {
			return &OverLimitError{Pair: pair, Sent: sent}
		}
		msg, err = m.insert(ctx, tx, n)
		return err
	})
	return msg, err
}

// OpenAsks returns the unanswered asks, oldest first: `slop-bot asks`.
func (m *Messages) OpenAsks(ctx context.Context) ([]*Ask, error) {
	return m.asks(ctx, "")
}

// OpenAsksFrom returns agent's unanswered asks, oldest first.
func (m *Messages) OpenAsksFrom(ctx context.Context, agent ident.AgentID) ([]*Ask, error) {
	return m.asks(ctx, AgentParty(agent))
}

func (m *Messages) asks(ctx context.Context, from Party) ([]*Ask, error) {
	q := askSelect(m.db.Reader())
	if from != "" {
		q = q.Where("m.sender = ?", string(from))
	}
	out, err := scanAsks(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("state: listing open asks: %w", err)
	}
	return out, nil
}

// ClosedByEnd returns agent's questions its end closed unanswered, oldest
// first: what a moved agent left open, for its successor to ask again.
// Permission asks aren't among them: the tool call they held up went with
// the agent's turn.
func (m *Messages) ClosedByEnd(ctx context.Context, agent ident.AgentID) ([]*Ask, error) {
	q := anyAskSelect(m.db.Reader()).Where("m.sender = ?", string(AgentParty(agent))).
		Where("a.permission IS NULL").Where("a.answer_message_id IS NULL").
		Where("a.closed_at = (SELECT ended_at FROM agents WHERE id = ?)", string(agent))
	out, err := scanAsks(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("state: listing the asks agent %s's end closed: %w", agent, err)
	}
	return out, nil
}

// AnsweredBy returns the questions the message answer answered, oldest
// first.
func (m *Messages) AnsweredBy(ctx context.Context, answer int64) ([]*Ask, error) {
	out, err := scanAsks(ctx, anyAskSelect(m.db.Reader()).Where("a.answer_message_id = ?", answer))
	if err != nil {
		return nil, fmt.Errorf("state: listing the asks message %d answered: %w", answer, err)
	}
	return out, nil
}

// Readdress hands what was waiting for from to to: queued tells, answers,
// and system notices marked FollowsTicket (about the ticket, such as a
// merge or approval notice). Nudges and system notices about the agent stay
// with the ended agent: they describe what it did, not the ticket. Only
// queued messages move; a delivered or read one stays where it was.
// Attachments only move with the ticket they belong to. Asks are not here:
// an ask is addressed to the user and sent by the agent, so it never waits
// in the agent's inbox; takeOver asks its unanswered questions again from
// the successor instead. It returns how many moved.
func (m *Messages) Readdress(ctx context.Context, from, to ident.AgentID) (int64, error) {
	var n int64
	err := m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("messages").Set("recipient = ?", string(AgentParty(to))).
			Where("recipient = ?", string(AgentParty(from))).Where("status = ?", string(StatusQueued)).
			Where("files IS NULL OR json_extract(files, '$.ticket') = (SELECT ticket_id FROM agents WHERE id=?)", string(to)).
			WhereGroup(" AND ", func(q *bun.UpdateQuery) *bun.UpdateQuery {
				return q.Where("kind IN (?)", bun.List([]string{string(KindTell), string(KindAnswer)})).
					WhereOr("kind = ? AND follows_ticket = ?", string(KindSystem), true)
			}).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: handing agent %s's messages to %s: %w", from, to, err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// exec runs one update in a write transaction of its own.
func (m *Messages) exec(ctx context.Context, update func(tx *sqlitex.Tx) *bun.UpdateQuery) error {
	return m.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := update(tx).Exec(ctx)
		return err
	})
}

func (m *Messages) insert(ctx context.Context, tx *sqlitex.Tx, n *NewMessage) (*Message, error) {
	row := &messageRow{messageCols: messageCols{
		Files: n.Files, Links: n.Links, Sender: string(n.From), Recipient: string(n.To), Kind: string(n.Kind), Body: n.Body,
		Strangers: n.QuotesStrangers, FollowsTicket: n.FollowsTicket, CreatedAt: ms.Encode(m.clock.Now()), Status: string(StatusQueued),
	}}
	if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
		return nil, fmt.Errorf("state: queueing %s from %s to %s: %w", n.Kind, n.From, n.To, err)
	}
	msg := row.message()
	return &msg, nil
}

func (m *Messages) list(ctx context.Context, where func(*bun.SelectQuery) *bun.SelectQuery) ([]Message, error) {
	var rows []messageRow
	if err := m.db.Reader().NewSelect().Model(&rows).Apply(where).Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: listing messages: %w", err)
	}
	return sqlitex.MapRows(rows, func(r *messageRow) Message { return r.message() }), nil
}

// Which of an agent's asks closeAsksOf closes.
type askScope int

const (
	questions askScope = iota + 1
	allAsks
)

// closeAsksOf closes every open ask from in scope, at at, answered by
// answerID or, when nil, by nobody: its agent ended, so nobody is left to
// read an answer.
func closeAsksOf(ctx context.Context, q sqlitex.Q, from Party, at int64, answerID *int64, scope askScope) (int64, error) {
	upd := q.NewUpdate().Table("asks").
		Set("closed_at = ?", at).Set("answer_message_id = ?", answerID).
		Where("closed_at IS NULL").
		Where("message_id IN (SELECT id FROM messages WHERE sender = ? AND kind = ?)", string(from), string(KindAsk))
	if scope == questions {
		upd = upd.Where("permission IS NULL")
	}
	res, err := upd.Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("state: closing asks of %s: %w", from, err)
	}
	return res.RowsAffected()
}
