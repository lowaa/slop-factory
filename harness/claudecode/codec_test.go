package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
)

func decodeAll(t *testing.T, c *codec, lines ...string) []harness.Event {
	t.Helper()
	var evs []harness.Event
	for _, l := range lines {
		got, err := c.Decode([]byte(l), nil)
		require.NoError(t, err)
		evs = append(evs, got...)
	}
	return evs
}

func kinds(evs []harness.Event) []harness.EventKind {
	out := make([]harness.EventKind, len(evs))
	for i, e := range evs {
		out[i] = e.Kind
	}
	return out
}

func TestARecordedTurn(t *testing.T) {
	t.Parallel()
	f, err := os.Open("testdata/turn_with_tool.jsonl")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	evs := decodeAll(t, &codec{}, lines...)
	assert.Equal(t, []harness.EventKind{
		harness.TurnStarted,
		harness.ToolStarted,
		harness.LimitReport,
		harness.LimitReport,
		harness.ToolEnded,
		harness.Text,
		harness.LimitReport,
		harness.LimitReport,
		harness.UsageReport,
		harness.TurnEnded,
	}, kinds(evs))
	assert.Equal(t, "Bash", evs[1].Tool)
	assert.Equal(t, "DONE", evs[5].Text)
	assert.Equal(t, "five_hour", evs[2].Limit.Window, "each window apart")
	assert.InDelta(t, 46.0, evs[2].Limit.UsedPercent, 0.001)
	assert.Equal(t, time.Unix(1795840800, 0).UTC(), evs[2].Limit.ResetsAt)
	assert.Equal(t, "seven_day", evs[3].Limit.Window)
	assert.InDelta(t, 34.0, evs[3].Limit.UsedPercent, 0.001)
	assert.False(t, evs[2].Limit.Weekly)
	assert.True(t, evs[3].Limit.Weekly, "the week's window is marked, for the background cap")
	assert.Equal(t, int64(79), evs[8].Usage.OutputTokens)
	assert.InDelta(t, 0.00356304, evs[8].Usage.CostUSD, 1e-9)
	assert.True(t, evs[8].Usage.CostEstimated, "apiKeySource none: the subscription, so the cost is an estimate")
	assert.Equal(t, harness.TurnCompleted, evs[9].Outcome)
}

// A rejection holds even with no window figures, or one the windows don't
// name; a missing reset is zero, not 1970.
func TestARejectedRateLimitIsAFullWindow(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{},
		`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1795840800,"rateLimitType":"seven_day_opus"}}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.5}}}}`)
	var limits []*harness.Limit
	for _, ev := range evs {
		if ev.Kind == harness.LimitReport {
			limits = append(limits, ev.Limit)
		}
	}
	assert.Equal(t, []*harness.Limit{
		{Window: "seven_day_opus", UsedPercent: 100, ResetsAt: time.Unix(1795840800, 0).UTC(), Weekly: true},
		{Window: "five_hour", UsedPercent: 50},
	}, limits)
}

func TestTurnOutcomes(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		result string
		want   harness.TurnOutcome
	}{
		"success":       {`{"type":"result","subtype":"success","is_error":false}`, harness.TurnCompleted},
		"interrupted":   {`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`, harness.TurnInterrupted},
		"not logged in": {`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login"}`, harness.TurnFailed},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			evs := decodeAll(t, &codec{}, `{"type":"system","subtype":"init"}`, tc.result)
			last := evs[len(evs)-1]
			assert.Equal(t, harness.TurnEnded, last.Kind)
			assert.Equal(t, tc.want, last.Outcome)
		})
	}
}

// A result with no text says why in errors, as Claude Code's start-up
// failures do.
func TestAFailedTurnSaysWhyFromItsErrors(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{}, `{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,`+
		`"errors":["something broke"]}`)
	last := evs[len(evs)-1]
	assert.Equal(t, harness.TurnEnded, last.Kind)
	assert.Equal(t, harness.TurnFailed, last.Outcome)
	assert.Equal(t, "something broke", last.Text)
}

