package transcribecpp_test

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/transcribecpp"
)

const (
	small = "0000:12:00.0"
	big   = "0000:03:00.0"
	// realHost names the directory that engines/transcribe.sh installed to.
	realHost = "SLOP_VOICE_REAL_TRANSCRIBE"
)

// TestMain is the engine's program when a test runs a copy of it as that.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == transcribecpp.Program {
		h := &fake{dir: os.Getenv("FAKE_DIR"), in: bufio.NewReader(os.Stdin)}
		h.serve()
		return
	}
	os.Exit(m.Run())
}

// fake is transcribe_host.c's side of the pipe, with a model's file that says what to do.
type fake struct {
	dir string
	in  *bufio.Reader
}

type message []byte

func (m message) number(n int) message { return binary.LittleEndian.AppendUint32(m, uint32(n)) } // #nosec G115 -- small
func (m message) text(s string) message {
	return append(m.number(len(s)), s...)
}

func (m message) token(word int, p float64, text string) message {
	return message(binary.LittleEndian.AppendUint32(m.number(word), math.Float32bits(float32(p)))).text(text)
}

func (m message) send() {
	_, _ = os.Stdout.Write(append(message{}.number(len(m)), m...))
}

func (f *fake) number() int {
	var raw [4]byte
	if _, err := io.ReadFull(f.in, raw[:]); err != nil {
		os.Exit(3)
	}
	return int(binary.LittleEndian.Uint32(raw[:]))
}

func (f *fake) bytes(n int) string {
	raw := make([]byte, n)
	if _, err := io.ReadFull(f.in, raw); err != nil {
		os.Exit(3)
	}
	return string(raw)
}

func (f *fake) serve() {
	model, err := os.ReadFile(os.Args[1])
	if err != nil {
		os.Exit(3)
	}
	started, _ := json.Marshal(map[string]any{"env": os.Environ(), "args": os.Args[2:]})
	_ = os.WriteFile(filepath.Join(f.dir, "started"), started, 0o600)
	arch, variant := "parakeet", "tdt-0.6b-ultra"
	switch does := string(model); does {
	case "broken":
		os.Exit(3)
	case "failed":
		message{1}.text("").text("").send()
		os.Exit(1)
	case "no such card":
		message{2}.text("").text("").send()
		os.Exit(1)
	case "half a greeting":
		message{0}.send()
	case "loads for ever":
		say(f.dir, "loading")
		select {}
	case "on the big card", "on the small card":
		held := map[string]string{"on the big card": big, "on the small card": small}[does]
		info := filepath.Join(f.dir, "proc", fmt.Sprint(os.Getpid()), "fdinfo")
		_ = os.MkdirAll(info, 0o700)
		_ = os.WriteFile(filepath.Join(info, "5"), []byte("drm-pdev:\t"+held+"\ndrm-memory-vram:\t600000 KiB\n"), 0o600)
	case "another parakeet":
		variant = "tdt-0.7b"
	case "another maker's":
		arch, variant = "whisper", "large"
	}
	message{0}.text(arch).text(variant).send()
	for {
		op, err := f.in.ReadByte()
		if err != nil {
			return
		}
		if op == 1 {
			f.transcribe()
		}
	}
}

