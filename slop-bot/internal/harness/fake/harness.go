package fake

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// Name and Driver of the fake, as tests register it.
const (
	Name   = "fake"
	Driver = "rpc"
)

// Harness runs the fakeharness binary as an rpc-driven harness.
type Harness struct {
	Files harness.FileCapabilities
	// Binary is the built fakeharness: the hand-over's TUI, and unless
	// InProcess, each conversation.
	Binary string
	// InProcess runs each conversation on a goroutine of this process
	// rather than as Binary: the same fake, behind the same driver, for a
	// test about what drives it rather than about the process.
	InProcess bool
	// Control is the Controller's socket, or "" for an autonomous fake.
	Control string
	// TranscriptDir is where the fake keeps its transcripts; "" keeps none.
	TranscriptDir string
	// NoSteer makes it a harness that can't steer (EnvNoSteer).
	NoSteer bool
	// Host, when set (and not InProcess), runs each conversation in a
	// session of its own, as the daemon runs the real harnesses.
	Host   *rpchost.Host
	Logger *slog.Logger
	Clock  clock.Clock
}

// Name implements harness.AIHarness.
func (h *Harness) Name() string { return Name }

// Driver implements harness.AIHarness.
func (h *Harness) Driver() string { return Driver }

// Capabilities implements harness.AIHarness.
func (h *Harness) Capabilities() harness.Capabilities {
	return harness.Capabilities{Files: h.Files, MidTurnSteer: !h.NoSteer, TurnScopedSteer: !h.NoSteer, OutlivesDaemon: h.hosted().Hosted()}
}

// Features implements harness.AIHarness.
func (h *Harness) Features() *harness.Features {
	f := &harness.Features{Transcripts: h.Transcripts}
	if h.hosted().Hosted() {
		f.Adopt = h.adopt
	}
	return f
}

// hosted is the adapter's view of Host: none when InProcess.
func (h *Harness) hosted() *adapter.Base {
	if h.InProcess {
		return &adapter.Base{}
	}
	return &adapter.Base{RPC: h.Host}
}

// adopt is Features' Adopt.
func (h *Harness) adopt(ctx context.Context, agent ident.AgentID, _ string) (harness.Conversation, error) {
	return h.hosted().AdoptRPC(ctx, agent, h.options(&codec{}))
}

// options are a conversation's, but for its process.
func (h *Harness) options(c *codec) *rpcdriver.Options {
	return &rpcdriver.Options{Harness: Name, Driver: Driver, Codec: c, Logger: h.Logger, Clock: h.Clock}
}

// Start implements harness.AIHarness.
func (h *Harness) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	spec := launch(h.Binary, h.Control, h.TranscriptDir, ws, resume)
	if h.NoSteer {
		spec.Env = append(spec.Env, EnvNoSteer+"=1")
	}
	opts := h.options(&codec{})
	opts.Spec, opts.Launch = spec, h.hosted().Launcher(ws.Agent)
	if h.InProcess {
		opts.Launch = launchInProcess
	}
	// The hand-over: the same fake in its TUI mode, on the same
	// conversation, as `claude --resume <id>` is Claude Code's.
	opts.Attach = func(id string) *harness.LaunchSpec {
		return launch(h.Binary, h.Control, h.TranscriptDir, ws, &harness.ConversationRef{Harness: Name, Driver: Driver, ID: id}, "--tui")
	}
	return rpcdriver.Start(ctx, opts)
}

// launch is the fake's command line, in either mode (extra comes first).
// transcripts, when set, is where the fake keeps its transcript.
func launch(binary, control, transcripts string, ws *harness.Workspace, resume *harness.ConversationRef, extra ...string) *harness.LaunchSpec {
	set := map[string]string{}
	for k, v := range ws.Env {
		set[k] = v
	}
	if control != "" {
		set[EnvControl] = control
	}
	if transcripts != "" {
		set[EnvTranscripts] = transcripts
	}
	args := extra
	if resume != nil {
		args = append(args, "--resume", resume.ID)
	}
	return &harness.LaunchSpec{
		Path: binary,
		Args: args,
		Env:  agentproc.AgentEnv(&agentproc.EnvOptions{Base: os.Environ(), Set: set}),
		Dir:  ws.Dir,
	}
}

// Transcripts is Features' Transcripts: the fake keeps its transcript in
// the normalised format itself.
func (h *Harness) Transcripts() transcript.Reader { return &transcriptReader{dir: h.TranscriptDir} }

// A follow reads the transcript as it grows (store.Follower).
var _ transcript.Streamer = (*transcriptReader)(nil)

type transcriptReader struct{ dir string }

func (r *transcriptReader) Locate(id string) (string, error) {
	if r.dir == "" {
		return "", transcript.ErrNotFound
	}
	return transcript.Find(id, func(id string) string { return filepath.Join(r.dir, id+".jsonl") })
}

func (r *transcriptReader) Parse(data []byte) ([]transcript.Entry, error) {
	return transcript.Decode(data)
}

// NewParser implements transcript.Streamer: the normalised format, a line
// at a time.
func (r *transcriptReader) NewParser() transcript.LineParser { return normalised{} }

type normalised struct{}

func (n normalised) Fork() transcript.LineParser { return n }

func (normalised) Line(raw []byte) []transcript.Entry {
	entries, err := transcript.Decode(append(raw, '\n'))
	if err != nil {
		return nil
	}
	return entries
}
