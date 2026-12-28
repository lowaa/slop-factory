package transcribecpp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// One that doesn't heed a cancel is ended, so that the next call has another.
func TestAHostThatHangs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(dir, Program))) // TestMain makes it the fake host
	model := filepath.Join(dir, File)
	require.NoError(t, os.WriteFile(model, []byte("on the cpu"), 0o600))
	start := &starter{Options: placed.Options{Dir: dir, Proc: dir, Env: []string{"FAKE_DIR=" + dir}}, model: model, patience: time.Millisecond}
	h, err := start.start()
	require.NoError(t, err)
	t.Cleanup(h.Stop)
	require.NoError(t, h.Loaded(t.Context()))

	r := &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: sampleRate}, 100)}
	require.NoError(t, r.Audio.Append([]byte("hangs!")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.turn <- struct{}{}
	_, err = h.exchange(ctx, r)
	<-h.turn
	require.ErrorIs(t, err, errFailed)
	<-h.Done()
}
