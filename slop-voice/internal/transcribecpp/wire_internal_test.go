package transcribecpp

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// pipe calls then after its first write of audio, and fails once it has taken room bytes.
type pipe struct {
	took []byte
	room int
	then func()
}

func (p *pipe) Write(b []byte) (int, error) {
	if len(p.took)+len(b) > p.room {
		return 0, errors.New("nobody reads it")
	}
	p.took = append(p.took, b...)
	if len(p.took) > 1000 && p.then != nil {
		p.then()
		p.then = nil
	}
	return len(b), nil
}

// The host was told how much audio comes, so it gets that much.
func TestAudioThatIsDiscardedOnItsWay(t *testing.T) {
	t.Parallel()
	const size, head = 200_000, 9
	loud := make([]byte, size)
	for i := range loud {
		loud[i] = 1
	}
	send := func(room int) (*pipe, error) {
		r := &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: sampleRate}, size)}
		require.NoError(t, r.Audio.Append(loud))
		to := &pipe{room: room, then: r.Audio.Discard}
		return to, ask(to, r, 0)
	}
	to, err := send(head + size)
	require.ErrorIs(t, err, content.ErrDiscarded)
	require.Len(t, to.took, head+size)
	assert.Equal(t, byte(1), to.took[head])
	assert.Zero(t, to.took[head+size-1])

	_, err = send(head + size - 1)
	require.ErrorContains(t, err, "nobody reads it")
}
