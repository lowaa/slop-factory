package agentfsm

import (
	"errors"
	"fmt"
	"testing"

	"github.com/lowaa/go-fsm"
	"github.com/stretchr/testify/require"
)

// invariants are what must hold after every event the move exploration
// fires (exploreMoves), beyond its being handled: before and from are the
// context and the configuration the event met.
func invariants(def *Definition, before *agentCtx, from *fsm.Snapshot[State], m *machine, ev Event, effects []Effect) error {
	c := m.Context()
	switch {
	case m.Is(Ended) && convUp(c):
		return errors.New("ended with a conversation armed")
	case m.Is(Turning) && !convUp(c):
		return errors.New("in a turn with no conversation")
	case m.Is(Ended) && (m.Is(Parked) || m.Is(Parking)):
		return errors.New("ended and still parked")
	}
	if _, ok := ev.(Resume); ok && (m.Is(Draining) || m.Is(Ending)) && has[ResumeConv](effects) {
		return errors.New("resumed into a stop")
	}
	for _, d := range effectsOf[Deliver](effects) {
		if !c.Gens.Current(GenConv, d.Gen) {
			return fmt.Errorf("a delivery for conversation %d, not the running one", d.Gen)
		}
	}
	if err := callsAnswered(before, c, ev, effects); err != nil {
		return err
	}
	return heldStaysPut(def, from, m, ev)
}

// callsAnswered fails a call the machine deferred that an event dropped
// without answering: its caller would wait for ever. A caller that gave up
// (AttachAbandoned) waits for nothing.
func callsAnswered(before, after *agentCtx, ev Event, effects []Effect) error {
	replied := map[CallID]bool{}
	if a, ok := ev.(AttachAbandoned); ok {
		replied[a.Call] = true
	}
	for _, r := range effectsOf[Reply](effects) {
		replied[r.Call] = true
	}
	for _, p := range []struct{ was, is CallID }{
		{before.Pending.Attach, after.Pending.Attach}, {before.Pending.HandBack, after.Pending.HandBack},
	} {
		if p.was != 0 && p.was != p.is && !replied[p.was] {
			return fmt.Errorf("deferred call %d dropped unanswered", p.was)
		}
	}
	return nil
}

// heldStaysPut fails a delivery outcome that moved an agent a person held
// or was being given.
func heldStaysPut(def *Definition, from *fsm.Snapshot[State], m *machine, ev Event) error {
	switch ev.(type) {
	case Delivered, DeliveryWaiting, DeliveryHeld, DeliveryUnsubmitted:
	default:
		return nil
	}
	was, _ := def.LeafIn(from, Activity)
	if !(was == Attached || hasLeaf(from, Attaching)) {
		return nil
	}
	if now, _ := def.LeafIn(m.Snapshot(), Activity); now != was {
		return fmt.Errorf("a delivery outcome moved a held agent from %v to %v", was, now)
	}
	return nil
}

func hasLeaf(snap *fsm.Snapshot[State], s State) bool {
	for _, l := range snap.Leaves {
		if l == s {
			return true
		}
	}
	return false
}

func TestTheInvariantsHoldEverywhere(t *testing.T) {
	t.Parallel()
	_, err := exploredMoves()
	require.NoError(t, err)
}
