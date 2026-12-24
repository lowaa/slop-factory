package cli_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
)

const second = 16000 // samples

// real is the installed engines and models, with the open recordings that
// accuracy/fetch.py got. accuracy/README.md says how to run these tests.
type real struct {
	set   *provider.Set
	clips map[string][]*clip
	log   *slog.Logger
	logs  *strings.Builder
}

type clip struct {
	Set, File, Text string
	pcm             []int16
}

func newReal(t *testing.T) *real {
	t.Helper()
	dir := os.Getenv("SLOP_VOICE_ACCURACY")
	if dir == "" {
		t.Skip("SLOP_VOICE_ACCURACY has no recordings to score")
	}
	model, device := "whisper-large-v3-turbo", "gpu"
	if os.Getenv("SLOP_VOICE_ACCURACY_DEVICE") == "cpu" {
		model, device = "whisper-small-en", "cpu"
	}
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	registry := cli.Registry(config.EnginesDir(os.LookupEnv, home))
	catalogue, err := models.Builtin()
	require.NoError(t, err)
	c, err := config.Parse([]byte(fmt.Sprintf(`
vocabulary: [Slop Voice, Tailscale, Kokoro, ONNX Runtime, whisper.cpp, Drover, go-server-kit, Playwright]
selected: {transcription: a, speech_detection: a, turn_detection: a}
transcription: {a: {adapter: whisper.cpp, model: %s, device: %s}}
speech_detection: {a: {adapter: silero, model: silero-vad}}
turn_detection: {a: {adapter: smart-turn, model: smart-turn}}
`, model, device)), &config.Source{Adapters: registry.Infos(), Catalogue: catalogue})
	require.NoError(t, err)
	r := &real{clips: map[string][]*clip{}, logs: &strings.Builder{}}
	r.log = slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	builder := &provider.Builder{
		Registry: registry, Cards: &devices.Finder{},
		Models: models.New(&models.Options{Dir: config.ModelsDir(os.LookupEnv, home)}),
	}
	r.set, err = builder.Build(t.Context(), c, nil)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, r.set.Close()) })
	raw, err := os.ReadFile("../../accuracy/clips.json")
	require.NoError(t, err)
	var all []*clip
	require.NoError(t, json.Unmarshal(raw, &all))
	for _, c := range all {
		c.pcm, _ = readWAV(t, filepath.Join(dir, c.File))
		r.clips[c.Set] = append(r.clips[c.Set], c)
	}
	return r
}

// readWAV reads the plainest kind of WAV: 16-bit mono, with no more than the
// usual 44 bytes before it. fetch.py writes nothing else.
func readWAV(t *testing.T, path string) (pcm []int16, rate int) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, len(raw) > 44 && string(raw[12:24]) == "fmt \x10\x00\x00\x00\x01\x00\x01\x00" &&
		raw[34] == 16 && string(raw[36:40]) == "data", "%s isn't a plain 16-bit mono WAV", path)
	pcm = make([]int16, (len(raw)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[44+2*i:])) // #nosec G115 -- the same bits
	}
	return pcm, int(binary.LittleEndian.Uint32(raw[24:]))
}

func buffer(t *testing.T, pcm []int16) *content.Buffer {
	t.Helper()
	b := content.NewBuffer(content.Format{SampleRate: second}, 2*len(pcm))
	require.NoError(t, b.Append(encode(pcm)))
	return b
}

func encode(pcm []int16) []byte {
	raw := make([]byte, 0, 2*len(pcm))
	for _, s := range pcm {
		raw = binary.LittleEndian.AppendUint16(raw, uint16(s)) // #nosec G115 -- the same bits
	}
	return raw
}

// among is c with four other people talking, 10 dB below.
func (r *real) among(c *clip) []int16 {
	others := r.clips["australian"]
	dice := rand.New(rand.NewPCG(1, uint64(len(c.pcm)))) // #nosec G404 -- the same each time
	noise := make([]float64, len(c.pcm))
	for _, i := range dice.Perm(len(others))[:4] {
		for at := range noise {
			noise[at] += float64(others[i].pcm[at%len(others[i].pcm)])
		}
	}
	var speech, babble float64
	for i, s := range c.pcm {
		speech += float64(s) * float64(s)
		babble += noise[i] * noise[i]
	}
	scale := math.Sqrt(speech / babble / 10)
	mixed := make([]int16, len(c.pcm))
	for i, s := range c.pcm {
		mixed[i] = int16(max(math.MinInt16, min(math.MaxInt16, float64(s)+scale*noise[i])))
	}
	return mixed
}

func percentile(all []time.Duration, p int) time.Duration {
	slices.Sort(all)
	return all[(len(all)-1)*p/100].Round(time.Millisecond)
}

