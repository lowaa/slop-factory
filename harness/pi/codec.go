package pi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

// handshakeID is the get_state request Open waits on.
const handshakeID = "slop-bot-handshake"

// DefaultPromptTimeout is how long pi gets to answer a prompt (its response
// record) before the session is treated as broken and killed. pi's answer is
// its event-loop preflight, not model work, so a slow local-model start is
// not an unanswered prompt. While pi is compacting first the timer is
// suspended and a full fresh bound starts when compaction ends; a compaction
// that never ends is not bounded by this timer.
const DefaultPromptTimeout = 60 * time.Second

// ErrEmptySession is a resume that found no conversation: pi made a new,
// empty session in its place.
var ErrEmptySession = fmt.Errorf("pi: the resumed session is empty: %w", harness.ErrConversationGone)

// dialogs are the extension UI methods that block until answered.
var dialogs = []string{"select", "confirm", "input", "editor"}

// codec speaks pi's rpc protocol (docs/rpc.md, rpc-commands.md, json.md in
// the pi install). slop-bot's turn is pi's session-level run: from the first
// agent_start to agent_settled. agent_end isn't the end, because retries,
// compaction and queued steers can follow it within the same run.
type codec struct {
	// answered hears each prompt's answer (Harness.answered).
	answered func(text, disposition string)
	id       string
	resumed  bool
	// toolFree holds the session to harness.Workspace.ToolFree.
	toolFree bool
	log      *slog.Logger
	request  atomic.Int64
	clock    clock.Clock
	// promptTimeout bounds pi's answer to a prompt; zero is
	// DefaultPromptTimeout.
	promptTimeout time.Duration

	mu sync.Mutex
	// prompts are the messages whose prompt awaits its response, by request
	// id, so a rejected or handled one can be told apart from other
	// commands' and a rejected one can be held (Wire.Hold). promptOrder is
	// those ids in Send order, for Undelivered. A prompt whose answer doesn't
	// arrive in promptTimeout stays marked expired and fails the session.
	// compacting suspends every pending prompt's timer: pi may compact before
	// it answers, and a fresh full bound starts when compaction ends. Guarded
	// by mu because Send and Restored also read it.
	prompts     map[string]*pendingPrompt
	promptOrder []string
	compacting  bool

	// The rest is touched only by Decode, which rpcdriver calls from a single
	// goroutine.
	// inRun is pi's run, from agent_start to agent_settled, during which a
	// refused prompt is pi being busy rather than failing.
	inRun bool
	usage *harness.Usage
	// failure is the run's last model error, cleared when a later request
	// succeeds (a retry), and reported if the run ends on it.
	failure string
}

// pendingPrompt is a prompt awaiting pi's response, with the timer that
// fails the session if the response doesn't come. timer and done are the
// current arm, nil while suspended for a compaction or not yet armed.
type pendingPrompt struct {
	msg   *harness.Message
	done  chan struct{}
	timer clock.Ticker
	// expired is set when the response timed out; guarded by codec.mu. The
	// message stays unanswered for Undelivered and a late response is ignored.
	expired bool
}

// newCodec is pi's codec for session id. answered, Harness.answered, is
// set by the Harness.
func newCodec(id string, resumed bool, log *slog.Logger) *codec {
	return &codec{
		id: id, resumed: resumed, log: log, clock: clock.Real{},
		promptTimeout: DefaultPromptTimeout, prompts: map[string]*pendingPrompt{},
	}
}

func (c *codec) nextID() string { return "slop-bot-" + strconv.FormatInt(c.request.Add(1), 10) }

type imageInput struct {
	Type      string `json:"type"`
	MediaType string `json:"mimeType"`
	Data      []byte `json:"data"`
}

type command struct {
	Images            []imageInput `json:"images,omitempty"`
	ID                string       `json:"id,omitempty"`
	Type              string       `json:"type"`
	Message           string       `json:"message,omitempty"`
	StreamingBehavior string       `json:"streamingBehavior,omitempty"`
}

