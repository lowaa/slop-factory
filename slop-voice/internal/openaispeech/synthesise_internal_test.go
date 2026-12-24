package openaispeech

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
)

// slowListener takes longer over each write than the provider may.
type slowListener struct {
	clock  *clock.Fake
	takes  time.Duration
	writes int
}

func (l *slowListener) Write(ctx context.Context, _ []byte) error {
	l.writes++
	l.clock.Advance(l.takes)
	synctest.Wait() // for whatever that has ended
	return ctx.Err()
}

func TestSlowListenersArentATimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &config.Profile{Kind: config.Synthesis, Name: "say", Timeout: time.Second}
		clk := clock.NewFake(time.Now())
		s := &synthesiser{Client: &openaiapi.Client{Profile: p}, clock: clk}
		out := &slowListener{clock: clk, takes: 2 * p.Timeout}
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		quiet := &silence{clock: clk, profile: p, giveUp: cancel}
		quiet.begin(ctx)
		defer func() { quiet.end() }()
		require.NoError(t, s.copyAudio(ctx, bytes.NewReader(make([]byte, 3*chunkSize)), out, quiet))
		assert.Equal(t, 3, out.writes)
	})
}
