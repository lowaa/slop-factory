package pi

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

var (
	_ rpcdriver.Snapshotter  = (*codec)(nil)
	_ rpcdriver.Unanswered   = (*codec)(nil)
	_ rpcdriver.WireRestorer = (*codec)(nil)
)

// snapshot is the codec's state carried to the next daemon: what Decode and
// Send have learnt since Open. pi's rpc session needs no workspace config
// after Open (the model, thinking level and briefing are launch flags), and
// resumed is only Open's, so nothing else is kept.
type snapshot struct {
	ID         string         `json:"id"`
	Request    int64          `json:"request,omitempty"`
	InRun      bool           `json:"in_run,omitempty"`
	Compacting bool           `json:"compacting,omitempty"`
	Usage      *harness.Usage `json:"usage,omitempty"`
	Failure    string         `json:"failure,omitempty"`
	// Prompts are the messages sent whose answer hasn't been read. They are
	// carried, as copies, rather than refused: the answer is the only way to
	// learn that pi rejected one while busy, and a message so rejected is
	// held to be sent again, which the old daemon's copy can't do for the
	// next. Refusing would stop the session for the moment between a Send
	// and pi's answer, which is a restart's most likely moment.
	Prompts map[string]*harness.Message `json:"prompts,omitempty"`
}

// Snapshot implements rpcdriver.Snapshotter.
func (c *codec) Snapshot() (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prompts := make(map[string]*harness.Message, len(c.prompts))
	for id, p := range c.prompts {
		if !p.expired {
			prompts[id] = p.msg
		}
	}
	return json.Marshal(&snapshot{
		ID: c.id, Request: c.request.Load(), InRun: c.inRun, Compacting: c.compacting,
		Usage: c.usage, Failure: c.failure, Prompts: prompts,
	})
}

// Restore implements rpcdriver.Snapshotter. pi has no requests of its own
// pending on slop-bot (a dialog is cancelled as it arrives), so it says
// nothing is.
func (c *codec) Restore(state json.RawMessage) ([]harness.Event, error) {
	var s snapshot
	if err := json.Unmarshal(state, &s); err != nil {
		return nil, err
	}
	if s.ID == "" {
		return nil, errors.New("pi: the handoff names no session")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id, c.inRun, c.compacting, c.usage, c.failure = s.ID, s.InRun, s.Compacting, s.Usage, s.Failure
	c.request.Store(s.Request)
	c.prompts = map[string]*pendingPrompt{}
	c.promptOrder = c.promptOrder[:0]
	for id, m := range s.Prompts {
		if m != nil {
			c.prompts[id] = &pendingPrompt{msg: m}
			c.promptOrder = append(c.promptOrder, id)
		}
	}
	sort.Slice(c.promptOrder, func(i, j int) bool {
		return requestNumber(c.promptOrder[i]) < requestNumber(c.promptOrder[j])
	})
	return nil, nil
}

// requestNumber orders request ids by the counter nextID gave them.
func requestNumber(id string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "slop-bot-"), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