func TestInitStartsOneTurnNotOnePerRecord(t *testing.T) {
	t.Parallel()
	c := &codec{}
	send(t, c)
	evs := decodeAll(t, c,
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"a"}]}}`,
		`{"type":"system","subtype":"init"}`, // re-sent mid-turn when a steer is absorbed
		`{"type":"result","subtype":"success"}`,
	)
	send(t, c)
	evs = append(evs, decodeAll(t, c, `{"type":"system","subtype":"init"}`)...) // the next turn
	assert.Equal(t, 2, starts(evs))
}

func starts(evs []harness.Event) int {
	var n int
	for _, e := range evs {
		if e.Kind == harness.TurnStarted {
			n++
		}
	}
	return n
}

// send has c write a message, as a delivery does.
func send(t *testing.T, c *codec) {
	t.Helper()
	require.NoError(t, c.Send(t.Context(), wire(&bytes.Buffer{}), &harness.Message{Text: "hi"}, false))
}

// The status line Claude Code wrote to every idle session at once, with
// nothing sent (testdata/commands_changed.jsonl), is no turn.
func TestAStatusLineAfterATurnStartsNoTurn(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/commands_changed.jsonl")
	require.NoError(t, err)
	recorded := strings.Split(strings.TrimSpace(string(data)), "\n")
	c := &codec{}
	send(t, c)
	decodeAll(t, c, `{"type":"system","subtype":"init"}`)
	evs := decodeAll(t, c, recorded...)
	assert.Equal(t, []harness.EventKind{harness.UsageReport, harness.TurnEnded}, kinds(evs))
	assert.False(t, c.inTurn)
}

// What opens a turn: work, or init after a send. Status lines, and an init
// with nothing sent (Claude Code writes one as an MCP server comes and
// goes), don't.
func TestWhatOpensATurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line  string
		sent  bool
		opens bool
	}{
		{`{"type":"system","subtype":"init"}`, true, true},
		{`{"type":"system","subtype":"init"}`, false, false},
		{`{"type":"system","subtype":"commands_changed","commands":[]}`, true, false},
		{`{"type":"system","subtype":"status","status":null}`, false, false},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`, false, false},
		{`{"type":"keep_alive"}`, false, false},
		{`{"type":"auth_status"}`, false, false},
		{`{"type":"system","subtype":"thinking_tokens","estimated_tokens":50}`, false, true},
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"a"}]}}`, false, true},
		{`{"type":"user","message":{"content":[{"type":"tool_result"}]}}`, false, true},
		{`{"type":"stream_event"}`, false, true},
		{`{"type":"tool_progress"}`, false, true},
		{`{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{}}}`, false, true},
		{`{"type":"control_request","request_id":"r","request":{"subtype":"hook_callback"}}`, false, false},
	} {
		c := &codec{}
		if tc.sent {
			send(t, c)
		}
		evs, err := c.Decode([]byte(tc.line), wire(&bytes.Buffer{}))
		require.NoError(t, err, tc.line)
		assert.Equal(t, tc.opens, starts(evs) == 1, "sent %v: %s", tc.sent, tc.line)
	}
}

// A send the turn took is spent: a later init with nothing sent opens none.
func TestASendOpensOneTurn(t *testing.T) {
	t.Parallel()
	c := &codec{}
	send(t, c)
	evs := decodeAll(t, c, `{"type":"system","subtype":"init"}`, `{"type":"result","subtype":"success"}`, `{"type":"system","subtype":"init"}`)
	assert.Equal(t, 1, starts(evs))
}

func TestThinkingIsProgress(t *testing.T) {
	t.Parallel()
	c := &codec{}
	evs := decodeAll(t, c, `{"type":"system","subtype":"thinking_tokens","estimated_tokens":50}`)
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.Thinking}, kinds(evs))
}

func TestAForgottenTurnOpensAgain(t *testing.T) {
	t.Parallel()
	c := &codec{}
	send(t, c)
	decodeAll(t, c, `{"type":"system","subtype":"init"}`)
	c.ForgetTurn()
	assert.False(t, c.inTurn)
	evs := decodeAll(t, c, `{"type":"assistant","message":{"content":[{"type":"text","text":"a"}]}}`)
	assert.Equal(t, 1, starts(evs))
}

func TestAnAPIKeysCostIsNotAnEstimate(t *testing.T) {
	t.Parallel()
	c := &codec{}
	send(t, c)
	evs := decodeAll(t, c,
		`{"type":"system","subtype":"init","apiKeySource":"ANTHROPIC_API_KEY"}`,
		`{"type":"result","subtype":"success","total_cost_usd":0.01}`,
	)
	require.Equal(t, harness.UsageReport, evs[1].Kind)
	assert.False(t, evs[1].Usage.CostEstimated)
}

func TestControlResponsesDontStartATurn(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{}, `{"type":"control_response","response":{"subtype":"success"}}`)
	assert.Empty(t, evs)
}

func wire(buf *bytes.Buffer) *rpcdriver.Wire { return rpcdriver.NewWire(buf) }

func TestSendAndInterruptEncoding(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	c := &codec{}
	require.NoError(t, c.Send(t.Context(), wire(&buf), &harness.Message{Text: "yield", MidTurnOnly: true}, true))
	assert.Empty(t, buf.String())
	require.NoError(t, c.Send(context.Background(), wire(&buf), &harness.Message{Text: "hello"}, false))
	require.NoError(t, c.Interrupt(context.Background(), wire(&buf)))
	require.NoError(t, c.Interrupt(context.Background(), wire(&buf)))

	dec := json.NewDecoder(&buf)
	var user, i1, i2 map[string]any
	require.NoError(t, dec.Decode(&user))
	require.NoError(t, dec.Decode(&i1))
	require.NoError(t, dec.Decode(&i2))
	assert.Equal(t, "user", user["type"])
	assert.Equal(t, "hello", user["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])
	assert.Equal(t, "control_request", i1["type"])
	assert.Equal(t, "interrupt", i1["request"].(map[string]any)["subtype"])
	assert.NotEqual(t, i1["request_id"], i2["request_id"], "each request has its own id")
}

// lines is Open's next over recorded stdout; running out is the harness
// exiting.
func lines(t *testing.T, fixtures ...string) func(context.Context) ([]byte, error) {
	t.Helper()
	var ls [][]byte
	for _, f := range fixtures {
		data, err := os.ReadFile(filepath.Join("testdata", f))
		require.NoError(t, err)
		ls = append(ls, bytes.Split(bytes.TrimSpace(data), []byte("\n"))...)
	}
	return func(context.Context) ([]byte, error) {
		if len(ls) == 0 {
			return nil, errors.New("the harness exited during the handshake")
		}
		l := ls[0]
		ls = ls[1:]
		return l, nil
	}
}

func TestOpen(t *testing.T) {
	t.Parallel()
	t.Run("initialize is the handshake", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		id, err := (&codec{id: "abc"}).Open(context.Background(), wire(&buf), lines(t, "initialize.jsonl"))
		require.NoError(t, err)
		assert.Equal(t, "abc", id)
		var req map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &req))
		assert.Equal(t, map[string]any{"type": "control_request", "request_id": handshakeID, "request": map[string]any{"subtype": "initialize"}}, req)
	})
	for _, version := range []string{"2.1.332", "2.1.346"} {
		t.Run("a resume of a session Claude Code "+version+" can't find is gone", func(t *testing.T) {
			t.Parallel()
			_, err := (&codec{id: "abc"}).Open(context.Background(), wire(&bytes.Buffer{}), lines(t, "resume_not_found_"+version+".jsonl"))
			assert.ErrorIs(t, err, ErrNoSession)
			assert.ErrorIs(t, err, harness.ErrConversationGone)
		})
	}
	t.Run("only initialize's own answer ends the handshake", func(t *testing.T) {
		t.Parallel()
		ls := [][]byte{
			[]byte("not json"),
			[]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"another"}}`),
			[]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + handshakeID + `"}}`),
		}
		next := func(context.Context) ([]byte, error) {
			l := ls[0]
			ls = ls[1:]
			return l, nil
		}
		id, err := (&codec{id: "abc"}).Open(context.Background(), wire(&bytes.Buffer{}), next)
		require.NoError(t, err)
		assert.Equal(t, "abc", id)
		assert.Empty(t, ls)
	})
	t.Run("another start-up failure says why, and isn't gone", func(t *testing.T) {
		t.Parallel()
		next := func(context.Context) ([]byte, error) {
			return []byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["boom"]}`), nil
		}
		_, err := (&codec{}).Open(context.Background(), wire(&bytes.Buffer{}), next)
		assert.ErrorContains(t, err, "boom")
		assert.NotErrorIs(t, err, harness.ErrConversationGone)
	})
	t.Run("a refused initialize is an error", func(t *testing.T) {
		t.Parallel()
		next := func(context.Context) ([]byte, error) {
			return []byte(`{"type":"control_response","response":{"subtype":"error","request_id":"` + handshakeID + `","error":"nope"}}`), nil
		}
		_, err := (&codec{}).Open(context.Background(), wire(&bytes.Buffer{}), next)
		assert.ErrorContains(t, err, "nope")
	})
	t.Run("a failed write is an error", func(t *testing.T) {
		t.Parallel()
		_, err := (&codec{}).Open(context.Background(), rpcdriver.NewWire(failingWriter{}), lines(t))
		assert.ErrorContains(t, err, "stdin closed")
	})
	t.Run("an exit during the handshake is an error", func(t *testing.T) {
		t.Parallel()
		_, err := (&codec{}).Open(context.Background(), wire(&bytes.Buffer{}), lines(t))
		assert.ErrorContains(t, err, "exited")
	})
}

func TestCommonFlags(t *testing.T) {
	t.Parallel()
	h := &Harness{}
	none, err := h.common(&harness.Workspace{})
	require.NoError(t, err)
	assert.Empty(t, none)
	all, err := h.common(&harness.Workspace{Permissive: true, Model: "opus", Effort: "high", Briefing: "brief", ExtraDirs: []string{"/ws/t1-lib"}})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"--dangerously-skip-permissions", "--model", "opus", "--effort", "high",
		"--append-system-prompt", "brief", "--add-dir", "/ws/t1-lib",
	}, all)
}

// The briefing goes by file where there is one: on argv it is visible to
// every user in /proc, and Linux refuses one argument over 128KiB.
func TestTheBriefingGoesByFile(t *testing.T) {
	t.Parallel()
	h := &Harness{}
	brief := filepath.Join(t.TempDir(), "briefing.md")
	require.NoError(t, os.WriteFile(brief, []byte("brief"), 0o600))
	args, err := h.common(&harness.Workspace{Briefing: "brief", BriefingFile: brief})
	require.NoError(t, err)
	assert.Equal(t, []string{"--append-system-prompt-file", brief}, args)

	args, err = h.common(&harness.Workspace{Briefing: "brief", BriefingFile: brief + ".gone"})
	require.NoError(t, err)
	assert.Equal(t, []string{"--append-system-prompt", "brief"}, args, "no file: the text, as before")

	_, err = h.common(&harness.Workspace{Briefing: strings.Repeat("x", 128<<10)})
	assert.ErrorContains(t, err, "too long", "refused here, not as E2BIG from exec")
}

func TestThePreToolHookGoesInThroughSessionSettings(t *testing.T) {
	t.Parallel()
	h := &Harness{PreToolHook: []string{"/opt/slop bot/slop-bot", "hook", "pre-tool"}}
	args, err := h.common(&harness.Workspace{})
	require.NoError(t, err)
	require.Len(t, args, 2)
	assert.Equal(t, "--settings", args[0])
	var settings struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal([]byte(args[1]), &settings))
	pre := settings.Hooks["PreToolUse"]
	require.Len(t, pre, 1)
	assert.Equal(t, "Bash|mcp__.*", pre[0].Matcher)
	require.Len(t, pre[0].Hooks, 1)
	assert.Equal(t, "command", pre[0].Hooks[0].Type)
	assert.Equal(t, "'/opt/slop bot/slop-bot' hook pre-tool", pre[0].Hooks[0].Command, "quoted for the shell Claude Code runs it with")
	assert.Positive(t, pre[0].Hooks[0].Timeout)
}

func TestEnvDisablesBackgroundTasksAndKeepsAPIKeysOut(t *testing.T) {
	t.Parallel()
	h := &Harness{Environ: func() []string { return []string{"PATH=/bin", "ANTHROPIC_API_KEY=placeholder", "OPENAI_API_KEY=other"} }}
	env := h.env(&harness.Workspace{Env: map[string]string{"SLOP_BOT_AGENT_TOKEN": "tok"}})
	assert.Contains(t, env, "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1")
	assert.Contains(t, env, "SLOP_BOT_AGENT_TOKEN=tok")
	assert.NotContains(t, env, "ANTHROPIC_API_KEY=placeholder", "an API key would silently switch billing off the subscription")
	opted := h.env(&harness.Workspace{APIKeyOptIn: true})
	assert.Contains(t, opted, "ANTHROPIC_API_KEY=placeholder")
	assert.NotContains(t, opted, "OPENAI_API_KEY=other", "opting in lets only Claude Code's own keys through")
}

func TestAssistantAndToolResultRecords(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{},
		`{"type":"assistant","message":{"content":[{"type":"thinking"},{"type":"text","text":"a"},{"type":"tool_use","name":"Read"}]}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"ignored"},{"type":"tool_result"}]}}`,
	)
	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.Text, harness.ToolStarted, harness.ToolEnded}, kinds(evs))
	assert.Equal(t, "Read", evs[2].Tool)
}

func TestARateLimitWithoutInfoReportsNothing(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{}, `{"type":"rate_limit_event"}`)
	assert.Empty(t, evs, "nor does it open a turn")
}

func TestMalformedLinesAreErrors(t *testing.T) {
	t.Parallel()
	_, err := (&codec{}).Decode([]byte(`{not json`), nil)
	assert.Error(t, err)
}

func TestWriteJSONReportsEncodingFailures(t *testing.T) {
	t.Parallel()
	assert.Error(t, rpcdriver.WriteJSON(nil, make(chan int), nil))
}

func TestAResultResetsTheTurn(t *testing.T) {
	t.Parallel()
	c := &codec{}
	send(t, c)
	decodeAll(t, c, `{"type":"system","subtype":"init"}`)
	assert.True(t, c.inTurn)
	decodeAll(t, c, `{"type":"result","subtype":"success"}`)
	assert.False(t, c.inTurn)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stdin closed") }

func TestTurnFailureCause(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{}, `{"type":"assistant","error":"invalid_request"}`, `{"type":"result","is_error":true,"terminal_reason":"prompt_too_long"}`)
	assert.Equal(t, harness.FailureContext, evs[len(evs)-1].Cause)
	for _, tc := range []struct {
		record, text string
		cause        harness.FailureCause
	}{
		{`{"type":"assistant","error":"rate_limit"}`, "API Error", harness.FailureLimit},
		{`{"type":"assistant","error":"authentication_failed"}`, "You've hit your limit", ""},
		{`{"type":"system","subtype":"init"}`, "Prompt is too long", harness.FailureContext},
		{`{"type":"system","subtype":"init"}`, "You’ve hit your limit · resets 6pm", harness.FailureLimit},
		{`{"type":"system","subtype":"init"}`, "You've hit your weekly limit", harness.FailureLimit},
		{`{"type":"system","subtype":"init"}`, "Tool reported a usage limit", ""},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1795840800,"rateLimitType":"five_hour"}}`, "rejected", harness.FailureLimit},
	} {
		c := &codec{}
		evs := decodeAll(t, c, tc.record, `{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"`+tc.text+`"}`)
		last := evs[len(evs)-1]
		assert.Equal(t, tc.cause, last.Cause, tc.text)
		if tc.text == "rejected" {
			assert.Equal(t, &harness.Limit{Window: "five_hour", UsedPercent: 100, ResetsAt: time.Unix(1795840800, 0).UTC()}, last.Limit)
		}
		evs = decodeAll(t, c, `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["unrelated"]}`)
		assert.Empty(t, evs[len(evs)-1].Cause)
	}
}

