package agents_test

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/adapter"
	"github.com/lowaa/slop-factory/harness/pi"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These drive the real pi harness against a tiny fake pi process that can
// stop answering prompts, so the codec's timeout, the process exit it causes
// and slop-bot's recovery of the agent are all exercised together.

const fakePiTimeout = time.Second

const fakePiScript = `#!/bin/sh
dir="$FAKE_PI_DIR"
mode="$FAKE_PI_MODE"
starts="$dir/starts"
n=0
[ -f "$starts" ] && n=$(cat "$starts")
n=$((n + 1))
printf '%s\n' "$n" > "$starts"
printf '%s\n' "$$" > "$dir/pid-$n"
session=""
while [ $# -gt 0 ]; do
  case "$1" in
    --session-id) shift; session="$1" ;;
    --version) printf '0.60.0\n'; exit 0 ;;
  esac
  shift
done
count_file="$dir/count-$session"
count=0
[ -f "$count_file" ] && count=$(cat "$count_file")
seen=0
while IFS= read -r line; do
  type=$(printf '%s\n' "$line" | sed -n 's/.*"type":"\([^"]*\)".*/\1/p')
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  case "$type" in
    get_state)
      printf '{"id":"%s","type":"response","command":"get_state","success":true,"data":{"sessionId":"%s","messageCount":%s,"model":{"provider":"fake","id":"fake"}}}\n' "$id" "$session" "$count"
      ;;
    prompt)
      seen=$((seen + 1))
      count=$((count + 1))
      printf '%s\n' "$count" > "$count_file"
      printf '%s\n' "$line" >> "$dir/log-$n"
      answer=1
      case "$mode" in
        never) answer=0 ;;
        after-kickoff) [ "$n" -gt 1 ] || answer=0 ;;
        after-first) { [ "$n" -gt 1 ] || [ "$seen" -eq 1 ]; } || answer=0 ;;
      esac
      if [ "$answer" = "1" ]; then
        printf '{"id":"%s","type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}\n' "$id"
        printf '{"type":"agent_start"}\n'
        if [ "$mode" = "after-first" ] && [ "$n" -eq 1 ]; then
          : # the run stays open for the message that comes next
        else
          printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}\n'
          printf '{"type":"agent_settled","aborted":false}\n'
          printf 'settled\n' > "$dir/settled-$n"
        fi
      fi
      ;;
  esac
done
`

type fakePi struct {
	dir  string
	path string
	mode string
}

func newFakePi(t *testing.T, mode string) *fakePi {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "pi")
	require.NoError(t, os.WriteFile(path, []byte(fakePiScript), 0o755))
	return &fakePi{dir: dir, path: path, mode: mode}
}

func (p *fakePi) piHarness(clk clock.Clock) *pi.Harness {
	return &pi.Harness{
		Base: adapter.Base{
			Binary: p.path,
			Environ: func() []string {
				return append(os.Environ(), "FAKE_PI_DIR="+p.dir, "FAKE_PI_MODE="+p.mode)
			},
			Logger: slog.New(slog.DiscardHandler),
			Clock:  clk,
		},
		PromptTimeout: fakePiTimeout,
	}
}

func (p *fakePi) log(n int) string {
	b, _ := os.ReadFile(filepath.Join(p.dir, fmt.Sprintf("log-%d", n)))
	return string(b)
}

func (p *fakePi) starts() int {
	var n int
	b, _ := os.ReadFile(filepath.Join(p.dir, "starts"))
	_, _ = fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &n)
	return n
}

func (p *fakePi) awaitPrompt(t *testing.T, n int, want string) string {
	t.Helper()
	testwait.Until(t, fmt.Sprintf("fake pi process %d to receive %q", n, want), func() bool {
		return strings.Contains(p.log(n), want)
	})
	return p.log(n)
}

func (p *fakePi) pid(t *testing.T, n int) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.dir, fmt.Sprintf("pid-%d", n)))
	require.NoError(t, err)
	var pid int
	_, err = fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &pid)
	require.NoError(t, err)
	return pid
}

func (p *fakePi) awaitGone(t *testing.T, n int) {
	t.Helper()
	pid := p.pid(t, n)
	testwait.Until(t, fmt.Sprintf("fake pi process %d to exit", n), func() bool {
		return os.Getpid() != pid && syscall.Kill(pid, 0) == syscall.ESRCH
	})
}

func (p *fakePi) awaitStart(t *testing.T, n int) {
	t.Helper()
	testwait.Until(t, fmt.Sprintf("fake pi process %d to start", n), func() bool {
		return p.starts() >= n
	})
}