type stateData struct {
	SessionID    string `json:"sessionId"`
	MessageCount int    `json:"messageCount"`
	Model        *struct {
		Provider string `json:"provider"`
		ID       string `json:"id"`
	} `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
}

// Open sends get_state and waits for its answer: pi has no ready event and
// prints nothing until asked, so the answer is the handshake. It also
// re-checks the session id pi opened.
func (c *codec) Open(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
	r, err := c.ask(ctx, w, next, handshakeID, "get_state")
	if err != nil {
		return "", err
	}
	if err := c.checkState(r); err != nil {
		return "", err
	}
	if c.toolFree {
		r, err := c.ask(ctx, w, next, commandsID, "get_commands")
		if err != nil {
			return "", err
		}
		if err := checkNoCommands(r); err != nil {
			return "", err
		}
	}
	return c.id, nil
}

// ask sends the command kind as id, during the handshake, and waits for its
// answer. No run has started, so no other record matters yet.
func (c *codec) ask(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error), id, kind string) (*record, error) {
	if err := write(w, command{ID: id, Type: kind}); err != nil {
		return nil, err
	}
	for {
		line, err := next(ctx)
		if err != nil {
			return nil, err
		}
		if err := c.guard(line); err != nil {
			return nil, err
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			continue
		}
		if r.Type == "extension_ui_request" {
			// One of the user's extensions may open a dialog at session start,
			// before pi answers; unanswered, it would block.
			if err := c.cancelDialog(&r, w); err != nil {
				return nil, err
			}
			continue
		}
		if r.Type == "response" && r.ID == id {
			return &r, nil
		}
	}
}

// checkState checks get_state's answer: the session slop-bot chose, with a
// model selected.
func (c *codec) checkState(r *record) error {
	if !r.Success {
		return fmt.Errorf("get_state failed: %s", r.Error)
	}
	var st stateData
	if err := json.Unmarshal(r.Data, &st); err != nil {
		return fmt.Errorf("decoding get_state: %w", err)
	}
	if st.SessionID != c.id {
		return fmt.Errorf("pi opened session %q, not %q", st.SessionID, c.id)
	}
	if st.Model == nil {
		return errors.New("pi has no model selected")
	}
	if c.resumed && st.MessageCount == 0 {
		// --session-id creates a missing session rather than failing, so a
		// resume that can't find its session (lost, or looked for in another
		// cwd's project) would carry on with neither history nor kick-off.
		return fmt.Errorf("%w: %s", ErrEmptySession, c.id)
	}
	c.log.Info("pi: session open", "session", c.id, "model", st.Model.Provider+"/"+st.Model.ID,
		"thinking", st.ThinkingLevel, "messages", st.MessageCount)
	return nil
}

// Send always uses `prompt` with streamingBehavior "steer". pi decides
// atomically: idle, it starts a run; mid-run, it queues the message as a
// steer, delivered after the current tool calls and before the next model
// call. The turn state slop-bot last decoded can be a moment stale either
// way, and the alternatives fail in that window: a plain prompt is rejected
// mid-run, and a `steer` sent just after the run settled sits in the queue
// until something else starts a run. follow_up isn't used: it waits for the
// whole run to finish, and a message should reach the agent at the next
// model call.
//
// A message pi refuses while busy (it refuses even a steer while
// compacting) is handed back to rpcdriver (Wire.Hold), which sends it again
// when the compaction ends, at the run's settle, or with the next Send, so
// a message Send accepted isn't silently dropped while pi runs.
func (c *codec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	// The harness treats a prompt arriving after the turn as new work.
	if msg.MidTurnOnly {
		return nil
	}
	if c.toolFree {
		if err := readable(msg); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextID()
	p := &pendingPrompt{msg: msg}
	c.prompts[id] = p
	c.promptOrder = append(c.promptOrder, id)
	var images []imageInput
	for _, f := range msg.Files {
		if f.Delivery == harness.Native {
			images = append(images, imageInput{Type: "image", MediaType: f.MediaType, Data: f.Data})
		}
	}
	c.armPromptLocked(id, p, w)
	if err := rpcdriver.WriteJSON(w, command{Images: images, ID: id, Type: "prompt", Message: msg.Text, StreamingBehavior: "steer"}, msg); err != nil {
		c.forgetPromptLocked(id)
		return err
	}
	return nil
}

// armPromptLocked starts p's response timer unless pi is compacting, which
// suspends it until compaction_end. It runs under c.mu.
func (c *codec) armPromptLocked(id string, p *pendingPrompt, w *rpcdriver.Wire) {
	if c.compacting || p.expired || p.timer != nil {
		return
	}
	p.done = make(chan struct{})
	p.timer = c.clock.NewTicker(c.promptTimeout)
	go c.watchPrompt(id, p, w, p.timer, p.done, c.promptTimeout)
}

// suspendPromptLocked stops p's response timer and wakes its watcher. It runs
// under c.mu.
func (c *codec) suspendPromptLocked(p *pendingPrompt) {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.done != nil {
		close(p.done)
		p.done = nil
	}
}

// compactionStart suspends every pending prompt's timer: pi compacts before
// answering a prompt, so the answer bound must wait until compaction ends.
func (c *codec) compactionStart() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.compacting = true
	for _, id := range c.promptOrder {
		if p := c.prompts[id]; p != nil {
			c.suspendPromptLocked(p)
		}
	}
}

// Restored implements rpcdriver.WireRestorer: a prompt carried over a
// handoff was awaiting an answer with no timer, so arm it on the new wire.
// The bound starts again from the handoff: the snapshot carries no send time,
// so a prompt that was already waiting gets a full promptTimeout. If the
// handoff was mid-compaction the timer stays suspended until compaction ends.
func (c *codec) Restored(w *rpcdriver.Wire) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.promptOrder {
		if p := c.prompts[id]; p != nil && !p.expired && p.timer == nil {
			c.armPromptLocked(id, p, w)
		}
	}
}

// forgetPromptLocked removes id from the pending prompts and their order,
// stopping its timer. It runs under c.mu.
func (c *codec) forgetPromptLocked(id string) {
	if p := c.prompts[id]; p != nil {
		c.suspendPromptLocked(p)
	}
	delete(c.prompts, id)
	for i, got := range c.promptOrder {
		if got == id {
			c.promptOrder = append(c.promptOrder[:i], c.promptOrder[i+1:]...)
			return
		}
	}
}

// Unanswered implements rpcdriver.Unanswered: prompts pi hasn't answered, in
// Send order. They are Undelivered when the session exits.
func (c *codec) Unanswered() []*harness.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*harness.Message, 0, len(c.promptOrder))
	for _, id := range c.promptOrder {
		if p := c.prompts[id]; p != nil {
			out = append(out, p.msg)
		}
	}
	return out
}

// watchPrompt fails the session if pi doesn't answer the prompt within the
// timeout: pi has read the request but never sent its response, so it is
// stuck and no record will come. rpcdriver kills it and reports its exit,
// which slop-bot recovers from; the prompt stays unanswered so the message
// is sent again on the new session. The timer is stopped when the response
// arrives (forgetPromptLocked), suspended for a compaction (compactionStart)
// or when the wire ends.
func (c *codec) watchPrompt(id string, p *pendingPrompt, w *rpcdriver.Wire, timer clock.Ticker, done <-chan struct{}, timeout time.Duration) {
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-w.Done():
		return
	case <-timer.C():
	}
	// Marking the prompt expired and failing the session are one step, so a
	// handoff either carries the prompt (and the adopter re-arms it) or sees
	// it unanswered in a session that is going away: never one without the
	// other. A timer suspended or re-armed for a compaction is stale and must
	// not expire the prompt.
	expired := false
	w.FatalStep(func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		cur, awaiting := c.prompts[id]
		if !awaiting || cur != p || p.expired || c.compacting || p.timer != timer || p.done != done {
			return nil
		}
		p.expired = true
		p.timer = nil
		p.done = nil
		expired = true
		return fmt.Errorf("%w: pi did not answer prompt %s within %s", rpcdriver.ErrFatal, id, timeout)
	})
	if expired {
		c.log.Warn("pi: prompt timed out", "id", id, "timeout", timeout)
	}
}

// Interrupt sends abort: pi kills the running tool, ends the run with
// agent_settled {aborted:true}, and keeps the session usable. A steer still
// queued in pi is delivered into the transcript, not lost, though no run
// follows it.
func (c *codec) Interrupt(_ context.Context, w *rpcdriver.Wire) error {
	return write(w, command{ID: c.nextID(), Type: "abort"})
}

// knownRecords are the rpc records pi writes (docs/json.md, rpc.md in the
// pi install), the ones the codec reads and the ones it ignores: any other
// is counted as a sign the protocol has changed. pi's handshake carries no
// version, so doctor's check is the only one.
var knownRecords = map[string]bool{
	"response": true, "agent_start": true, "agent_end": true, "agent_settled": true,
	"turn_start": true, "turn_end": true, "message_start": true, "message_update": true, "message_end": true,
	"tool_execution_start": true, "tool_execution_update": true, "tool_execution_end": true,
	"queue_update": true, "entry_appended": true, "session_info_changed": true, "thinking_level_changed": true,
	"compaction_start": true, "compaction_end": true, "auto_retry_start": true, "auto_retry_end": true,
	"summarization_retry_scheduled": true, "summarization_retry_attempt_start": true, "summarization_retry_finished": true,
	"bash_execution_update": true, "extension_ui_request": true, "extension_error": true,
}

type record struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`

	// message_end. Raw, because the extension UI's notify reuses the key
	// for a string.
	Message json.RawMessage `json:"message"`
	// tool_execution_*
	ToolName string          `json:"toolName"`
	Args     json.RawMessage `json:"args"`
	// agent_settled
	Aborted bool `json:"aborted"`
	// auto_retry_end
	FinalError string `json:"finalError"`
	// extension_ui_request
	Method string `json:"method"`
	// compaction_end
	Result *struct {
		Usage *usage `json:"usage"`
	} `json:"result"`
	// extension_error
	Event string `json:"event"`
}

