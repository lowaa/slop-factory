package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// ticketTable is a table a purge clears by its ticket_id, and by its
// agent_id if it has one.
type ticketTable struct {
	name string
	// kind is what the retention preview calls its rows.
	kind  string
	agent bool
}

// ticketTables are the tables whose rows are a ticket's and nothing else's.
// A table with a ticket_id or agent_id that needs more than a delete, such
// as events, is in PurgeTickets by itself. issue_shares is the one whose row
// may outlive the purge (purgeShares).
var ticketTables = []ticketTable{
	{name: "queue", kind: "queued"},
	{name: "merge_grants", kind: "merge_grants"},
	{name: "reviews", kind: "reviews"},
	{name: "dropped_reviews", kind: "dropped_reviews"},
	{name: "review_bases", kind: "review_bases", agent: true},
	{name: "ticket_branches", kind: "branches"},
	{name: "ticket_branch_names", kind: "branch_names"},
	{name: "start_timeouts", kind: "start_timeouts"},
	{name: "workflow_tickets", kind: "old_workflow"},
	{name: "workflow_sessions", kind: "workflow_sessions", agent: true},
	{name: "workflow_journal", kind: RecordPendingWorkflow},
}

// RecordPendingWorkflow is the kind of a workflow change still owed.
const RecordPendingWorkflow = "pending workflow change"

// TicketRecord counts one kind of a ticket's rows.
type TicketRecord struct {
	TicketID ident.TicketID
	Kind     string
	N        int64
}

// Aggregate before leaving SQLite: the preview needs no row's contents.
const otherRecords = `
SELECT ticket_id, 'agents' AS kind, count(*) AS n FROM agents GROUP BY ticket_id
UNION ALL SELECT a.ticket_id, 'history', count(*) FROM agent_state_changes h JOIN agents a ON a.id=h.agent_id GROUP BY a.ticket_id
UNION ALL SELECT ticket_id, 'decisions', count(*) FROM decision_receipts WHERE ticket_id<>'' GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'pending decision', count(*) FROM decision_receipts WHERE outcome='pending' AND ticket_id<>'' GROUP BY ticket_id
UNION ALL SELECT ticket_id, 'live', 1 FROM agents WHERE ended_at IS NULL
UNION ALL SELECT a.ticket_id, 'pending move', 1 FROM agents a WHERE ` + PendingMove + `
UNION ALL SELECT ticket_id, 'handed over', count(*) FROM agents WHERE state='released' AND given_up=0 GROUP BY ticket_id
UNION ALL SELECT a.ticket_id, 'worktrees', count(*) FROM agent_worktrees w JOIN agents a ON a.id=w.agent_id GROUP BY a.ticket_id
UNION ALL SELECT json_extract(position,'$.Ticket'), 'trigger', count(*) FROM cursors
 WHERE system LIKE 'trigger/%' AND json_valid(position) AND json_extract(position,'$.Ticket')<>'' GROUP BY 1
UNION ALL SELECT recorded_by, 'debt', count(*) FROM debt WHERE recorded_by<>'' GROUP BY recorded_by
UNION ALL SELECT paydown_ticket, 'debt', count(*) FROM debt WHERE paydown_ticket<>'' GROUP BY paydown_ticket
UNION ALL SELECT closed_by_ticket, 'debt', count(*) FROM debt WHERE closed_by_ticket<>'' GROUP BY closed_by_ticket
UNION ALL SELECT ticket_id, 'issue_shares', count(*) FROM issue_shares WHERE ticket_id NOT IN retired_tickets GROUP BY ticket_id`

// TicketRecords counts what state.db holds of each ticket, apart from its
// messages, events and transcripts, which can be shared between tickets.
func TicketRecords(ctx context.Context, q sqlitex.Q) ([]TicketRecord, error) {
	var query strings.Builder
	query.WriteString(otherRecords)
	for _, t := range ticketTables {
		fmt.Fprintf(&query, "\nUNION ALL SELECT ticket_id, '%s', count(*) FROM %s GROUP BY ticket_id", t.kind, t.name)
	}
	var rows []TicketRecord
	if err := q.NewRaw(query.String()).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("state: counting tickets' records: %w", err)
	}
	return rows, nil
}

// AgentLink is a ticket with a row that names another ticket's agent, as a
// task has that its epic's lead worked.
type AgentLink struct {
	Ticket, AgentTicket ident.TicketID
}

// AgentLinks lists them for the tables a purge clears by agent too: purging
// AgentTicket takes the row from Ticket.
func AgentLinks(ctx context.Context, q sqlitex.Q) ([]AgentLink, error) {
	var queries []string
	for _, t := range ticketTables {
		if t.agent {
			queries = append(queries, "SELECT t.ticket_id AS ticket, a.ticket_id AS agent_ticket FROM "+t.name+
				" t JOIN agents a ON a.id=t.agent_id WHERE a.ticket_id<>t.ticket_id")
		}
	}
	var links []AgentLink
	if err := q.NewRaw(strings.Join(queries, " UNION ")).Scan(ctx, &links); err != nil {
		return nil, fmt.Errorf("state: listing tickets that name another's agent: %w", err)
	}
	return links, nil
}

// TicketPurge is what PurgeTickets deletes.
type TicketPurge struct {
	Tickets []ident.TicketID
	// EventsThrough and EventsAt bound the events of no ticket or agent that
	// go too: those up to this seq and this time. Zero takes none.
	EventsThrough, EventsAt int64
	// NoShareSync says that no pass will come to close off the tickets'
	// shared issues (sharing.Service.Sync), so their rows go now.
	NoShareSync bool
}

