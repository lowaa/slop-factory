package rpcdriver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// endCodec's turn end is {"type":"end",...}, which may be too long to read.
type endCodec struct{ rawCodec }

func (endCodec) Oversized(prefix []byte, _ *Wire) ([]harness.Event, error) {
	var rec struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(PrefixObject(prefix), &rec); err != nil {
		return nil, err
	}
	if rec.Type != "end" {
		return nil, nil
	}
	return []harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}}, nil
}

// A turn end too long to read whole (a result that repeats a huge output)
// still ends the turn: the codec gets the line's start.
func TestAnOversizedTurnEndStillEndsTheTurn(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: endCodec{}, MaxLine: 100,
		Spec: &harness.LaunchSpec{Path: sh, Args: []string{"-c",
			`echo ready; echo start; printf '{"type":"end","result":"'; i=0; while [ $i -lt 50 ]; do printf xxxxxxxx; i=$((i+1)); done; echo '"}'`},
			Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })

	assert.Equal(t, []harness.EventKind{harness.TurnStarted, harness.TurnEnded}, turnKinds(t, c))
}

func TestPrefixObjectIsTheWholeFieldsBeforeTheCut(t *testing.T) {
	t.Parallel()
	got := PrefixObject([]byte(`{"type":"result","subtype":"success","n":{"a":1},"result":"very lo`))
	assert.JSONEq(t, `{"type":"result","subtype":"success","n":{"a":1}}`, string(got))
	assert.Nil(t, PrefixObject([]byte(`not json`)))
	assert.Nil(t, PrefixObject([]byte(`{"result":"cut`)))
}

// failingOversizer can't read any line's start.
type failingOversizer struct{ noteCodec }

func (failingOversizer) Oversized([]byte, *Wire) ([]harness.Event, error) {
	return nil, errors.New("unreadable")
}

// An oversized line the codec can't use, having no Oversized or failing in
// it, is dropped, and the lines after it are read as ever.
func TestAnOversizedLineTheCodecCantUseIsDropped(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	for name, codec := range map[string]Codec{"no Oversized": noteCodec{}, "a failing Oversized": failingOversizer{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, err := Start(context.Background(), &Options{
				Harness: "test", Driver: "test", Codec: codec, MaxLine: 100, Tested: versions.Range{Min: "1", Below: "2"},
				Spec: &harness.LaunchSpec{Path: sh, Args: []string{"-c",
					`echo ready; i=0; while [ $i -lt 50 ]; do printf xxxxxxxx; i=$((i+1)); done; echo; echo 'version 2.0'`},
					Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
				Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
			})
			require.NoError(t, err)
			t.Cleanup(func() { c.proc.Kill() })
			var kinds []harness.EventKind
			for ev := range c.Events() {
				kinds = append(kinds, ev.Kind)
			}
			<-c.Exited()
			assert.Equal(t, []harness.EventKind{harness.Ready, harness.Warning, harness.Exited}, kinds)
		})
	}
}

// An oversized line before the handshake's is dropped, and the handshake
// reads on to its own; the position counts it as read.
func TestAnOversizedLineInTheHandshakeIsSkipped(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	c, err := Start(context.Background(), &Options{
		Harness: "test", Driver: "test", Codec: rawCodec{}, MaxLine: 100,
		Spec: &harness.LaunchSpec{Path: sh, Args: []string{"-c",
			`i=0; while [ $i -lt 50 ]; do printf xxxxxxxx; i=$((i+1)); done; echo; echo ready; exec cat`},
			Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: t.TempDir()},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { c.proc.Kill() })
	c.permMu.Lock()
	assert.Equal(t, int64(401+6), c.pos, "both lines read")
	c.permMu.Unlock()

	_, err = c.AttachPlan(context.Background())
	assert.ErrorContains(t, err, "no TUI to hand over to")
}