func (f *fake) transcribe() {
	var terms []string
	for range f.number() {
		terms = append(terms, f.bytes(f.number()))
	}
	pcm := f.bytes(2 * f.number())
	done := message{0}
	switch pcm {
	case "crash!":
		os.Exit(3)
	case "": // as the engine does
		message{1}.send()
	case "refuse":
		message{1}.text("secret").send()
	case "halves":
		_, _ = os.Stdout.Write(message{}.number(1000).text("secret"))
		os.Exit(3)
	case "babble":
		done.text("secret").number(5).send()
	case "longer":
		append(done.text("secret").number(0).number(0), "secret"...).send()
	case "toobig":
		_, _ = os.Stdout.Write(message{}.number(1 << 30))
	case "wait..":
		say(f.dir, "waiting")
		// Nothing but a cancel may come before the answer.
		op, _ := f.in.ReadByte()
		say(f.dir, fmt.Sprint("then ", op))
		message{1}.send()
	case "hangs!":
		select {}
	case "silent":
		done.text("").number(0).number(0).send()
	case "alone.":
		// 0.9230769 is what the engine makes of two equally likely tokens of 8193.
		done.text(" Stop.").number(1).text("Stop.").number(2).token(0, 0.9230769, " Stop").token(0, 0.1, ".").send()
	case "nowords.":
		done.text(" Merge it.").number(0).number(0).send()
	case "nan!":
		done.text(" Merge it.").number(2).text("Merge").text("it.").number(1).token(0, math.NaN(), " Merge").send()
	case "astray":
		done.text(" Merge it.").number(2).text("Merge").text("it.").number(1).token(2, 1, " Merge").send()
	default:
		// 0.5 is what the engine makes of 90 equally likely tokens of 8193.
		done.text(" Merge #234, "+pcm+strings.Join(terms, "+")).
			number(4).text("Merge").text("#234,").text("").text("don't").
			number(6).token(0, 1, " Merge").token(1, 0.9230769, " #2").token(1, 1, "34").token(1, 0.1, ",").
			token(3, 0.5, " don").token(3, 0.99, "'t").send()
	}
}

// say writes a line to the FIFO the test holds (testfifo.Held), so it never waits and is
// never missed.
func say(dir, what string) {
	f, err := os.OpenFile(filepath.Join(dir, "says"), os.O_WRONLY, 0)
	if err != nil {
		os.Exit(4)
	}
	_, _ = f.WriteString(what + "\n")
	_ = f.Close()
}

type rig struct {
	dir     string
	profile *config.Profile
	adapter *provider.Adapter
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{dir: t.TempDir(), profile: &config.Profile{Kind: config.Transcription, Name: "here", Timeout: time.Minute}}
	self, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(self, filepath.Join(r.dir, transcribecpp.Program)))
	r.adapter = transcribecpp.Adapter(&placed.Options{
		Dir: r.dir, Proc: filepath.Join(r.dir, "proc"),
		Env: []string{"FAKE_DIR=" + r.dir, "GORACE=atexit_sleep_ms=0"},
	})
	return r
}

func (r *rig) load(t *testing.T, model, card string) (provider.Transcriber, error) {
	t.Helper()
	return r.loadWithin(t.Context(), t, model, card)
}

func (r *rig) loadWithin(ctx context.Context, t *testing.T, model, card string) (provider.Transcriber, error) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, transcribecpp.File), []byte(model), 0o600))
	p, err := r.adapter.Load(ctx, &provider.Local{Profile: r.profile, Dir: dir, Card: card})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	assert.Equal(t, card, p.(provider.Placed).Card())
	return p.(provider.Transcriber), nil
}

// started is how the engine was last started.
func (r *rig) started(t *testing.T) (env, args []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, "started"))
	require.NoError(t, err)
	var s struct{ Env, Args []string }
	require.NoError(t, json.Unmarshal(raw, &s))
	return s.Env, s.Args
}

func recording(t *testing.T, pcm string, vocabulary ...string) *provider.Recording {
	t.Helper()
	r := &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: 16000}, 100)}
	require.NoError(t, r.Audio.Append([]byte(pcm)))
	for _, v := range vocabulary {
		r.Vocabulary = append(r.Vocabulary, content.NewText(v))
	}
	return r
}

func reason(t *testing.T, want provider.Reason, err error) {
	t.Helper()
	var known *provider.Error
	require.ErrorAs(t, err, &known)
	assert.Equal(t, want, known.Reason)
	assert.NotContains(t, err.Error(), "secret")
}

func TestTranscribe(t *testing.T) {
	t.Setenv("SECRET_KEY", "ours")
	r := newRig(t)
	w, err := r.load(t, "on the cpu", "")
	require.NoError(t, err)
	require.NoError(t, w.Ready(t.Context()))
	short := recording(t, "sounds", "Slop Voice", "Tailscale")
	short.Orders = []string{"Stop", "Be quiet"}
	said, err := w.Transcribe(t.Context(), short)
	require.NoError(t, err)
	assert.Equal(t, "Merge #234, soundsSlop Voice+Tailscale+Stop+Be quiet", said.Text.Reveal())
	require.Len(t, said.Words, 3, "a word without a letter is none")
	for i, want := range []struct {
		text       string
		confidence float64
	}{{"Merge", 1}, {"#234,", 0.5}, {"don't", 0.011}} {
		assert.Equal(t, want.text, said.Words[i].Text.Reveal())
		assert.InDelta(t, want.confidence, said.Words[i].Confidence, 0.001, want.text)
	}
	env, args := r.started(t)
	assert.NotContains(t, strings.Join(env, " "), "ours")
	assert.Len(t, args, 1, "no card, only the threads")
}

