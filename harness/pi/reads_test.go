package pi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

const (
	queued    = `"success":true,"data":{"disposition":"queued"}`
	handled   = `"success":true,"data":{"disposition":"handled"}`
	oneQueued = `{"type":"queue_update","steering":["x"],"followUp":[]}`
	noQueue   = `{"type":"queue_update","steering":[],"followUp":[]}`
)

func user(text string) string {
	return `{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"` + text + `"}]}}`
}

// telling is a codec whose session asked what is read.
type telling struct {
	t   *testing.T
	c   *codec
	buf bytes.Buffer
	w   *rpcdriver.Wire
	ids map[*harness.Message]string
	// read are the texts told of so far, and others the other events.
	read   []string
	others []harness.EventKind
}

func newTelling(t *testing.T) *telling {
	h := &telling{t: t, c: testCodec(), ids: map[*harness.Message]string{}}
	h.c.reads = &reads{}
	h.w = rpcdriver.NewWire(&h.buf).Observe(&rpcdriver.Observer{})
	return h
}

func (h *telling) send(text string) *harness.Message {
	h.t.Helper()
	m := &harness.Message{Text: text}
	h.resend(m)
	return m
}

func (h *telling) resend(m *harness.Message) {
	h.t.Helper()
	h.buf.Reset()
	require.NoError(h.t, h.c.Send(h.t.Context(), h.w, m, false))
	var cmd command
	require.NoError(h.t, json.Unmarshal(h.buf.Bytes(), &cmd))
	h.ids[m] = cmd.ID
}

func (h *telling) answer(m *harness.Message, body string) { h.says(response(h.ids[m], body)) }

func (h *telling) says(lines ...string) {
	h.t.Helper()
	for _, ev := range decodeAll(h.t, h.c, h.w, lines...) {
		if ev.Kind == harness.MessageRead {
			_, ours := h.ids[ev.Message]
			require.True(h.t, ours, "the very message given to Send")
			h.read = append(h.read, ev.Message.Text)
			continue
		}
		h.others = append(h.others, ev.Kind)
	}
}

// running has sent "one", which pi's model has been given.
func (h *telling) running() {
	h.t.Helper()
	h.answer(h.send("one"), started)
	h.says(agentStart)
	assert.Empty(h.t, h.read, "taken, but not given to the model yet")
	h.says(user("one"))
	require.Equal(h.t, []string{"one"}, h.read)
}

func TestItTellsWhenAMessageWasRead(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.running()
	two, three := h.send("two"), h.send("three")
	h.says(oneQueued)
	h.answer(two, queued)
	h.answer(three, queued)
	h.says(user("an extension's own"), okEnd)
	assert.Equal(t, []string{"one"}, h.read)
	h.says(user("two"), user("two"))
	assert.Equal(t, []string{"one", "two"}, h.read, "once")
	h.says(okEnd, noQueue, user("three"), okEnd, settled)
	assert.Equal(t, []string{"one", "two", "three"}, h.read)
}

func TestAMessageThatCameAsTheTurnEndedIsReadInTheNext(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.running()
	late := h.send("late")
	h.says(okEnd, settled)
	assert.Equal(t, []string{"one"}, h.read)
	h.answer(late, started)
	h.says(agentStart, user("late"))
	assert.Equal(t, []string{"one", "late"}, h.read)
	assert.Equal(t, []harness.EventKind{
		harness.TurnStarted, harness.Text, harness.UsageReport, harness.TurnEnded, harness.TurnStarted,
	}, h.others)
}

// A skill or prompt template replaces the text.
func TestAMessagePiRewroteIsRead(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.answer(h.send("/review"), started)
	h.says(agentStart, `{"type":"message_end","message":{"role":"system","content":"tools"}}`)
	assert.Empty(t, h.read)
	h.says(user("Review the change."))
	assert.Equal(t, []string{"/review"}, h.read, "it began the run")

	more := h.send("/terse")
	h.says(oneQueued)
	h.answer(more, queued)
	h.says(okEnd, noQueue, user("Be terse."), okEnd)
	assert.Equal(t, []string{"/review"}, h.read, "it can't be told whose that is")
	h.says(settled)
	assert.Equal(t, []string{"/review", "/terse"}, h.read, "none is left in the queue")
	assert.Equal(t, harness.TurnEnded, h.others[len(h.others)-1])
}

