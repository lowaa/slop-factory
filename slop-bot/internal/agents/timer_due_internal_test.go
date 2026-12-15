package agents

import (
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
)

// A held delivery's retry is due a fixed time after the delivery saw it
// held, however late the actor arms it: a clock moved past that time in
// between has it due at once, not a whole retry later.
func TestATimerArmedAfterItsTimeIsDueAtOnce(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(t0Park)
	a := idleAgent("a1", time.Time{})
	m := bareManager(t, 1)
	m.opts.Clock = clk
	a.runBy(m)
	at := t0Park.Add(heldRetry)

	clk.Advance(heldRetry)
	select {
	case <-a.timerDue(agentfsm.StartTimer{Name: agentfsm.TimerRedeliver, At: at}):
	default:
		t.Fatal("not due at once")
	}

	early := a.timerDue(agentfsm.StartTimer{Name: agentfsm.TimerRedeliver, At: clk.Now().Add(heldRetry)})
	select {
	case <-early:
		t.Fatal("due before its time")
	default:
	}
	clk.Advance(heldRetry)
	assert.NotZero(t, <-early)
}
