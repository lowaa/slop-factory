package claudecode

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// fakeClaudeEnv makes the test binary act as a minimal `claude -p` speaking
// stream-json, so Start's argv, environment and hand-over are tested without
// the real CLI.
const fakeClaudeEnv = "SLOP_BOT_TEST_FAKE_CLAUDE"

func TestMain(m *testing.M) {
	if os.Getenv(fakeClaudeEnv) == "1" {
		os.Exit(fakeClaude(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeClaude answers the handshake, then each user record with a turn whose
// reply carries its own argv and the background-task variable, and exits 0
// when stdin closes. Resuming missingID fails as Claude Code does.
func fakeClaude(args []string) int {
	out := json.NewEncoder(os.Stdout)
	if slices.Contains(args, missingID) {
		_, _ = os.Stdout.Write(resumeNotFound)
		return 1
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"control_request"`) {
			_, _ = os.Stdout.Write(initialized)
			continue
		}
		_ = out.Encode(map[string]any{"type": "system", "subtype": "init", "apiKeySource": "none"})
		if command, ok := strings.CutPrefix(userText(sc.Text()), askPrefix); ok {
			askPermission(out, sc, command)
			continue
		}
		_ = out.Encode(map[string]any{"type": "assistant", "message": map[string]any{
			"content": []map[string]string{{"type": "text", "text": strings.Join(args, " ") + "|" + os.Getenv("CLAUDE_CODE_DISABLE_BACKGROUND_TASKS")}},
		}})
		_ = out.Encode(map[string]any{"type": "result", "subtype": "success"})
	}
	return 0
}

// askPrefix has fakeClaude ask permission to run the rest of the message
// with Bash, as Claude Code does mid-turn, and report the answer it got.
const askPrefix = "ASK:"

func userText(line string) string {
	var r struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &r) != nil || len(r.Message.Content) == 0 {
		return ""
	}
	return r.Message.Content[0].Text
}

// askPermission sends a can_use_tool request for command, waits for the
// line that answers it, and ends the turn saying what it was. An interrupt
// withdraws the request, as Claude Code does.
func askPermission(out *json.Encoder, sc *bufio.Scanner, command string) {
	_ = out.Encode(map[string]any{"type": "control_request", "request_id": "perm-1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]string{"command": command},
		"description": "asked by the fake", "tool_use_id": "toolu_fake",
	}})
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, `"interrupt"`) {
			_ = out.Encode(map[string]any{"type": "control_cancel_request", "request_id": "perm-1"})
			_ = out.Encode(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": "aborted_tools"})
			return
		}
		if !strings.Contains(line, `"control_response"`) {
			continue
		}
		_ = out.Encode(map[string]any{"type": "assistant", "message": map[string]any{
			"content": []map[string]string{{"type": "text", "text": "answer: " + line}},
		}})
		_ = out.Encode(map[string]any{"type": "result", "subtype": "success"})
		return
	}
}

// missingID is a session fakeClaude has no record of.
const missingID = "6a1f0c2e-0000-4000-8000-000000000000"

var (
	//go:embed testdata/initialize.jsonl
	initialized []byte
	//go:embed testdata/resume_not_found_2.1.346.jsonl
	resumeNotFound []byte
)

func fakeHarness(t *testing.T) *Harness {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	return &Harness{
		Binary: self, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
		Environ: func() []string { return []string{fakeClaudeEnv + "=1", "GORACE=atexit_sleep_ms=0"} },
	}
}

func next(ctx context.Context, t *testing.T, conv harness.Conversation, kind harness.EventKind) harness.Event {
	t.Helper()
	for {
		select {
		case ev, ok := <-conv.Events():
			require.True(t, ok, "events closed waiting for %s", kind)
			if ev.Kind == kind {
				return ev
			}
		case <-ctx.Done():
			require.FailNow(t, "timed out waiting for "+string(kind))
		}
	}
}

func TestIdentity(t *testing.T) {
	t.Parallel()
	h := &Harness{}
	assert.Equal(t, "claude-code", h.Name())
	assert.Equal(t, "stream-json", h.Driver())
	assert.Equal(t, harness.Capabilities{Files: harness.FileCapabilities{NativeImages: true, ToolFiles: true}, MidTurnSteer: true}, h.Capabilities())
}

func TestStartChoosesASessionIDAndPassesTheFlags(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws := &harness.Workspace{Dir: t.TempDir(), Model: "opus", Env: map[string]string{"X": "y"}}
	conv, err := fakeHarness(t).Start(ctx, ws, nil)
	require.NoError(t, err)
	defer func() { _ = conv.Stop(context.Background(), true) }()
	id := conv.Ref().ID
	assert.NotEmpty(t, id)
	assert.Equal(t, harness.ConversationRef{Harness: Name, Driver: Driver, ID: id}, conv.Ref())

	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "hi"}))
	reply := next(ctx, t, conv, harness.Text).Text
	assert.Equal(t, "-p --input-format stream-json --output-format stream-json --verbose --permission-prompt-tool stdio --session-id "+id+" --model opus|1", reply,
		"a fresh session names its id, and background tasks are off")
	assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)

	plan, err := conv.AttachPlan(ctx)
	require.NoError(t, err)
	assert.Equal(t, harness.HandOver, plan.Kind)
	assert.Equal(t, []string{"--resume", id, "--model", "opus"}, plan.Command.Args, "the TUI resumes the same conversation with the same flags")
	assert.Equal(t, ws.Dir, plan.Command.Dir)
	assert.Contains(t, plan.Command.Env, "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1")
	assert.Contains(t, plan.Command.Env, "X=y")
	assert.Equal(t, fakeHarness(t).Binary, plan.Command.Path)

	require.NoError(t, conv.Stop(ctx, false))
	assert.Equal(t, 0, next(ctx, t, conv, harness.Exited).ExitCode)
}

func TestResumeReopensTheKnownSession(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conv, err := fakeHarness(t).Start(ctx, &harness.Workspace{Dir: t.TempDir()}, &harness.ConversationRef{Harness: Name, Driver: Driver, ID: "kept-id"})
	require.NoError(t, err)
	defer func() { _ = conv.Stop(context.Background(), true) }()
	assert.Equal(t, "kept-id", conv.Ref().ID)
	require.NoError(t, conv.Send(ctx, &harness.Message{Text: "hi"}))
	assert.Contains(t, next(ctx, t, conv, harness.Text).Text, "--resume kept-id")
}

func TestResumeOfAMissingSessionIsGone(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := fakeHarness(t).Start(ctx, &harness.Workspace{Dir: t.TempDir()}, &harness.ConversationRef{Harness: Name, Driver: Driver, ID: missingID})
	assert.ErrorIs(t, err, harness.ErrConversationGone)
}

func TestStartFailsWhenTheBinaryIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := (&Harness{Environ: func() []string { return nil }}).Start(context.Background(), &harness.Workspace{Dir: t.TempDir()}, nil)
	require.Error(t, err)
}

// startAsking starts a fake session and has it ask permission to run
// command, returning the conversation once the request has come.
func startAsking(ctx context.Context, t *testing.T, command string) (harness.Conversation, harness.Event) {
	t.Helper()
	conv, err := fakeHarness(t).Start(ctx, &harness.Workspace{Dir: t.TempDir()}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	require.NoError(t, conv.Send(ctx, &harness.Message{Text: askPrefix + command}))
	return conv, next(ctx, t, conv, harness.PermissionAsked)
}

func TestAPermissionAnswerReachesClaudeCodeByItsRequestID(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]*harness.PermissionAnswer{
		"allow": {ID: "perm-1", Allow: true},
		"deny":  {ID: "perm-1", Reason: "use make clean"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			conv, asked := startAsking(ctx, t, "rm -rf build")
			assert.Equal(t, "perm-1", asked.Permission.ID)
			assert.JSONEq(t, `{"command":"rm -rf build"}`, string(asked.Permission.Input))

			p, ok := conv.(harness.Permitter)
			require.True(t, ok)
			require.ErrorIs(t, p.AnswerPermission(ctx, &harness.PermissionAnswer{ID: "perm-2", Allow: true}), harness.ErrNoRequest,
				"another request's answer is refused")
			require.NoError(t, p.AnswerPermission(ctx, answer))
			closed := next(ctx, t, conv, harness.PermissionClosed)
			assert.Equal(t, "perm-1", closed.Permission.ID)
			reply := next(ctx, t, conv, harness.Text).Text
			assert.Contains(t, reply, `"request_id":"perm-1"`)
			if answer.Allow {
				assert.Contains(t, reply, `"behavior":"allow","updatedInput":{"command":"rm -rf build"}`)
			} else {
				assert.Contains(t, reply, `"behavior":"deny","message":"The user denied this tool call: use make clean"`)
			}
			assert.Equal(t, harness.TurnCompleted, next(ctx, t, conv, harness.TurnEnded).Outcome)
			require.ErrorIs(t, p.AnswerPermission(ctx, answer), harness.ErrNoRequest, "a repeated answer is refused")
		})
	}
}

func TestAnInterruptWithdrawsAPendingRequest(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conv, _ := startAsking(ctx, t, "touch x")
	require.NoError(t, conv.Interrupt(ctx))
	closed := next(ctx, t, conv, harness.PermissionClosed)
	assert.Equal(t, withdrawn, closed.Text)
	assert.Equal(t, harness.TurnInterrupted, next(ctx, t, conv, harness.TurnEnded).Outcome)
	require.ErrorIs(t, conv.(harness.Permitter).AnswerPermission(ctx, &harness.PermissionAnswer{ID: "perm-1", Allow: true}),
		harness.ErrNoRequest, "nothing approves late")
}

func TestAStopDeniesAPendingRequestFirst(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conv, _ := startAsking(ctx, t, "touch x")
	// A graceful stop waits for the turn to settle: the denial is what lets it.
	require.NoError(t, conv.Stop(ctx, false))
	var kinds []harness.EventKind
	var reply string
	for ev := range conv.Events() {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == harness.Text {
			reply = ev.Text
		}
	}
	assert.Equal(t, []harness.EventKind{harness.PermissionClosed, harness.Text, harness.UsageReport, harness.TurnEnded, harness.Exited}, kinds)
	assert.Contains(t, reply, `"behavior":"deny","message":"slop-bot stopped this session before anyone answered"`)
}