func TestARewrittenMessageIsNotTakenForALaterOneWithItsText(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.running()
	rewritten, literal := h.send("/terse"), h.send("Be terse.")
	h.answer(rewritten, queued)
	h.answer(literal, queued)
	h.says(oneQueued, user("Be terse."))
	assert.Equal(t, []string{"one"}, h.read, "the literal one is still queued")
	h.says(okEnd, noQueue, user("Be terse."), okEnd, settled)
	assert.Equal(t, []string{"one", "/terse", "Be terse."}, h.read)
}

func TestAMessageThatMayNotHaveBeenReadIsNotTold(t *testing.T) {
	t.Parallel()
	for name, end := range map[string][]string{
		"pi says nothing of its queue": {settled},
		"it is still queued":           {oneQueued, settled},
		"the run was aborted":          {oneQueued, noQueue, abortSettled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTelling(t)
			h.running()
			h.answer(h.send("/terse"), queued)
			h.says(end...)
			assert.Equal(t, []string{"one"}, h.read)
		})
	}
	t.Run("its run never showed it", func(t *testing.T) {
		t.Parallel()
		h := newTelling(t)
		h.answer(h.send("one"), started)
		h.says(agentStart, okEnd, settled, agentStart, user("another"))
		assert.Empty(t, h.read)
	})
}

func TestAMessagePiRefusedIsReadOnceItIsSentAgain(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.running()
	two := h.send("two")
	h.says(compactStart)
	h.answer(two, compactBusy)
	h.says(user("two"))
	assert.Equal(t, []string{"one"}, h.read, "not pi's to read")
	h.resend(two)
	h.answer(two, queued)
	h.says(user("two"))
	assert.Equal(t, []string{"one", "two"}, h.read)
}

func TestAMessageAnExtensionHandledIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	h := newTelling(t)
	h.answer(h.send("/idle"), handled)
	assert.Equal(t, []string{"/idle"}, h.read)
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.TurnEnded}, h.others)
	h.answer(h.send("one"), started)
	h.says(agentStart, user("one"))
	h.answer(h.send("/mid"), handled)
	assert.Equal(t, []string{"/idle", "one", "/mid"}, h.read)
	assert.Len(t, h.others, 3, "the run goes on")
}

func TestAMessageThatWasNeverWrittenIsNotRead(t *testing.T) {
	t.Parallel()
	c := testCodec()
	c.reads = &reads{}
	require.Error(t, c.Send(t.Context(), rpcdriver.NewWire(brokenPipe{}), &harness.Message{Text: "one"}, false))
	assert.Empty(t, decodeAll(t, c, nil, user("one")))
}

func TestAUserMessagesText(t *testing.T) {
	t.Parallel()
	for content, want := range map[string]string{
		`"plain"`: "plain",
		`[{"type":"text","text":"a"},{"type":"image","data":"x"},{"type":"text","text":"b"}]`: "ab",
		`7`: "",
	} {
		assert.Equal(t, want, contentText(json.RawMessage(content)), content)
	}
}

// A ticket's agent doesn't ask, and is run exactly as before there was
// anything to ask for: the same input, and no more events.
func TestNothingChangesForWhoDoesNotAskWhatWasRead(t *testing.T) {
	t.Parallel()
	run := func(c *codec) (string, []harness.Event) {
		var buf bytes.Buffer
		w := rpcdriver.NewWire(&buf).Observe(&rpcdriver.Observer{})
		for _, text := range []string{"one", "two", "/three", "/four"} {
			require.NoError(t, c.Send(t.Context(), w, &harness.Message{Text: text}, false))
		}
		evs := decodeAll(t, c, w,
			response("slop-bot-1", started), agentStart, user("one"),
			oneQueued, response("slop-bot-2", queued), response("slop-bot-3", queued), response("slop-bot-4", handled),
			okEnd, noQueue, user("two"), user("three"), okEnd, settled)
		return buf.String(), evs
	}
	h := &Harness{Logger: slog.New(slog.DiscardHandler)}
	quiet := h.newCodec("id", &harness.Workspace{}, false)
	assert.Nil(t, quiet.reads)
	wrote, evs := run(quiet)
	assert.Equal(t, []harness.EventKind{
		harness.TurnStarted, harness.Text, harness.Text, harness.UsageReport, harness.TurnEnded,
	}, kinds(evs))

	wroteTelling, told := run(h.newCodec("id", &harness.Workspace{TellRead: true}, false))
	assert.Equal(t, wrote, wroteTelling, "asking changes nothing on the wire")
	assert.Len(t, told, len(evs)+4)
}