type message struct {
	Role string `json:"role"`
	// Content is a string on user messages and blocks on assistant ones.
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	Usage        *usage          `json:"usage"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       struct {
		Total float64 `json:"total"`
		// TotalFromProvider means Total is what the provider billed
		// (OpenRouter reports it), not pi's catalog price.
		TotalFromProvider bool `json:"totalFromProvider"`
	} `json:"cost"`
}

type disposition struct {
	Disposition string `json:"disposition"`
}

// Decode implements rpcdriver.Codec.
func (c *codec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	if err := c.guard(line); err != nil {
		return nil, err
	}
	evs, err := c.decode(line, w)
	if err != nil && c.toolFree {
		return nil, fatal(fmt.Errorf("an unreadable line: %w", err))
	}
	return evs, err
}

// jscpd:ignore-start -- the one shared call (rpcdriver.DecodeKnown) that
// every JSON codec opens with.
func (c *codec) decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	var r record
	if err := rpcdriver.DecodeKnown(line, w, &r, func() string { return r.Type }, knownRecords); err != nil {
		return nil, err
	}
	// jscpd:ignore-end
	switch r.Type {
	case "response":
		return c.response(&r, w), nil
	case "agent_start":
		return c.agentStart(), nil
	case "agent_settled":
		return c.settle(&r), nil
	case "tool_execution_start":
		return []harness.Event{{Kind: harness.ToolStarted, Tool: r.ToolName, Text: toolCommand(r.Args)}}, nil
	case "tool_execution_update":
		return []harness.Event{{Kind: harness.ToolProgress, Tool: r.ToolName}}, nil
	case "tool_execution_end":
		return []harness.Event{{Kind: harness.ToolEnded, Tool: r.ToolName}}, nil
	case "message_end":
		return c.decodeMessageEnd(&r)
	case "auto_retry_end":
		if r.FinalError != "" {
			c.failure = r.FinalError
		}
	case "compaction_start":
		c.compactionStart()
	case "compaction_end":
		return c.compactionEnd(&r, w), nil
	case "extension_ui_request":
		return nil, c.cancelDialog(&r, w)
	case "extension_error":
		c.log.Warn("pi: extension error", "event", r.Event, "err", r.Error)
	}
	return nil, nil
}

// toolCommand is the human-readable bit of a tool call's args: the shell
// command for bash, or the path/pattern other tools use, so a stall report
// can say what was running.
func toolCommand(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var a struct {
		Command  string `json:"command"`
		Path     string `json:"path"`
		FilePath string `json:"file_path"`
		Pattern  string `json:"pattern"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return ""
	}
	for _, s := range []string{a.Command, a.Path, a.FilePath, a.Pattern} {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func (c *codec) agentStart() []harness.Event {
	if c.inRun {
		return nil // a retry or a queued message within the same run
	}
	c.inRun = true
	c.usage, c.failure = &harness.Usage{}, ""
	return []harness.Event{{Kind: harness.TurnStarted}}
}

// noRun is a turn that starts and ends with no run: a prompt pi rejected or
// handled.
func noRun(outcome harness.TurnOutcome, text string) []harness.Event {
	return []harness.Event{{Kind: harness.TurnStarted}, {Kind: harness.TurnEnded, Outcome: outcome, Text: text}}
}

// Oversized implements rpcdriver.Oversizer: a record too long to read
// whole (agent_end repeats the run; a tool's end, its whole output) is
// decoded from its fields before the cut, so a tool's end still says
// which tool.
func (c *codec) Oversized(prefix []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	return rpcdriver.DecodePrefix(prefix, w, c.Decode)
}

func (c *codec) decodeMessageEnd(r *record) ([]harness.Event, error) {
	if len(r.Message) == 0 {
		return nil, nil // cut off (Oversized)
	}
	var m message
	if err := json.Unmarshal(r.Message, &m); err != nil {
		return nil, err
	}
	return c.messageEnd(&m), nil
}

func (c *codec) compactionEnd(r *record, w *rpcdriver.Wire) []harness.Event {
	c.mu.Lock()
	c.compacting = false
	for _, id := range c.promptOrder {
		if p := c.prompts[id]; p != nil && !p.expired {
			c.armPromptLocked(id, p, w)
		}
	}
	c.mu.Unlock()
	evs := c.compacted(r)
	switch {
	case !r.Aborted:
		w.Retry()
	case !c.inRun:
		// An aborted one is part of an interrupt, and outside a run no
		// settle follows it: this ends the turn a Send opened for a message
		// pi refused while compacting, which waits for the next Send rather
		// than restart the agent. With no such turn, rpcdriver drops it.
		evs = append(evs, harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnInterrupted})
	}
	return evs
}

