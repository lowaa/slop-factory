package testwait

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangEnv has TestHangs hang, in a child run of this binary.
const hangEnv = "TESTWAIT_HANG"

// hangs are tests that really hang, each on one of the package's waits.
var hangs = map[string]func(*testing.T){
	"context": func(t *testing.T) {
		<-Context(t, "a signal nobody sends").Done()
		t.Error("the step failed")
	},
	"within": func(t *testing.T) {
		require.NoError(t, wait(ContextWithin(t, time.Millisecond, "a signal nobody sends")))
	},
	"step": func(t *testing.T) { require.NoError(t, wait(Step(t, "a signal nobody sends"))) },
	// What the code under test derives from it still says so.
	"derived": func(t *testing.T) {
		ctx, cancel := context.WithCancel(Step(t, "a signal nobody sends"))
		defer cancel()
		require.NoError(t, wait(ctx))
	},
	"until": func(t *testing.T) { Until(t, "a signal nobody sends", func() bool { return false }) },
	"recv":  func(t *testing.T) { Recv(t, "a signal nobody sends", make(chan int)) },
	"do":    func(t *testing.T) { Do(t, "a signal nobody sends", func() { select {} }) },
}

func wait(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestHangs(t *testing.T) {
	hang := hangs[os.Getenv(hangEnv)]
	if hang == nil {
		t.Skip("run by TestAHangFailsSayingWhatItWaitedFor")
	}
	longest = 50 * time.Millisecond
	hang(t)
}

// A hang fails its own test, naming the wait.
func TestAHangFailsSayingWhatItWaitedFor(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	require.NoError(t, err)
	for name := range hangs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// #nosec G204 -- this test's own binary
			cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestHangs$")
			cmd.Env = append(os.Environ(), hangEnv+"="+name, "SLOP_BOT_MUTATION=")
			out, err := cmd.CombinedOutput()
			require.Error(t, err)
			assert.Contains(t, string(out), "waiting for a signal nobody sends")
			assert.Contains(t, string(out), "--- FAIL: TestHangs")
		})
	}
}

// deadlined is a test whose binary ends in left.
type deadlined struct {
	testing.TB
	left time.Duration
}

func (d deadlined) Deadline() (time.Time, bool) { return time.Now().Add(d.left), d.left > 0 }

func TestLimitEndsBeforeTheBinarysDeadline(t *testing.T) {
	t.Setenv("SLOP_BOT_MUTATION", "")
	assert.Equal(t, Limit, limit(deadlined{TB: t}, Limit), "no -timeout")
	assert.Equal(t, Limit, limit(deadlined{t, time.Hour}, Limit))
	assert.InDelta(t, 90*time.Second, limit(deadlined{t, 100 * time.Second}, Limit), float64(time.Second))
	t.Setenv("SLOP_BOT_MUTATION", "1")
	assert.Equal(t, mutationLimit, limit(deadlined{t, time.Hour}, Limit))
}

func TestAWaitThatIsMetReturns(t *testing.T) {
	t.Parallel()
	ctx := Context(t, "nothing")
	require.NoError(t, ctx.Err())
	child, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, child.Err(), context.Canceled)

	looks := 0
	Until(t, "the third look", func() bool { looks++; return looks == 3 })
	assert.Equal(t, 3, looks)

	ch := make(chan int, 1)
	ch <- 7
	v, open := Recv(t, "a value", ch)
	assert.True(t, open)
	assert.Equal(t, 7, v)
	close(ch)
	_, open = Recv(t, "the close", ch)
	assert.False(t, open)

	assert.True(t, Do(t, "a return", func() {}))
}

// The error is a deadline's to everything that asks.
func TestGivingUpIsADeadline(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("calling: %w", &gaveUpError{bound: time.Second, what: "an answer"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualError(t, err, "calling: testwait: gave up after 1s waiting for an answer")
	assert.True(t, os.IsTimeout(&gaveUpError{}))
}

// Its error once it has ended says how: the test's end, or the limit.
func TestAnEndedContextSaysHowItEnded(t *testing.T) {
	t.Parallel()
	var ended context.Context
	t.Run("a test", func(t *testing.T) { ended = Context(t, "its steps") })
	require.ErrorIs(t, wait(ended), context.Canceled)

	err := wait(within(t, time.Millisecond, "an answer"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "waiting for an answer")
}
