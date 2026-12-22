package codex

import (
	"cmp"
	"encoding/json"
	"errors"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex/protocol"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var _ rpcdriver.Snapshotter = (*codec)(nil)

// snapshot is the codec's state carried to the next daemon: everything it
// has learnt since Open, and the settings the adopting harness can't make
// without the workspace.
type snapshot struct {
	ThreadID       string                     `json:"thread_id"`
	TurnID         string                     `json:"turn_id,omitempty"`
	NextID         int64                      `json:"next_id,omitempty"`
	Pending        map[int64]*pendingSnapshot `json:"pending,omitempty"`
	Starting       bool                       `json:"starting,omitempty"`
	InterruptAsked bool                       `json:"interrupt_asked,omitempty"`
	Interrupted    bool                       `json:"interrupted,omitempty"`
	Tools          map[string]string          `json:"tools,omitempty"`
	Usage          *harness.Usage             `json:"usage,omitempty"`
	LastError      string                     `json:"last_error,omitempty"`
	LastInfo       any                        `json:"last_info,omitempty"`
	Asks           []*ask                     `json:"asks,omitempty"`

	Changes map[string][]protocol.FileUpdateChange `json:"changes,omitempty"`

	Effort     string         `json:"effort,omitempty"`
	Permissive bool           `json:"permissive,omitempty"`
	Cwd        string         `json:"cwd,omitempty"`
	Guarded    bool           `json:"guarded,omitempty"`
	Agent      ident.AgentID  `json:"agent,omitempty"`
	Ticket     ident.TicketID `json:"ticket,omitempty"`
}

// pendingSnapshot is a request awaiting its response, which may come to
// the next daemon.
type pendingSnapshot struct {
	Kind    requestKind      `json:"kind"`
	Msg     *harness.Message `json:"msg,omitempty"`
	Turn    string           `json:"turn,omitempty"`
	Decline json.RawMessage  `json:"decline,omitempty"`
	// DeclineMethod is Decline's; "" (an older slop-bot's) is a command's.
	DeclineMethod string `json:"decline_method,omitempty"`
}

// Snapshot implements rpcdriver.Snapshotter. A guard check in flight
// refuses it: Codex holds that command until the check's goroutine
// answers, and the goroutine can't move to another daemon, so the session
// is stopped instead of left with a command nobody will answer.
func (c *codec) Snapshot() (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.screening > 0 {
		return nil, errors.New("codex: a command is being screened by the merge guard")
	}
	s := &snapshot{
		ThreadID: c.threadID, TurnID: c.turnID, NextID: c.nextID,
		Starting: c.starting, InterruptAsked: c.interruptAsked, Interrupted: c.interrupted,
		Tools: c.tools, Usage: c.usage, LastError: c.lastError, LastInfo: c.lastInfo,
		Asks: c.asks, Changes: c.changes, Cwd: c.opts.cwd,
		Effort: c.opts.effort, Permissive: c.opts.permissive, Guarded: c.opts.guard != nil,
		Agent: c.opts.by.Agent, Ticket: c.opts.by.Ticket,
		Pending: make(map[int64]*pendingSnapshot, len(c.pending)),
	}
	for id, r := range c.pending {
		s.Pending[id] = &pendingSnapshot{Kind: r.kind, Msg: r.msg, Turn: r.turn, Decline: r.decline, DeclineMethod: r.declineMethod}
	}
	return json.Marshal(s)
}

// Restore implements rpcdriver.Snapshotter: the requests the user hasn't
// answered are asked again, so the agent knows they still are.
func (c *codec) Restore(state json.RawMessage) ([]harness.Event, error) {
	var s snapshot
	if err := json.Unmarshal(state, &s); err != nil {
		return nil, err
	}
	if s.ThreadID == "" {
		return nil, errors.New("codex: the handoff names no thread")
	}
	if s.Guarded && c.opts.guard == nil {
		// Running on unguarded would let a merge through.
		return nil, errors.New("codex: the session was guarded, and this harness has no gate")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.threadID, c.turnID, c.nextID = s.ThreadID, s.TurnID, s.NextID
	c.starting, c.interruptAsked, c.interrupted = s.Starting, s.InterruptAsked, s.Interrupted
	c.usage, c.lastError, c.lastInfo = s.Usage, s.LastError, s.LastInfo
	c.tools = map[string]string{}
	for id, tool := range s.Tools {
		c.tools[id] = tool
	}
	c.pending = map[int64]*request{}
	for id, r := range s.Pending {
		c.pending[id] = &request{kind: r.Kind, msg: r.Msg, turn: r.Turn, decline: r.Decline, declineMethod: cmp.Or(r.DeclineMethod, protocol.MethodItemCommandExecutionRequestApproval)}
	}
	c.opts.effort, c.opts.permissive, c.opts.cwd = s.Effort, s.Permissive, s.Cwd
	if s.Guarded {
		c.opts.by = ident.AgentPrincipal(s.Agent, s.Ticket)
	} else {
		c.opts.guard = nil
	}
	for id, changes := range s.Changes {
		c.changes[id] = changes
	}
	c.asks = s.Asks
	evs := make([]harness.Event, len(c.asks))
	for i, a := range c.asks {
		evs[i] = c.asked(a, i+1)
	}
	return evs, nil
}