// Only the variant that has a lead is spared what came before a short sound.
func TestWhatCameBeforeAShortSound(t *testing.T) {
	t.Parallel()
	const second = 2 * 16000
	pcm := strings.Repeat("--", second/2) + strings.Repeat("ab", second/20)
	for name, tc := range map[string]struct {
		model  string
		before time.Duration
		left   int // bytes of what came before
	}{
		"Parakeet":                          {"on the cpu", time.Second, second * 4 / 10},
		"Parakeet, with less than its lead": {"on the cpu", 100 * time.Millisecond, second},
		"Parakeet, of an utterance":         {"on the cpu", 0, second},
		"a Parakeet it hasn't met":          {"another parakeet", time.Second, second},
		"another maker's model":             {"another maker's", time.Second, second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, err := newRig(t).load(t, tc.model, "")
			require.NoError(t, err)
			r := &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: 16000}, len(pcm)), Before: tc.before}
			require.NoError(t, r.Audio.Append([]byte(pcm)))
			said, err := w.Transcribe(t.Context(), r)
			require.NoError(t, err)
			text := said.Text.Reveal()
			assert.Equal(t, tc.left, strings.Count(text, "-"))
			assert.Equal(t, second/20, strings.Count(text, "ab"), "all of the sound")
		})
	}
}

func TestHowSureItIs(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		model, pcm string
		words      []float64 // nil if nobody knows
	}{
		"nothing said":               {"on the cpu", "silent", []float64{}},
		"nothing recorded":           {"on the cpu", "", []float64{}},
		"no words":                   {"on the cpu", "nowords.", nil},
		"not a number":               {"on the cpu", "nan!", nil},
		"a token of no word":         {"on the cpu", "astray", nil},
		"a Parakeet it hasn't met":   {"another parakeet", "sounds", nil},
		"a model with probabilities": {"another maker's", "sounds", []float64{1, 0.923, 0.5}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, err := newRig(t).load(t, tc.model, "")
			require.NoError(t, err)
			said, err := w.Transcribe(t.Context(), recording(t, tc.pcm))
			require.NoError(t, err)
			require.Equal(t, tc.words == nil, said.Words == nil)
			require.Len(t, said.Words, len(tc.words))
			for i, want := range tc.words {
				assert.InDelta(t, want, said.Words[i].Confidence, 0.001)
			}
		})
	}
}

// Only a word that is all there is has a scale of its own, and Words stay as they are:
// what to ask about goes by those.
func TestHowSureItIsOfAWordAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		model, pcm  string
		word, alone float64
	}{
		"Parakeet":                 {"on the cpu", "alone.", 0.5, 0.9},
		"Parakeet, of several":     {"on the cpu", "sounds", 1, 0},
		"a Parakeet it hasn't met": {"another parakeet", "alone.", -1, 0},
		"another maker's model":    {"another maker's", "alone.", 0.923, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, err := newRig(t).load(t, tc.model, "")
			require.NoError(t, err)
			said, err := w.Transcribe(t.Context(), recording(t, tc.pcm))
			require.NoError(t, err)
			assert.InDelta(t, tc.alone, said.Alone, 0.001)
			if tc.word < 0 {
				assert.Nil(t, said.Words)
				return
			}
			assert.InDelta(t, tc.word, said.Words[0].Confidence, 0.001)
		})
	}
}

func TestACrashCostsOneCall(t *testing.T) {
	t.Parallel()
	w, err := newRig(t).load(t, "on the cpu", "")
	require.NoError(t, err)
	for _, wrong := range []string{"crash!", "refuse", "halves", "babble", "longer", "toobig"} {
		_, err = w.Transcribe(t.Context(), recording(t, wrong))
		reason(t, provider.ReasonEngineFailed, err)
		_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
		require.NoError(t, err, "after %s", wrong)
	}
}

