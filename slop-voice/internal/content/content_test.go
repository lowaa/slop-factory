package content

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const secret = "MARKER-private-words"

func TestTextIsNeverPrinted(t *testing.T) {
	t.Parallel()
	text := NewText(secret)
	assert.Equal(t, secret, text.Reveal())
	assert.False(t, text.Empty())
	assert.True(t, Text{}.Empty())

	hidden := struct{ inner Text }{text}
	shown := struct{ Inner Text }{text}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		for _, v := range []any{text, &text, hidden, &hidden, shown, []Text{text}} {
			assert.NotContains(t, fmt.Sprintf(verb, v), secret, verb)
			assert.NotContains(t, fmt.Sprintf(verb, v), fmt.Sprintf("%x", secret), verb)
		}
	}
	raw, err := json.Marshal(shown)
	require.NoError(t, err)
	assert.JSONEq(t, `{"Inner":"[redacted]"}`, string(raw))
	var out bytes.Buffer
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "a", text, "b", &text, "c", hidden, "d", shown)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "a", text, "b", &text, "c", hidden, "d", shown)
	assert.NotContains(t, out.String(), secret)
}

func TestAudioIsNeverPrinted(t *testing.T) {
	t.Parallel()
	b := NewBuffer(Format{SampleRate: 16000}, 100)
	require.NoError(t, b.Append([]byte("MARKER")))
	p := NewPipe(100)
	require.NoError(t, p.Write(t.Context(), []byte("MARKER")))
	assert.Equal(t, "[redacted] [redacted]", fmt.Sprintf("%v %#v", b, p))
}

func TestBufferHoldsUpToItsLimitAndClearsOnDiscard(t *testing.T) {
	t.Parallel()
	b := NewBuffer(Format{SampleRate: 16000}, 6)
	require.NoError(t, b.Append([]byte{1, 2}))
	before := b.data
	require.NoError(t, b.Append([]byte{3, 4, 5, 6}))
	assert.Equal(t, []byte{0, 0}, before, "the copy it outgrew is cleared")
	require.ErrorIs(t, b.Append([]byte{7, 8}), ErrFull)
	require.ErrorIs(t, b.Append([]byte{7}), ErrFormat)
	assert.Equal(t, 6, b.Len(), "a refused write adds nothing")

	r := b.Reader()
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2, 3, 4, 5, 6}, got)

	got, err = io.ReadAll(b.ReaderFrom(4))
	require.NoError(t, err)
	assert.Equal(t, []byte{5, 6}, got)

	half := b.Reader()
	_, err = io.ReadFull(half, make([]byte, 2))
	require.NoError(t, err)
	held := b.data
	b.Discard()
	assert.Equal(t, make([]byte, 6), held, "cleared, not only let go")
	_, err = half.Read(make([]byte, 2))
	require.ErrorIs(t, err, ErrDiscarded)
	require.ErrorIs(t, b.Append([]byte{1, 2}), ErrDiscarded)
	assert.Zero(t, b.Len())
}

func TestPipeCarriesAudioInOrderThroughASmallRing(t *testing.T) {
	t.Parallel()
	p := NewPipe(7)
	want := make([]byte, 1000)
	for i := range want {
		want[i] = byte(i)
	}
	go func() {
		for part := range chunks(want, 13) {
			if p.Write(context.Background(), part) != nil {
				return
			}
		}
		p.Finish()
	}()
	var got []byte
	out := make([]byte, 5)
	for {
		n, err := p.Read(t.Context(), out)
		got = append(got, out[:n]...)
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
	}
	assert.Equal(t, want, got)
	assert.Equal(t, make([]byte, 7), p.ring, "what was played is cleared")
}

func chunks(b []byte, n int) func(func([]byte) bool) {
	return func(yield func([]byte) bool) {
		for len(b) > 0 {
			c := min(n, len(b))
			if !yield(b[:c]) {
				return
			}
			b = b[c:]
		}
	}
}

func TestPipeMakesTheWriterWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := NewPipe(4)
		wrote := make(chan error, 1)
		go func() { wrote <- p.Write(t.Context(), []byte{1, 2, 3, 4, 5, 6}) }()
		synctest.Wait()
		assert.Empty(t, wrote, "the ring is full")
		n, err := p.Read(t.Context(), make([]byte, 2))
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		synctest.Wait()
		require.NoError(t, <-wrote)
	})
}

func TestPipeDiscard(t *testing.T) {
	t.Parallel()
	t.Run("clears what is waiting and ends both sides", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			p := NewPipe(4)
			held := p.ring
			wrote := make(chan error, 1)
			go func() { wrote <- p.Write(t.Context(), []byte{1, 2, 3, 4, 5, 6}) }()
			synctest.Wait()
			p.Discard(nil)
			require.ErrorIs(t, <-wrote, ErrDiscarded)
			assert.Equal(t, make([]byte, 4), held)
			_, err := p.Read(t.Context(), make([]byte, 2))
			require.ErrorIs(t, err, ErrDiscarded)
		})
	})
	t.Run("wakes a waiting reader with the cause", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			p, cause := NewPipe(4), io.ErrClosedPipe
			read := make(chan error, 1)
			go func() { _, err := p.Read(t.Context(), make([]byte, 2)); read <- err }()
			synctest.Wait()
			p.Discard(cause)
			p.Discard(nil)
			require.ErrorIs(t, <-read, cause)
		})
	})
	t.Run("after the end was read changes nothing", func(t *testing.T) {
		t.Parallel()
		p := NewPipe(4)
		p.Finish()
		p.Discard(nil)
		_, err := p.Read(t.Context(), make([]byte, 2))
		require.ErrorIs(t, err, io.EOF)
	})
	t.Run("of a finished reply that wasn't all read isn't its end", func(t *testing.T) {
		t.Parallel()
		p := NewPipe(4)
		require.NoError(t, p.Write(t.Context(), []byte{1, 2}))
		p.Finish()
		p.Discard(nil)
		_, err := p.Read(t.Context(), make([]byte, 2))
		require.ErrorIs(t, err, ErrDiscarded)
	})
}

func TestPipeStopsWaitingWithItsContext(t *testing.T) {
	t.Parallel()
	p := NewPipe(2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := p.Read(ctx, make([]byte, 2))
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, p.Write(ctx, []byte{1, 2, 3, 4}), context.Canceled)
	n, err := p.Read(ctx, nil)
	require.NoError(t, err)
	assert.Zero(t, n)
}