func TestPriorRejectionDoesNotOverrideAnotherFailure(t *testing.T) {
	t.Parallel()
	for _, next := range []string{
		`{"type":"assistant","error":"authentication_failed"}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"}}`,
	} {
		evs := decodeAll(t, &codec{}, `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`, next,
			`{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","result":"unrelated"}`)
		assert.Empty(t, evs[len(evs)-1].Cause, next)
	}
}

func TestRejectionCombinesWindowWithResetFromResult(t *testing.T) {
	t.Parallel()
	evs := decodeAll(t, &codec{},
		`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour"}}`,
		`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your session limit · resets 6pm"}`)
	last := evs[len(evs)-1]
	require.NotNil(t, last.Limit)
	assert.Equal(t, "five_hour", last.Limit.Window)
	assert.Equal(t, 18, last.Limit.ResetsAt.Local().Hour())
	assert.True(t, evs[len(evs)-3].Limit.ResetsAt.IsZero(), "previously published events remain immutable")
}

func TestSpecificResultFailureOutranksLimitText(t *testing.T) {
	t.Parallel()
	for _, result := range []string{
		`{"type":"result","subtype":"error_max_turns","is_error":true,"result":"You've hit your limit"}`,
		`{"type":"result","terminal_reason":"max_turns","is_error":true,"result":"You've hit your limit"}`,
	} {
		evs := decodeAll(t, &codec{}, result)
		assert.Empty(t, evs[len(evs)-1].Cause)
	}
}