func (p *fakePi) awaitSettled(t *testing.T, n int) {
	t.Helper()
	testwait.Until(t, fmt.Sprintf("fake pi process %d's turn to settle", n), func() bool {
		_, err := os.Stat(filepath.Join(p.dir, fmt.Sprintf("settled-%d", n)))
		return err == nil
	})
}

// A kick-off that pi never answers kills the stuck process, recovery starts
// a new one in the same conversation, and the kick-off is sent once to it.
func TestAPiKickOffThatIsNeverAnsweredIsRecovered(t *testing.T) {
	t.Parallel()
	fp := newFakePi(t, "after-kickoff")
	f := newFixture(t, "default_harness: pi\nharnesses: {pi: {}}\n")
	f.extra = map[string]harness.AIHarness{pi.Name: fp.piHarness(f.clock)}

	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Agent.Harness = pi.Name })
	first := fp.awaitPrompt(t, 1, "assigned ticket")
	assert.Contains(t, first, `"type":"prompt"`)
	f.clock.Advance(fakePiTimeout)

	fp.awaitGone(t, 1)
	fp.awaitStart(t, 2)
	second := fp.awaitPrompt(t, 2, "assigned ticket")
	assert.Equal(t, 1, strings.Count(second, `"type":"prompt"`), "the new session gets one kick-off")
	a := f.agentFor(tk.ID)
	told := f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Agent == a.ID })
	assert.Contains(t, payloadOf[api.UserToldPayload](t, told).Body, "did not answer")
	f.await(agents.EventResumed, func(e *state.Event) bool { return e.Agent == a.ID })
	fp.awaitSettled(t, 2)
	settled := fp.log(2)
	assert.Equal(t, 1, strings.Count(settled, `"type":"prompt"`), "still one kick-off after the recovered session settles")
}

// An unanswered message to a running agent kills its process too, and the
// message reaches the recovered session instead of being lost.
func TestAnUnansweredMessageToARunningPiReachesTheRecoveredSession(t *testing.T) {
	t.Parallel()
	fp := newFakePi(t, "after-first")
	f := newFixture(t, "default_harness: pi\nharnesses: {pi: {}}\n")
	f.extra = map[string]harness.AIHarness{pi.Name: fp.piHarness(f.clock)}

	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Agent.Harness = pi.Name })
	fp.awaitPrompt(t, 1, "assigned ticket")
	f.await(agents.EventState, toState(state.StateRefining))
	a := f.agentFor(tk.ID)

	f.tell(a.ID, "keep this message")
	fp.awaitPrompt(t, 1, "keep this message")
	f.clock.Advance(fakePiTimeout)

	fp.awaitStart(t, 2)
	fp.awaitPrompt(t, 2, "keep this message")
	f.await(agents.EventResumed, func(e *state.Event) bool { return e.Agent == a.ID })
	fp.awaitSettled(t, 2)
	second := fp.log(2)
	assert.Equal(t, 1, strings.Count(second, "keep this message"), "the unanswered message is sent once")
}

// pi never answering any prompt hits the recovery limit, releases the agent
// and tells the user.
func TestAPiThatNeverAnswersIsGivenUpOnAndTheUserIsTold(t *testing.T) {
	t.Parallel()
	fp := newFakePi(t, "never")
	f := newFixture(t, "default_harness: pi\nharnesses: {pi: {}}\n")
	f.extra = map[string]harness.AIHarness{pi.Name: fp.piHarness(f.clock)}

	tk := f.file("t", func(nt *tickets.NewTicket) { nt.Agent.Harness = pi.Name })
	for n := 1; n <= 4; n++ {
		fp.awaitStart(t, n)
		fp.awaitPrompt(t, n, "assigned ticket")
		f.clock.Advance(fakePiTimeout)
		if n < 4 {
			f.awaitExcept(agents.EventState, toState(state.StateCrashed), ofType("", agents.EventReleased))
		}
	}
	released := f.await(agents.EventReleased, func(e *state.Event) bool { return e.Ticket == tk.ID })
	assert.Contains(t, reason(released), "died 4 times")
	told := f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Ticket == "" && len(e.Payload) > 0 })
	body := payloadOf[api.UserToldPayload](t, told).Body
	assert.Contains(t, body, "died 4 times", "the user is told why it stopped")
	assert.Equal(t, tickets.StatusMisconfigured, f.ticket(tk.ID).Status)
}