// TranscriptFile is a transcript copy whose record a purge deleted.
type TranscriptFile struct {
	Path    string
	AgentID ident.AgentID
}

// PurgeTickets deletes everything state.db holds of p's tickets and of their
// agents, and retires their ids so that a late write can't bring any of it
// back. What cascades from agents and messages goes with those. It returns
// the transcript copies left for the caller to delete. q is one transaction
// on a connection of its own: it leaves temporary tables behind.
//
// The caller has checked that nothing holds the tickets (TicketRecords).
func PurgeTickets(ctx context.Context, q sqlitex.Q, p *TicketPurge) ([]TranscriptFile, error) {
	tickets := p.Tickets
	if tickets == nil {
		tickets = []ident.TicketID{}
	}
	list, err := json.Marshal(tickets)
	if err != nil {
		return nil, fmt.Errorf("state: purging tickets: %w", err)
	}
	files, err := purge(ctx, q, p, string(list))
	if err != nil {
		return nil, fmt.Errorf("state: purging tickets: %w", err)
	}
	return files, nil
}

func purge(ctx context.Context, q sqlitex.Q, p *TicketPurge, tickets string) ([]TranscriptFile, error) {
	if err := execRaw(ctx, q, "CREATE TEMP TABLE purged AS SELECT value AS id FROM json_each(?)", tickets); err != nil {
		return nil, err
	}
	if err := execAll(ctx, q, purgeSelects); err != nil {
		return nil, err
	}
	if err := execRaw(ctx, q, `CREATE TEMP TABLE purged_events AS SELECT seq FROM events
 WHERE ticket_id IN purged OR agent_id IN purged_agents OR (ticket_id='' AND agent_id='' AND seq<=? AND at<=?)`,
		p.EventsThrough, p.EventsAt); err != nil {
		return nil, err
	}
	var files []TranscriptFile
	if err := q.NewRaw("SELECT path, agent_id FROM transcripts WHERE agent_id IN purged_agents").Scan(ctx, &files); err != nil {
		return nil, err
	}
	if err := execAll(ctx, q, purgeRetires); err != nil {
		return nil, err
	}
	if err := purgeShares(ctx, q, p.NoShareSync); err != nil {
		return nil, err
	}
	return files, execAll(ctx, q, purgeDeletes())
}

var purgeSelects = []string{
	"CREATE TEMP TABLE purged_agents AS SELECT id FROM agents WHERE ticket_id IN purged",
	"CREATE TEMP TABLE purged_messages AS SELECT id FROM messages WHERE recipient IN purged_agents OR sender IN purged_agents",
	"CREATE TEMP TABLE purged_decisions AS SELECT request_id FROM decision_receipts WHERE ticket_id IN purged OR agent_id IN purged_agents",
}

var purgeRetires = []string{
	"INSERT OR IGNORE INTO retired_tickets SELECT id FROM purged",
	"INSERT INTO retired_agents SELECT id FROM purged_agents",
	"INSERT INTO retired_requests SELECT request_id FROM purged_decisions",
	"INSERT INTO retired_requests SELECT request_id FROM message_receipts WHERE message_id IN purged_messages",
	`INSERT INTO events_pruned(id,through_seq)
 SELECT 1,max(seq) FROM purged_events HAVING count(*)>0
 ON CONFLICT(id) DO UPDATE SET through_seq=max(through_seq,excluded.through_seq)`,
}

func purgeDeletes() []string {
	out := []string{
		"DELETE FROM events WHERE seq IN purged_events",
		"DELETE FROM messages WHERE id IN purged_messages",
		"DELETE FROM decision_receipts WHERE request_id IN purged_decisions",
		"DELETE FROM transcripts WHERE agent_id IN purged_agents",
	}
	for _, t := range ticketTables {
		where := "ticket_id IN purged"
		if t.agent {
			where += " OR agent_id IN purged_agents"
		}
		out = append(out, "DELETE FROM "+t.name+" WHERE "+where)
	}
	return append(out, "DELETE FROM agents WHERE id IN purged_agents")
}

// blankShares takes the text out of the purged tickets' shares, and leaves
// what closing off their issues needs.
const blankShares = `UPDATE issue_shares SET title='', body='', withheld='', problem='', told_assignees=''
 WHERE ticket_id IN retired_tickets`

// purgeShares deletes the purged tickets' shares, but for those whose issue
// is, or may be, on GitHub: a comment there says that it is kept up to date.
// Such a share keeps no text, and the sharing pass that corrects the comment
// deletes it.
func purgeShares(ctx context.Context, q sqlitex.Q, noSync bool) error {
	if err := execRaw(ctx, q, "DELETE FROM issue_shares WHERE ticket_id IN purged AND (? OR (issue=0 AND tried=0))", noSync); err != nil {
		return err
	}
	return execRaw(ctx, q, blankShares+" AND ticket_id IN purged")
}

func execRaw(ctx context.Context, q sqlitex.Q, query string, args ...any) error {
	_, err := q.NewRaw(query, args...).Exec(ctx)
	return err
}

func execAll(ctx context.Context, q sqlitex.Q, queries []string) error {
	for _, query := range queries {
		if err := execRaw(ctx, q, query); err != nil {
			return err
		}
	}
	return nil
}
