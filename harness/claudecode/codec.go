package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

// codec speaks Claude Code's stream-json: one JSON record per line, a user
// message per input record, and a `result` record ending each turn.
type codec struct {
	id string
	// inTurn is touched only by Decode, which rpcdriver calls from a single
	// goroutine, and by ForgetTurn, which rpcdriver calls in the same step.
	inTurn bool
	// sent is a user record written since the last turn opened or ended:
	// only then does system/init open a turn (see turnOpenedBy). Send sets
	// it off Decode's goroutine.
	sent atomic.Bool
	// unread are the messages Claude Code hasn't given the model yet, by the
	// uuid each was sent with. Nil when nobody asked (Workspace.TellRead):
	// messages then go without one, and Claude Code says nothing of them.
	unreadMu       sync.Mutex
	unread         map[string]*harness.Message
	clock          clock.Clock
	assistantError string
	rejected       *harness.Limit
	// metered is set when system/init says the credential is an API key:
	// only then is total_cost_usd what is billed. On the subscription login
	// (the default: agentproc keeps API keys out) it is an estimate.
	metered bool
	request atomic.Int64
	permissions
}

var _ rpcdriver.Permissions = (*codec)(nil)

// handshakeID is the initialize request Open waits on.
const handshakeID = "slop-bot-handshake"

// How Claude Code says a --resume found no session: a startup_failure_reason
// from 2.1.346; before it (2.1.332), only this error text.
const (
	resumeTargetNotFound = "resume_target_not_found"
	noConversationFound  = "No conversation found with session ID"
)

// ErrNoSession is a resume of a session Claude Code can't find.
var ErrNoSession = fmt.Errorf("claude code has no session to resume: %w", harness.ErrConversationGone)

// Open sends initialize and waits for its answer, which Claude Code gives
// without a model call. A session that resumes prints nothing until asked,
// so without the handshake a resume Claude Code can't find would show only
// after the first message. The session id is slop-bot's own (--session-id),
// or the one it resumes.
func (c *codec) Open(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
	req := controlRequest{Type: "control_request", RequestID: handshakeID, Request: map[string]any{"subtype": "initialize"}}
	if err := rpcdriver.WriteJSON(w, req, nil); err != nil {
		return "", err
	}
	for {
		line, err := next(ctx)
		if err != nil {
			return "", err
		}
		var r record
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		switch {
		case r.Type == "result" && r.resumeNotFound():
			return "", fmt.Errorf("%w: %s", ErrNoSession, c.id)
		case r.Type == "result":
			// A start-up failure: no turn ran, so the reason is the error.
			return "", fmt.Errorf("claude code failed to start: %s", c.turnEnded(&r).Text)
		case r.Type == "control_response" && r.Response.RequestID == handshakeID:
			if r.Response.Subtype != "success" {
				return "", fmt.Errorf("initialize: %s", r.Response.Error)
			}
			return c.id, nil
		}
	}
}

func (r *record) resumeNotFound() bool {
	return r.StartupFailureReason == resumeTargetNotFound ||
		slices.ContainsFunc(r.Errors, func(e string) bool { return strings.HasPrefix(e, noConversationFound) })
}

type userRecord struct {
	Type    string      `json:"type"`
	UUID    string      `json:"uuid,omitempty"`
	Message userMessage `json:"message"`
}

type userMessage struct {
	Role    string       `json:"role"`
	Content []inputBlock `json:"content"`
}