func TestNativeImageInput(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	c := &codec{}
	msg := &harness.Message{Text: "check", Files: []harness.File{
		{FileRef: harness.FileRef{Delivery: harness.Native}, MediaType: "image/png", Data: []byte("pixels")},
		{FileRef: harness.FileRef{Delivery: harness.Staged}, Path: "ignored"},
	}}
	require.NoError(t, c.Send(t.Context(), rpcdriver.NewWire(&buf), msg, true))
	require.Contains(t, buf.String(), "cGl4ZWxz")
	require.Contains(t, buf.String(), "image/png")
	require.NotContains(t, buf.String(), "ignored")
}

// What Claude Code 2.1.356 wrote for each kind of API failure, against
// local endpoints (testdata/README.md).
func TestRecordedAPIFailures(t *testing.T) {
	t.Parallel()
	network := map[string]bool{
		"dns": true, "refused": true, "reset": true, "cut mid-reply": true, "timeout": true, "500": true, "503": true, "529 overloaded": true,
	}
	limit := map[string]bool{"429": true}
	f, err := os.Open("testdata/api_failures.jsonl")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	seen := 0
	for d := json.NewDecoder(f); d.More(); seen++ {
		var c struct {
			Case    string            `json:"case"`
			Records []json.RawMessage `json:"records"`
		}
		require.NoError(t, d.Decode(&c))
		lines := make([]string, len(c.Records))
		for i, r := range c.Records {
			lines[i] = string(r)
		}
		evs := decodeAll(t, &codec{}, lines...)
		last := evs[len(evs)-1]
		assert.Equal(t, harness.TurnFailed, last.Outcome, c.Case)
		assert.Equal(t, network[c.Case], last.Cause == harness.FailureNetwork, "%s: %q", c.Case, last.Cause)
		assert.Equal(t, limit[c.Case], last.Cause == harness.FailureLimit, "%s: %q", c.Case, last.Cause)
	}
	assert.Equal(t, 15, seen)
}