// response handles a command's answer. Only a prompt's matters: a rejected
// or handled prompt starts no run, so no agent_settled will close the turn
// the message was meant to start.
func (c *codec) response(r *record, w *rpcdriver.Wire) []harness.Event {
	c.mu.Lock()
	p, isPrompt := c.prompts[r.ID]
	if !isPrompt || p.expired {
		c.mu.Unlock()
		if !isPrompt && !r.Success {
			c.log.Warn("pi: command failed", "command", r.Command, "err", r.Error)
		}
		return nil
	}
	compacting := c.compacting
	c.forgetPromptLocked(r.ID)
	c.mu.Unlock()
	msg := p.msg
	var d disposition
	_ = json.Unmarshal(r.Data, &d) // absent on failure
	if c.answered != nil {
		c.answered(msg.Text, d.Disposition)
	}
	switch {
	case !r.Success && (c.inRun || compacting):
		c.log.Warn("pi: a message was rejected while pi was busy; holding it to send again", "err", r.Error)
		w.Hold(msg)
	case !r.Success:
		return noRun(harness.TurnFailed, r.Error)
	case d.Disposition == "handled" && !c.inRun:
		// An extension command or input handler consumed it.
		return noRun(harness.TurnCompleted, "")
	}
	return nil
}

func (c *codec) messageEnd(m *message) []harness.Event {
	if m.Role != "assistant" {
		return nil
	}
	c.addUsage(m.Usage)
	switch m.StopReason {
	case "error":
		c.failure = cmp.Or(m.ErrorMessage, "the model request failed")
	case "aborted":
	default:
		c.failure = ""
	}
	var blocks []block
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return nil
	}
	var evs []harness.Event
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			evs = append(evs, harness.Event{Kind: harness.Text, Text: b.Text})
		}
	}
	return evs
}