// TestAccuracyOfWords leaves what was heard for accuracy/score.py, which knows
// how to compare it.
func TestAccuracyOfWords(t *testing.T) {
	r := newReal(t)
	w, _, err := r.set.Transcriber("")
	require.NoError(t, err)
	type heard struct{ Set, Said, Heard string }
	var all []heard
	hear := func(set string, c *clip, pcm []int16, took *[]time.Duration) {
		start := time.Now()
		said, err := w.Transcribe(t.Context(), &provider.Recording{Audio: buffer(t, pcm), Vocabulary: r.set.Vocabulary()})
		require.NoError(t, err)
		*took = append(*took, time.Since(start))
		all = append(all, heard{set, c.Text, said.Text.Reveal()})
	}
	for set, sound := range map[string]func(*clip) []int16{
		"quiet": func(c *clip) []int16 { return c.pcm }, "noise": r.among,
	} {
		var took []time.Duration
		for _, c := range r.clips["australian"] {
			hear(set, c, sound(c), &took)
		}
		t.Logf("%s: half within %v, 95%% within %v", set, percentile(took, 50), percentile(took, 95))
	}
	raw, err := json.MarshalIndent(all, "", " ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "heard.json"), raw, 0o600))
}

func TestAccuracyOfTurns(t *testing.T) {
	r := newReal(t)
	d, _, err := r.set.TurnDetector("")
	require.NoError(t, err)
	var took []time.Duration
	for set, finished := range map[string]bool{"finished": true, "filler_inside": true, "unfinished": false, "filler_last": false} {
		right := 0
		for _, c := range r.clips[set] {
			start := time.Now()
			done, err := d.EndOfTurn(t.Context(), buffer(t, c.pcm))
			require.NoError(t, err)
			took = append(took, time.Since(start))
			if done == finished {
				right++
			}
		}
		t.Logf("%s: %d of %d right", set, right, len(r.clips[set]))
		assert.GreaterOrEqual(t, right*100, 75*len(r.clips[set]), set)
	}
	t.Logf("half within %v, 95%% within %v", percentile(took, 50), percentile(took, 95))
}

// TestEnginesKeepToThemselves looks at what the running engines have open once
// they have worked: nothing that leads off this machine, and no file that
// could hold what was said.
func TestEnginesKeepToThemselves(t *testing.T) {
	r := newReal(t)
	c := r.clips["australian"][0]
	w, _, err := r.set.Transcriber("")
	require.NoError(t, err)
	said, err := w.Transcribe(t.Context(), &provider.Recording{Audio: buffer(t, c.pcm)})
	require.NoError(t, err)
	r.listen(t, slices.Concat(c.pcm, make([]int16, 4*second)))
	assert.NotContains(t, r.logs.String(), said.Text.Reveal())

	online := ""
	for _, protocol := range []string{"tcp", "tcp6", "udp", "udp6"} {
		raw, err := os.ReadFile("/proc/self/net/" + protocol)
		require.NoError(t, err)
		online += string(raw)
	}
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	require.NoError(t, err)
	engines := 0
	for _, stat := range stats {
		raw, err := os.ReadFile(stat) // #nosec G304 -- the kernel's
		if err != nil {
			continue // it has ended
		}
		_, after, _ := strings.Cut(string(raw), ") ")
		if fields := strings.Fields(after); fields[1] != strconv.Itoa(os.Getpid()) {
			continue
		}
		engines++
		open, err := filepath.Glob(filepath.Join(filepath.Dir(stat), "fd", "*"))
		require.NoError(t, err)
		require.NotEmpty(t, open)
		for _, fd := range open {
			leads, err := os.Readlink(fd)
			if err != nil {
				continue
			}
			if inode, ok := strings.CutPrefix(leads, "socket:["); ok {
				assert.NotContains(t, online, " "+strings.TrimSuffix(inode, "]")+" ")
				continue
			}
			info, err := os.Stat(fd)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			flags, err := os.ReadFile(strings.Replace(fd, "/fd/", "/fdinfo/", 1)) // #nosec G304 -- the kernel's
			require.NoError(t, err)
			assert.Regexp(t, `flags:\s+0?[0-7]*0\n`, string(flags), "%s is open for writing", leads)
		}
	}
	assert.Equal(t, 3, engines)
}

// follower is told what is heard.
type follower struct {
	heard   chan int64
	settled chan struct{}
	ends    []int64 // the last speech of each turn
	at      []int64 // and when it was said to have ended
	said    []string
	failed  []error
	now     int64
}

func (f *follower) Heard(samples int64, _ bool) { f.heard <- samples }
func (f *follower) SpeechStarted(int64)         {}
func (f *follower) TurnEnded(_, last int64)     { f.ends, f.at = append(f.ends, last), append(f.at, f.now) }
func (f *follower) Discarded(int64)             {}
func (f *follower) Failed(_ int64, err error)   { f.failed = append(f.failed, err) }
func (f *follower) Settled() {
	select {
	case f.settled <- struct{}{}:
	default:
	}
}
func (f *follower) Transcribed(_ int64, s *provider.Transcription) {
	f.said = append(f.said, s.Text.Reveal())
}

// listen has the whole pipeline hear pcm as a hands-free microphone.
func (r *real) listen(t *testing.T, pcm []int16) *follower {
	t.Helper()
	const step = second / 50
	f := &follower{heard: make(chan int64, 1), settled: make(chan struct{}, 1)}
	s := session.New(&session.Options{Logger: r.log})
	defer s.Close()
	l := listening.New(&listening.Options{
		Source: r.set, Session: s, Logger: r.log, Mode: listening.HandsFree,
		Format: content.Format{SampleRate: second}, Backlog: time.Second, Events: f,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	for chunk := range slices.Chunk(pcm, step) {
		f.now += int64(len(chunk))
		require.NoError(t, l.Hear(encode(chunk)))
		<-f.heard
	}
	for !l.Idle() {
		<-f.settled
	}
	cancel()
	<-done
	require.Empty(t, f.failed)
	return f
}

// trimmed is pcm without the silence at its ends, but for a tenth of a second.
func trimmed(pcm []int16) []int16 {
	loud := func(s int16) bool { return s > 700 || s < -700 }
	from, to := slices.IndexFunc(pcm, loud), len(pcm)
	for to > 0 && !loud(pcm[to-1]) {
		to--
	}
	return pcm[max(0, from-second/10):min(len(pcm), to+second/10)]
}

// TestAccuracyOfAConversation has someone break off to think for 1.5 s, go on
// and finish. Turns that end elsewhere are counted apart: the recordings are
// of people who say several sentences.
func TestAccuracyOfAConversation(t *testing.T) {
	r := newReal(t)
	const turns = 30
	kept, elsewhere, talk := 0, 0, 0
	var waited []time.Duration
	for i := range turns {
		before, after := trimmed(r.clips["unfinished"][i].pcm), trimmed(r.clips["finished"][i].pcm)
		talk += len(before) + len(after)
		f := r.listen(t, slices.Concat(before, make([]int16, second*3/2), after, make([]int16, 4*second)))
		require.NotEmpty(t, f.ends)
		cut := false
		for j, last := range f.ends {
			waited = append(waited, time.Duration(f.at[j]-last)*time.Second/second)
			switch far := last - int64(len(before)); {
			case j == len(f.ends)-1:
			case far > -second/2 && far < second:
				cut = true
			default:
				elsewhere++
			}
		}
		if !cut {
			kept++
		}
	}
	t.Logf("%d of %d turns went on after a pause for thought; %d turns ended elsewhere, in %d s of talk", kept, turns, elsewhere, talk/second)
	t.Logf("silence before a turn's end was noticed: half within %v, 95%% within %v", percentile(waited, 50), percentile(waited, 95))
	assert.GreaterOrEqual(t, kept, turns*8/10)
}

// TestAccuracyOfPhrases shows what is heard of phrases.txt: whether a "no, 235"
// is asked about can't be scored as words.
func TestAccuracyOfPhrases(t *testing.T) {
	r := newReal(t)
	raw, err := os.ReadFile("../../accuracy/phrases.txt")
	require.NoError(t, err)
	voices, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "phrases", "*"))
	require.NoError(t, err)
	if len(voices) == 0 {
		t.Skip("there are no recordings of phrases.txt")
	}
	w, _, err := r.set.Transcriber("")
	require.NoError(t, err)
	for i, phrase := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		t.Log(phrase)
		for _, voice := range voices {
			pcm, rate := readWAV(t, filepath.Join(voice, fmt.Sprintf("%d.wav", i+1)))
			for _, vocabulary := range [][]content.Text{nil, r.set.Vocabulary()} {
				said, err := w.Transcribe(t.Context(), &provider.Recording{Audio: buffer(t, resampled(pcm, rate)), Vocabulary: vocabulary})
				require.NoError(t, err)
				var ask []string
				for _, d := range doubt.Find(said) {
					ask = append(ask, d.Words.Reveal())
				}
				t.Logf("  %s, %d hints: %s  asks about %q", filepath.Base(voice), len(vocabulary), said.Text.Reveal(), ask)
			}
		}
	}
}

// resampled is pcm at the microphone's rate. Averaging what it leaves out is
// enough for speech.
func resampled(pcm []int16, rate int) []int16 {
	made := make([]int16, len(pcm)*second/rate)
	for i := range made {
		from := i * rate / second
		to := min(len(pcm), max(from+1, (i+1)*rate/second))
		sum := 0
		for _, s := range pcm[from:to] {
			sum += int(s)
		}
		made[i] = int16(sum / (to - from)) // #nosec G115 -- an average of them
	}
	return made
}
