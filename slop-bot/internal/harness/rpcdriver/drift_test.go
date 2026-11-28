package rpcdriver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/go-clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// noteCodec reports "version <v>" lines as the harness's version, "?"
// lines as unknown, and fails to decode "!" lines.
type noteCodec struct{ readyCodec }

func (noteCodec) Decode(line []byte, w *Wire) ([]harness.Event, error) {
	switch s := string(line); {
	case strings.HasPrefix(s, "version "):
		w.HarnessVersion(strings.TrimPrefix(s, "version "))
	case s == "?":
		w.Unknown("?")
	case s == "!":
		return nil, errors.New("bad line")
	}
	return nil, nil
}

func warnings(t *testing.T, script string, tested versions.Range) []string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: noteCodec{}, Tested: tested,
		Spec:   &harness.LaunchSpec{Path: sh, Args: []string{"-c", "echo ready; " + script}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	var out []string
	for ev := range c.Events() {
		if ev.Kind == harness.Warning {
			out = append(out, ev.Text)
		}
	}
	return out
}

func TestAVersionOutsideTheTestedRangeWarnsOnce(t *testing.T) {
	t.Parallel()
	tested := versions.Range{Min: "1.4.0", Below: "1.5"}
	assert.Empty(t, warnings(t, "echo 'version 1.4.2'", tested))
	assert.Empty(t, warnings(t, "echo 'version 9.0'", versions.Range{}), "untested: nothing to check")
	got := warnings(t, "echo 'version 1.5.0'; echo 'version 1.6.0'", tested)
	require.Len(t, got, 1)
	assert.Equal(t, "test 1.5.0 is outside the tested range (1.4.0 up to 1.5): its protocol may have changed", got[0])
}

func TestLinesTheCodecCantReadWarnPastAThreshold(t *testing.T) {
	t.Parallel()
	few := strings.Repeat("echo '?'; ", driftWarnAt-2) + "echo '!'"
	assert.Empty(t, warnings(t, few, versions.Range{}))
	got := warnings(t, few+"; echo '?'", versions.Range{})
	require.Len(t, got, 1)
	assert.Equal(t, "20 lines from test this session were unknown or undecodable, the last a line of unknown kind ?: its protocol may have changed", got[0])
}