func TestWhereItRuns(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.load(t, "on the big card", big)
	require.NoError(t, err)
	_, args := r.started(t)
	assert.Equal(t, big, args[len(args)-1])
	for name, tc := range map[string]struct{ model, card string }{
		"on the CPU instead":     {"on the cpu", big},
		"on the other card":      {"on the small card", big},
		"not one the engine has": {"no such card", big},
		"on a card, not the CPU": {"on the big card", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := newRig(t).load(t, tc.model, tc.card)
			reason(t, provider.ReasonDeviceUnavailable, err)
		})
	}
}

func TestWhatDoesntStart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, model := range []string{"broken", "failed", "half a greeting"} {
		_, err := r.load(t, model, "")
		reason(t, provider.ReasonEngineFailed, err)
	}
	require.NoError(t, os.Remove(filepath.Join(r.dir, transcribecpp.Program)))
	_, err := r.load(t, "on the cpu", "")
	reason(t, provider.ReasonEngineNotInstalled, err)
}

func TestGivingUpOnALoadEndsIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	says := testfifo.Held(t, filepath.Join(r.dir, "says"))
	ctx, cancel := context.WithCancel(t.Context())
	failed := make(chan error, 1)
	go func() {
		_, err := r.loadWithin(ctx, t, "loads for ever", "")
		failed <- err
	}()
	said, err := says.ReadLine(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "loading", said)
	cancel()
	require.ErrorIs(t, <-failed, context.Canceled)
}

func TestGivingUpStopsTheEngine(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	says := testfifo.Held(t, filepath.Join(r.dir, "says"))
	w, err := r.load(t, "on the cpu", "")
	require.NoError(t, err)
	hear := func() string {
		said, err := says.ReadLine(t.Context())
		require.NoError(t, err)
		return said
	}
	ctx, cancel := context.WithCancel(t.Context())
	failed, waited := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := w.Transcribe(ctx, recording(t, "wait.."))
		failed <- err
	}()
	assert.Equal(t, "waiting", hear())
	// Another waits for its turn, and gives up before it has one.
	gone, leave := context.WithCancel(t.Context())
	go func() {
		_, err := w.Transcribe(gone, recording(t, "sounds"))
		waited <- err
	}()
	leave()
	require.ErrorIs(t, <-waited, context.Canceled)
	cancel()
	require.ErrorIs(t, <-failed, context.Canceled)
	assert.Equal(t, "then 2", hear())
	_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
	require.NoError(t, err, "the engine goes on")
}

func TestWhatCannotBeHeard(t *testing.T) {
	t.Parallel()
	w, err := newRig(t).load(t, "on the cpu", "")
	require.NoError(t, err)
	gone := recording(t, "sounds")
	gone.Audio.Discard()
	_, err = w.Transcribe(t.Context(), gone)
	require.ErrorIs(t, err, content.ErrDiscarded)
	_, err = w.Transcribe(t.Context(), &provider.Recording{Audio: content.NewBuffer(content.Format{SampleRate: 48000}, 100)})
	reason(t, provider.ReasonEngineFailed, err)
	_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
	require.NoError(t, err, "the engine goes on")
	require.NoError(t, w.Close())
	_, err = w.Transcribe(t.Context(), recording(t, "sounds"))
	reason(t, provider.ReasonEngineFailed, err)
}

// The engine that is installed, without a model: what it says of one that it can't load.
func TestTheRealHost(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(realHost)
	if dir == "" {
		t.Skip(realHost + " has no engine")
	}
	model := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(model, transcribecpp.File), []byte("no model"), 0o600))
	adapter := transcribecpp.Adapter(&placed.Options{Dir: dir})
	profile := &config.Profile{Kind: config.Transcription, Name: "here", Timeout: time.Minute}
	_, err := adapter.Load(t.Context(), &provider.Local{Profile: profile, Dir: model})
	reason(t, provider.ReasonEngineFailed, err)
	_, err = adapter.Load(t.Context(), &provider.Local{Profile: profile, Dir: model, Card: "0000:99:00.0"})
	reason(t, provider.ReasonDeviceUnavailable, err)
	assert.False(t, errors.Is(err, context.DeadlineExceeded))
}
