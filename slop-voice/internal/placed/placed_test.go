package placed_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const card = "0000:03:00.0"

// engine is one without a process.
type engine struct {
	*placed.Loading
	gone chan struct{}
	once sync.Once
}

func (e *engine) Done() <-chan struct{} { return e.gone }
func (e *engine) Stop()                 { e.once.Do(func() { close(e.gone) }) }

// model loads as load says, for a process that holds memory on the card held.
func model(t *testing.T, held, wanted string, timeout time.Duration, load func() error) (m *placed.Model[*engine], started *[]*engine) {
	t.Helper()
	at := &placed.Place{Pid: 7, Card: wanted, Proc: t.TempDir()}
	if held != "" {
		info := filepath.Join(at.Proc, fmt.Sprint(at.Pid), "fdinfo")
		require.NoError(t, os.MkdirAll(info, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(info, "5"), []byte("drm-pdev:\t"+held+"\ndrm-memory-vram:\t600 MiB\n"), 0o600))
	}
	started = &[]*engine{}
	m = placed.New(&provider.Local{Profile: &config.Profile{Name: "here", Timeout: timeout}, Card: wanted}, func() (*engine, error) {
		e := &engine{Loading: placed.NewLoading(), gone: make(chan struct{})}
		*started = append(*started, e)
		go e.Run(at, load, e.Stop)
		return e, nil
	})
	return m, started
}

func reason(t *testing.T, want provider.Reason, err error) {
	t.Helper()
	var known *provider.Error
	require.ErrorAs(t, err, &known)
	assert.Equal(t, want, known.Reason)
}

func loaded() error { return nil }

func TestItIsWhereItWasPut(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		held, wanted string
		refused      bool
	}{
		"on its card":          {card, card, false},
		"on the CPU":           {"", "", false},
		"on another card":      {"0000:12:00.0", card, true},
		"on the CPU instead":   {"", card, true},
		"on a card, uninvited": {card, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, started := model(t, tc.held, tc.wanted, time.Minute, loaded)
			assert.Equal(t, tc.wanted, m.Card())
			err := m.Ready(t.Context())
			if !tc.refused {
				require.NoError(t, err)
				require.NoError(t, m.Close())
				<-(*started)[0].gone
				return
			}
			reason(t, provider.ReasonDeviceUnavailable, err)
			<-(*started)[0].gone // it isn't left there
		})
	}
}

func TestAnEngineThatDoesntLoadIsReplaced(t *testing.T) {
	t.Parallel()
	fail := true
	m, started := model(t, "", "", time.Minute, func() error {
		if fail {
			return errors.New("secret")
		}
		return nil
	})
	err := m.Ready(t.Context())
	reason(t, provider.ReasonEngineFailed, err)
	assert.NotContains(t, err.Error(), "secret")
	<-(*started)[0].gone
	fail = false
	require.NoError(t, m.Ready(t.Context()))
	assert.Len(t, *started, 2)
	require.NoError(t, m.Close())
}

func TestUse(t *testing.T) {
	t.Parallel()
	m, started := model(t, "", "", time.Minute, loaded)
	require.NoError(t, m.Use(t.Context(), func(_ context.Context, e *engine) error {
		assert.Same(t, (*started)[0], e)
		return nil
	}))
	reason(t, provider.ReasonEngineFailed, m.Use(t.Context(), func(context.Context, *engine) error { return errors.New("broke") }))

	// Whoever gives up is told that, whatever it broke.
	ctx, cancel := context.WithCancel(t.Context())
	require.ErrorIs(t, m.Use(ctx, func(context.Context, *engine) error {
		cancel()
		return errors.New("broke")
	}), context.Canceled)
	require.NoError(t, m.Close())
	called := false
	require.Error(t, m.Use(t.Context(), func(context.Context, *engine) error { called = true; return nil }))
	assert.False(t, called)
}

func TestUseEndsAtTheProfilesTimeout(t *testing.T) {
	t.Parallel()
	m, _ := model(t, "", "", time.Millisecond, loaded)
	err := m.Use(t.Context(), func(ctx context.Context, _ *engine) error {
		<-ctx.Done()
		return ctx.Err()
	})
	reason(t, provider.ReasonTimeout, err)
	require.NoError(t, m.Close())
}