// uuids are what the user records written to buf were sent with.
func uuids(t *testing.T, buf *bytes.Buffer) []string {
	t.Helper()
	var out []string
	for dec := json.NewDecoder(buf); dec.More(); {
		var r userRecord
		require.NoError(t, dec.Decode(&r))
		out = append(out, r.UUID)
	}
	return out
}

func lifecycle(uuid, state string) string {
	return `{"type":"command_lifecycle","command_uuid":"` + uuid + `","state":"` + state + `"}`
}

func TestItTellsWhenAMessageWasRead(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	c := &codec{unread: map[string]*harness.Message{}}
	first, second, late := &harness.Message{Text: "one"}, &harness.Message{Text: "two"}, &harness.Message{Text: "three"}
	for _, m := range []*harness.Message{first, second, late} {
		require.NoError(t, c.Send(t.Context(), wire(&buf), m, false))
	}
	ids := uuids(t, &buf)
	evs := decodeAll(t, c,
		lifecycle(ids[0], "queued"), lifecycle(ids[0], "started"), `{"type":"system","subtype":"init"}`,
		lifecycle(ids[1], "queued"), lifecycle(ids[2], "queued"), lifecycle("another", "started"),
		lifecycle(ids[1], "started"), lifecycle(ids[1], "started"), lifecycle(ids[1], "completed"),
		`{"type":"result","subtype":"success"}`, lifecycle(ids[0], "completed"),
		// Left over, it begins a turn of its own.
		lifecycle(ids[2], "started"), `{"type":"system","subtype":"init"}`)
	assert.Equal(t, []harness.EventKind{
		harness.MessageRead, harness.TurnStarted, harness.MessageRead, harness.UsageReport, harness.TurnEnded,
		harness.MessageRead, harness.TurnStarted,
	}, kinds(evs))
	assert.Same(t, first, evs[0].Message)
	assert.Same(t, second, evs[2].Message)
	assert.Same(t, late, evs[5].Message)
}

// A ticket's agent doesn't ask, and is run exactly as before there was
// anything to ask for: the same input, and no more events.
func TestNothingChangesForWhoDoesNotAskWhatWasRead(t *testing.T) {
	t.Parallel()
	c := (&Harness{}).codec("id", &harness.Workspace{})
	var buf bytes.Buffer
	require.NoError(t, c.Send(t.Context(), wire(&buf), &harness.Message{Text: "hello"}, false))
	require.NoError(t, c.Send(t.Context(), wire(&buf), &harness.Message{Text: "and more"}, true))
	assert.Equal(t, `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`+"\n"+
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"and more"}]}}`+"\n", buf.String())
	assert.Empty(t, decodeAll(t, c, lifecycle("", "started"), lifecycle("another", "started")))
	assert.NotNil(t, (&Harness{}).codec("id", &harness.Workspace{TellRead: true}).unread)
}
