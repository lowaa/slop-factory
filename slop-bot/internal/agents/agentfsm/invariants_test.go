package agentfsm

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// invariants are what must hold after every event the move exploration
// fires (exploreMoves), beyond its being handled.
func invariants(m *machine, ev Event, effects []Effect) error {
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
	return nil
}

func TestTheInvariantsHoldEverywhere(t *testing.T) {
	t.Parallel()
	_, err := exploredMoves()
	require.NoError(t, err)
}