// compacted counts a compaction's model usage: into the run's, or, for a
// compaction outside a run, as a report of its own.
func (c *codec) compacted(r *record) []harness.Event {
	if r.Result == nil || r.Result.Usage == nil {
		return nil
	}
	if c.inRun {
		c.addUsage(r.Result.Usage)
		return nil
	}
	c.usage = &harness.Usage{}
	c.addUsage(r.Result.Usage)
	u := c.usage
	c.usage = nil
	return []harness.Event{{Kind: harness.UsageReport, Usage: u}}
}

// cancelDialog answers an extension's dialog as dismissed: nobody is at a
// terminal to answer it, and unanswered it would block for ever. The other
// methods (notify, status) need no answer.
func (c *codec) cancelDialog(r *record, w *rpcdriver.Wire) error {
	if !slices.Contains(dialogs, r.Method) {
		return nil
	}
	return write(w, map[string]any{"type": "extension_ui_response", "id": r.ID, "cancelled": true})
}

func (c *codec) addUsage(u *usage) {
	if u == nil || c.usage == nil {
		return
	}
	c.usage.InputTokens += u.Input
	c.usage.OutputTokens += u.Output
	c.usage.CacheReadTokens += u.CacheRead
	c.usage.CacheWriteTokens += u.CacheWrite
	c.usage.CostUSD += u.Cost.Total
	// One estimated request makes the sum an estimate.
	c.usage.CostEstimated = c.usage.CostEstimated || !u.Cost.TotalFromProvider
}

// settle ends the turn. An abort wins over the error it causes: the aborted
// model request ends with stopReason "error", "This operation was aborted".
func (c *codec) settle(r *record) []harness.Event {
	if !c.inRun {
		return nil
	}
	end := harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}
	switch {
	case r.Aborted:
		end.Outcome = harness.TurnInterrupted
	case c.failure != "":
		end.Outcome, end.Text = harness.TurnFailed, c.failure
	}
	evs := []harness.Event{{Kind: harness.UsageReport, Usage: c.usage}, end}
	c.inRun = false
	c.usage, c.failure = nil, ""
	return evs
}

// write writes v, carrying no message.
func write(w *rpcdriver.Wire, v any) error { return rpcdriver.WriteJSON(w, v, nil) }
