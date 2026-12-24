package rpcdriver

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// FatalStep runs the codec's action only while the session is live, and a
// returned error ends it for that error.
func TestFatalStepRunsOnlyOnALiveConversation(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*Conversation{
		"detached": {detached: true},
		"ending":   {ending: true},
		"fatal":    {fatal: errors.New("broken")},
	} {
		ran := false
		c.fatalStep(func() error {
			ran = true
			return errors.New("late")
		})
		assert.False(t, ran, name)
	}
}

func TestFatalStepWithNoErrorLeavesTheSessionAlone(t *testing.T) {
	t.Parallel()
	c := &Conversation{}
	ran := false
	c.fatalStep(func() error {
		ran = true
		return nil
	})
	assert.True(t, ran)
	assert.NoError(t, c.fatal)
}

func TestObserverFatalStepHandsOverTheAction(t *testing.T) {
	t.Parallel()
	got := false
	(&Wire{}).Observe(&Observer{FatalStep: func(action func() error) {
		got = true
		_ = action()
	}}).FatalStep(func() error { return nil })
	assert.True(t, got)
}