type inputBlock struct {
	Type   string       `json:"type"`
	Text   string       `json:"text,omitempty"`
	Source *imageSource `json:"source,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

// Send writes a user record. Mid-turn it is the same record: Claude Code
// absorbs it into the running turn at the next model call (protocol spike),
// so it steers rather than queueing a new turn.
func (c *codec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	// The harness treats a prompt arriving after the turn as new work.
	if msg.MidTurnOnly {
		return nil
	}
	c.sent.Store(true)
	content := []inputBlock{{Type: "text", Text: msg.Text}}
	for _, f := range msg.Files {
		if f.Delivery == harness.Native {
			content = append(content, inputBlock{Type: "image", Source: &imageSource{Type: "base64", MediaType: f.MediaType, Data: f.Data}})
		}
	}
	return rpcdriver.WriteJSON(w, userRecord{
		Type:    "user",
		UUID:    c.await(msg),
		Message: userMessage{Role: "user", Content: content},
	}, msg)
}

// await is the uuid to send msg with, so that Claude Code tells when the
// model is given it; "" if nobody asked.
func (c *codec) await(msg *harness.Message) string {
	if c.unread == nil {
		return ""
	}
	id := uuid.NewString()
	c.unreadMu.Lock()
	defer c.unreadMu.Unlock()
	c.unread[id] = msg
	return id
}

// lifecycle is Claude Code telling what became of a message that has a uuid:
// queued as it arrives, and started once the model is given it. Between turns
// that begins one, which system/init then opens.
func (c *codec) lifecycle(r *record) []harness.Event {
	if r.State != "started" {
		return nil
	}
	c.unreadMu.Lock()
	defer c.unreadMu.Unlock()
	msg, ok := c.unread[r.CommandUUID]
	if !ok {
		return nil
	}
	delete(c.unread, r.CommandUUID)
	if !c.inTurn {
		c.sent.Store(true)
	}
	return []harness.Event{{Kind: harness.MessageRead, Message: msg}}
}

type controlRequest struct {
	Type      string         `json:"type"`
	RequestID string         `json:"request_id"`
	Request   map[string]any `json:"request"`
}

func (c *codec) Interrupt(_ context.Context, w *rpcdriver.Wire) error {
	id := "slop-bot-" + strconv.FormatInt(c.request.Add(1), 10)
	return rpcdriver.WriteJSON(w, controlRequest{Type: "control_request", RequestID: id, Request: map[string]any{"subtype": "interrupt"}}, nil)
}

// knownRecords are the stream-json record types Claude Code writes, the
// ones the codec reads and the ones it ignores: any other is counted as a
// sign the protocol has changed.
// subtypeThinking is the system record Claude Code streams while the model
// thinks, before any text: the turn's only sign of life until then.
const subtypeThinking = "thinking_tokens"

const recordLifecycle = "command_lifecycle"

var knownRecords = map[string]bool{
	"system": true, "assistant": true, "user": true, "result": true, "rate_limit_event": true,
	recordLifecycle: true, "stream_event": true, "control_request": true, "control_response": true, "control_cancel_request": true,
	"keep_alive": true, "tool_progress": true, "tool_use_summary": true, "auth_status": true,
}

type record struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Error   string `json:"error"`
	// system/init
	APIKeySource string `json:"apiKeySource"`
	Version      string `json:"claude_code_version"`
	Message      struct {
		Content []struct {
			Type string `json:"type"`
			Name string `json:"name"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
	// result
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	// Errors carries the reason when there is no result text, as for a
	// start-up failure.
	Errors         []string `json:"errors"`
	TerminalReason string   `json:"terminal_reason"`
	// StartupFailureReason says why a session failed before any turn.
	StartupFailureReason string `json:"startup_failure_reason"`
	// APIError names what went wrong with the API, and APIErrorStatus is the
	// HTTP status it answered with, if it answered.
	APIError       string  `json:"api_error"`
	APIErrorStatus int     `json:"api_error_status"`
	TotalCostUSD   float64 `json:"total_cost_usd"`
	Usage          struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	// control_request and control_cancel_request
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	// control_response
	Response struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	} `json:"response"`
	// command_lifecycle
	CommandUUID string `json:"command_uuid"`
	State       string `json:"state"`
	// rate_limit_event
	RateLimitInfo *struct {
		Status         string `json:"status"`
		ResetsAt       int64  `json:"resetsAt"`
		RateLimitType  string `json:"rateLimitType"`
		UnifiedWindows map[string]struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    int64   `json:"resetsAt"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

func (c *codec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	var r record
	if err := rpcdriver.DecodeKnown(line, w, &r, func() string { return r.Type }, knownRecords); err != nil {
		return nil, err
	}
	evs := c.turnOpenedBy(&r)
	switch r.Type {
	case "system":
		evs = append(evs, c.systemEvents(&r, w)...)
	case "assistant":
		c.assistantError = r.Error
		evs = append(evs, assistantEvents(&r)...)
	case "user":
		evs = append(evs, toolResultEvents(&r)...)
	case recordLifecycle:
		evs = append(evs, c.lifecycle(&r)...)
	case "rate_limit_event":
		evs = append(evs, c.limitEvents(&r)...)
	case "control_request":
		evs = append(evs, c.controlRequest(&r, w)...)
	case recordCancel:
		evs = append(evs, c.cancelled(r.RequestID)...)
	case "result":
		// A request can't outlive its turn: one still pending is denied
		// first, so it closes before the turn ends.
		evs = append(evs, c.DenyAll(w, turnEndedUnanswered)...)
		evs = append(evs, c.resultEvents(&r)...)
	}
	return evs, nil
}

func (c *codec) systemEvents(r *record, w *rpcdriver.Wire) []harness.Event {
	switch r.Subtype {
	case subtypeThinking:
		return []harness.Event{{Kind: harness.Thinking}}
	case "init":
		c.metered = r.APIKeySource != "" && r.APIKeySource != "none"
		// Each turn's init repeats it; the driver checks the first.
		if r.Version != "" {
			w.HarnessVersion(r.Version)
		}
	}
	return nil
}

func (c *codec) limitEvents(r *record) []harness.Event {
	limits := limitsFrom(r)
	c.rejected = nil
	if info := r.RateLimitInfo; info != nil && info.Status == "rejected" {
		c.rejected = limits[len(limits)-1]
	}
	evs := make([]harness.Event, 0, len(limits))
	for _, l := range limits {
		evs = append(evs, harness.Event{Kind: harness.LimitReport, Limit: l})
	}
	return evs
}

// turnOpenedBy is the TurnStarted r opens, if any. A turn is opened by a
// record that shows work, or by the system/init Claude Code writes as it
// takes a message slop-bot sent: a resumed session's first record may be
// any kind of work. Status lines open nothing: Claude Code writes them
// between turns too (testdata/commands_changed.jsonl, a slash-command list
// re-sent to every session at once), and one taken for a turn holds a slot
// with no turn behind it.
func (c *codec) turnOpenedBy(r *record) []harness.Event {
	if c.inTurn || !c.opens(r) {
		return nil
	}
	c.inTurn = true
	c.sent.Store(false)
	return []harness.Event{{Kind: harness.TurnStarted}}
}

// opens reports whether r is a turn's: work, or the init of a turn slop-bot
// asked for.
func (c *codec) opens(r *record) bool {
	switch r.Type {
	case "assistant", "user", "stream_event", "tool_progress", "tool_use_summary":
		return true
	case "control_request":
		var req canUseTool
		return json.Unmarshal(r.Request, &req) == nil && req.Subtype == subtypeCanUseTool
	case "system":
		switch r.Subtype {
		case subtypeThinking:
			return true
		case "init":
			return c.sent.Load()
		}
	}
	return false
}

// ForgetTurn implements rpcdriver.TurnForgetter: the turn the codec opened
// isn't running, so the next init or work opens one again.
func (c *codec) ForgetTurn() {
	c.inTurn = false
	c.sent.Store(false)
}

// controlRequest is a request Claude Code makes of slop-bot: only
// can_use_tool is asked of it (the flags ask for nothing else).
func (c *codec) controlRequest(r *record, w *rpcdriver.Wire) []harness.Event {
	var req canUseTool
	if json.Unmarshal(r.Request, &req) != nil || req.Subtype != subtypeCanUseTool {
		return nil
	}
	return c.asked(r.RequestID, &req, w)
}

// Oversized implements rpcdriver.Oversizer: a record too long to read
// whole is decoded from its fields before the cut. A result's text, which
// repeats the turn's last message, comes after its outcome, so a turn whose
// result is too long still ends, and how.
func (c *codec) Oversized(prefix []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	return rpcdriver.DecodePrefix(prefix, w, c.Decode)
}

func assistantEvents(r *record) []harness.Event {
	var evs []harness.Event
	for _, b := range r.Message.Content {
		switch b.Type {
		case "text":
			evs = append(evs, harness.Event{Kind: harness.Text, Text: b.Text})
		case "tool_use":
			evs = append(evs, harness.Event{Kind: harness.ToolStarted, Tool: b.Name})
		}
	}
	return evs
}

func toolResultEvents(r *record) []harness.Event {
	var evs []harness.Event
	for _, b := range r.Message.Content {
		if b.Type == "tool_result" {
			evs = append(evs, harness.Event{Kind: harness.ToolEnded})
		}
	}
	return evs
}

func (c *codec) resultEvents(r *record) []harness.Event {
	c.inTurn = false
	c.sent.Store(false)
	ended := c.turnEnded(r)
	c.assistantError, c.rejected = "", nil
	return []harness.Event{
		{Kind: harness.UsageReport, Usage: &harness.Usage{
			InputTokens:      r.Usage.InputTokens,
			OutputTokens:     r.Usage.OutputTokens,
			CacheReadTokens:  r.Usage.CacheReadInputTokens,
			CacheWriteTokens: r.Usage.CacheCreationInputTokens,
			CostUSD:          r.TotalCostUSD,
			CostEstimated:    !c.metered,
		}},
		ended,
	}
}

func (c *codec) turnEnded(r *record) harness.Event {
	switch {
	case !r.IsError && r.Subtype == "success":
		return harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}
	case r.TerminalReason == "aborted_tools" || r.TerminalReason == "aborted_streaming":
		return harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnInterrupted}
	default:
		text := r.Result
		if text == "" {
			text = strings.Join(r.Errors, "; ")
		}
		return c.failed(r, text)
	}
}

// A rate-limited result can be subtype success with is_error and the
// generic terminal_reason api_error. The preceding assistant names it.
func (c *codec) failed(r *record, text string) harness.Event {
	ev := harness.Event{Kind: harness.TurnEnded, Outcome: harness.TurnFailed, Text: text}
	switch {
	case r.TerminalReason == "prompt_too_long":
		ev.Cause = harness.FailureContext
	case r.TerminalReason != "" && r.TerminalReason != "api_error":
		return ev
	case r.Subtype != "" && r.Subtype != "success" && r.Subtype != "error_during_execution":
		return ev
	case c.assistantError == "rate_limit" || (c.assistantError == "" && c.rejected != nil):
		ev.Cause = harness.FailureLimit
	case r.unreachable():
		ev.Cause = harness.FailureNetwork
	case c.assistantError == "":
		msg := strings.ReplaceAll(strings.ToLower(text), "’", "'")
		switch {
		case strings.HasPrefix(msg, "you've hit your limit"), strings.HasPrefix(msg, "you've hit your weekly limit"), strings.HasPrefix(msg, "you've hit your session limit"), strings.HasPrefix(msg, "you've hit your usage limit"):
			ev.Cause = harness.FailureLimit
		case strings.HasPrefix(msg, "prompt is too long"):
			ev.Cause = harness.FailureContext
		}
	}
	if ev.Cause == harness.FailureLimit {
		ev.Limit = c.failedLimit(text)
	}
	return ev
}

// How Claude Code names an API it got no answer from (testdata/
// api_failures.jsonl). A certificate it doesn't trust, or an answer it
// can't read, has a name of its own: waiting won't mend those.
const (
	apiConnectionFailed = "connection_failed"
	apiRequestTimeout   = "request_timeout"
)

// unreachable reports whether the API couldn't be reached, or answered that
// it was down or overloaded (529).
func (r *record) unreachable() bool {
	return r.APIError == apiConnectionFailed || r.APIError == apiRequestTimeout || r.APIErrorStatus >= http.StatusInternalServerError
}

func (c *codec) failedLimit(text string) *harness.Limit {
	if c.rejected == nil {
		return harness.FailedLimit(text, c.clock)
	}
	// The result can supply a missing reset. The original report is
	// already in the event stream and may be read concurrently.
	l := *c.rejected
	if l.ResetsAt.IsZero() {
		l.ResetsAt = harness.FailedLimit(text, c.clock).ResetsAt
	}
	return &l
}

// limitsFrom reports each of the plan's windows, sorted by name. A
// rejection is a limit reached whatever the windows say (it may name one
// they don't carry, such as a model's weekly limit, or come with none), so
// it reports its limit type as full until its reset.
func limitsFrom(r *record) []*harness.Limit {
	info := r.RateLimitInfo
	if info == nil {
		return nil
	}
	names := make([]string, 0, len(info.UnifiedWindows))
	for name := range info.UnifiedWindows {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []*harness.Limit
	for _, name := range names {
		w := info.UnifiedWindows[name]
		out = append(out, &harness.Limit{Window: name, UsedPercent: w.Utilization * 100, ResetsAt: unixOrZero(w.ResetsAt), Weekly: weekly(name)})
	}
	if info.Status == "rejected" {
		window := info.RateLimitType
		if window == "" {
			window = "rejected"
		}
		out = append(out, &harness.Limit{Window: window, UsedPercent: 100, ResetsAt: unixOrZero(info.ResetsAt), Weekly: weekly(window)})
	}
	return out
}

// weekly reports whether a window is one of the plan's weekly ones: the
// whole plan's (seven_day) or a model's (seven_day_opus).
func weekly(window string) bool { return strings.HasPrefix(window, "seven_day") }

// unixOrZero is a reset time, or zero when the harness gave none.
func unixOrZero(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}
