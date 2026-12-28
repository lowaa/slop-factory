package cli_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/cli"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/devices"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/models"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/voicetest"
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
	Set, File, Text, Speaker string
	pcm                      []int16
}

func newReal(t *testing.T) *real {
	t.Helper()
	return newRealWith(t, realTranscriber(t), 200*time.Millisecond)
}

// realTranscriber is an installed model, or whatever one an API like OpenAI's has at
// SLOP_VOICE_ACCURACY_ENDPOINT on this machine.
func realTranscriber(t *testing.T) string {
	t.Helper()
	model, device := "whisper-large-v3-turbo", "gpu"
	if os.Getenv("SLOP_VOICE_ACCURACY_DEVICE") == "cpu" {
		model, device = "whisper-small-en", "cpu"
	}
	if m := os.Getenv("SLOP_VOICE_ACCURACY_MODEL"); m != "" {
		model = m
	}
	if at := os.Getenv("SLOP_VOICE_ACCURACY_ENDPOINT"); at != "" {
		return fmt.Sprintf("{adapter: openai-compatible, model: %s, endpoint: %q}", model, at)
	}
	return fmt.Sprintf("{adapter: %s, model: %s, device: %s}", adapterOf(t, model), model, device)
}

// adapterOf is what runs a built-in model or a candidate.
func adapterOf(t *testing.T, model string) string {
	t.Helper()
	all, err := models.Builtin()
	require.NoError(t, err)
	if all.Models[model] == nil {
		all, err = config.ParseCatalogue([]byte(candidates(t)))
		require.NoError(t, err)
	}
	require.Contains(t, all.Models, model)
	return all.Models[model].Adapter
}

// candidates are the models of accuracy/candidates.yaml, which
// SLOP_VOICE_ACCURACY_MODEL may name besides the built-in ones.
func candidates(t *testing.T) string {
	t.Helper()
	if os.Getenv("SLOP_VOICE_ACCURACY_MODEL") == "" {
		return ""
	}
	raw, err := os.ReadFile("../../accuracy/candidates.yaml")
	require.NoError(t, err)
	return string(raw)
}

// noTranscriber is for what no transcript is needed for.
const noTranscriber = "{adapter: scripted, model: none}"

func newRealWith(t *testing.T, transcriber string, pause time.Duration) *real {
	t.Helper()
	return newRealSaying(t, transcriber, pause, nil)
}

// newRealSaying can say things too, with Kokoro's voices of those names.
func newRealSaying(t *testing.T, transcriber string, pause time.Duration, voices []string) *real {
	t.Helper()
	speaks, voice := "", ""
	if len(voices) > 0 {
		speaks = ", synthesis: a"
		voice = fmt.Sprintf("synthesis: {a: {adapter: kokoro, model: kokoro, voices: [%s]}}", strings.Join(voices, ", "))
	}
	dir := os.Getenv("SLOP_VOICE_ACCURACY")
	if dir == "" {
		t.Skip("SLOP_VOICE_ACCURACY has no recordings to score")
	}
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	registry := cli.Registry(config.EnginesDir(os.LookupEnv, home))
	maps.Copy(registry, voicetest.Registry())
	catalogue, err := models.Builtin()
	require.NoError(t, err)
	c, err := config.Parse([]byte(fmt.Sprintf(`
vocabulary: [Slop Voice, Tailscale, Kokoro, ONNX Runtime, whisper.cpp, Drover, go-server-kit, Playwright]
selected: {transcription: a, speech_detection: a, turn_detection: a%s}
transcription: {a: %s}
speech_detection: {a: {adapter: silero, model: silero-vad, pause: %s}}
turn_detection: {a: {adapter: smart-turn, model: smart-turn}}
%s
%s
`, speaks, transcriber, pause, voice, candidates(t))), &config.Source{Adapters: registry.Infos(), Catalogue: catalogue})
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

// recorder is a provider.Sink that keeps what it is given.
type recorder struct{ pcm []int16 }

func (r *recorder) Write(_ context.Context, pcm []byte) error {
	for i := 0; i+1 < len(pcm); i += 2 {
		r.pcm = append(r.pcm, int16(binary.LittleEndian.Uint16(pcm[i:]))) // #nosec G115 -- the same bits
	}
	return nil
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
		"soft": func(c *clip) []int16 { return at(-35, c.pcm) },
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
	r.listen(t, slices.Concat(c.pcm, make([]int16, 4*second)), nil)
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
			if strings.HasPrefix(leads, "anon_inode:") {
				continue // the kernel's own, such as an eventfd, which Linux 6.18 has as a regular file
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
	starts  []int64 // when each utterance was noticed
	ends    []int64 // the last speech of each turn
	at      []int64 // and when it was said to have ended
	said    []*provider.Transcription
	sounds  []*listening.Sound
	failed  []error
	now     int64
	// Somebody is, so there is nothing to wait for.
	speaking atomic.Bool
}

func (f *follower) Heard(samples int64, _ bool) { f.heard <- samples }
func (f *follower) SpeechStarted(int64) {
	f.speaking.Store(true)
	f.starts = append(f.starts, f.now)
}
func (*follower) Undetected(error) {}
func (f *follower) TurnEnded(_, last int64, _ time.Duration) {
	f.speaking.Store(false)
	f.ends, f.at = append(f.ends, last), append(f.at, f.now)
}
func (f *follower) Discarded(int64)           {}
func (f *follower) Failed(_ int64, err error) { f.failed = append(f.failed, err) }
func (f *follower) Settled() {
	select {
	case f.settled <- struct{}{}:
	default:
	}
}
func (f *follower) Transcribed(_ int64, s *provider.Transcription, sound *listening.Sound) {
	f.said, f.sounds = append(f.said, s), append(f.sounds, sound)
}

// listen has the whole pipeline hear pcm as a hands-free microphone.
func (r *real) listen(t *testing.T, pcm []int16, bar *listening.Bar) *follower {
	t.Helper()
	return r.listenOver(t, pcm, bar, nil)
}

// listenOver has it know an order too, which it waits for as it does when the
// microphone is no faster than life.
func (r *real) listenOver(t *testing.T, pcm []int16, bar *listening.Bar, judge func(said *provider.Transcription, o *listening.Overheard, at time.Duration) *listening.Verdict) *follower {
	t.Helper()
	const step = second / 50
	f := &follower{heard: make(chan int64, 1), settled: make(chan struct{}, 1)}
	s := session.New(&session.Options{Logger: r.log})
	defer s.Close()
	l := listening.New(&listening.Options{
		Source: r.set, Session: s, Logger: r.log, Mode: listening.HandsFree,
		Format: content.Format{SampleRate: second}, Backlog: time.Second, Events: f,
		Bar: func() *listening.Bar { return bar },
	})
	if judge != nil {
		l.Orders = func(o *listening.Overheard) func(*provider.Transcription) *listening.Verdict {
			at := time.Duration(f.now) * time.Second / second
			return func(said *provider.Transcription) *listening.Verdict { return judge(said, o, at) }
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	for chunk := range slices.Chunk(pcm, step) {
		f.now += int64(len(chunk))
		require.NoError(t, l.Hear(encode(chunk)))
		<-f.heard
		for judge != nil && !f.speaking.Load() && !l.Idle() {
			<-f.settled
		}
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
	r := newRealWith(t, noTranscriber, 200*time.Millisecond)
	const turns = 30
	kept, elsewhere, talk := 0, 0, 0
	var waited []time.Duration
	for i := range turns {
		before, after := trimmed(r.clips["unfinished"][i].pcm), trimmed(r.clips["finished"][i].pcm)
		talk += len(before) + len(after)
		f := r.listen(t, slices.Concat(before, make([]int16, second*3/2), after, make([]int16, 4*second)), nil)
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

// inTime is how soon the end of a turn should be noticed.
const inTime = 500 * time.Millisecond

// TestAccuracyOfSentences counts the requests that become several prompts, at
// each pause, and those that still would if speech within a second of a turn's
// end were joined to it.
func TestAccuracyOfSentences(t *testing.T) {
	for _, pause := range []time.Duration{200, 400, 600, 800, 1000} {
		pause *= time.Millisecond
		t.Run(pause.String(), func(t *testing.T) {
			t.Parallel()
			r := newRealWith(t, noTranscriber, pause)
			var waited []time.Duration
			for _, set := range []string{"sentences_asking", "sentences", "one_sentence", "australian"} {
				require.NotEmpty(t, r.clips[set])
				split, apart, late := 0, 0, 0
				for _, c := range r.clips[set] {
					f := r.listen(t, slices.Concat(c.pcm, make([]int16, 4*second)), nil)
					require.NotEmpty(t, f.ends, c.File)
					last := len(f.ends) - 1
					waited = append(waited, time.Duration(f.at[last]-f.ends[last])*time.Second/second)
					if waited[len(waited)-1] > inTime {
						late++
					}
					if last > 0 {
						split++
					}
					if slices.ContainsFunc(f.at[:last], func(end int64) bool {
						return !slices.ContainsFunc(f.starts, func(start int64) bool { return start > end && start <= end+second })
					}) {
						apart++
					}
				}
				t.Logf("%s: %d of %d split, %d if joined within a second; the end of %d noticed after more than %v", set, split, len(r.clips[set]), apart, late, inTime)
			}
			t.Logf("silence before the last turn's end was noticed: half within %v, 95%% within %v", percentile(waited, 50), percentile(waited, 95))
		})
	}
}

// loudness is pcm's average, in dB below the loudest there is.
func loudness(pcm []int16) float64 {
	sum := 0.0
	for _, s := range pcm {
		sum += float64(s) * float64(s)
	}
	return 10 * math.Log10(sum/float64(len(pcm))/(1<<30))
}

// at is pcm made so loud on average, in dB below the loudest there is.
func at(level float64, pcm []int16) []int16 {
	scale := math.Pow(10, (level-loudness(pcm))/20)
	made := make([]int16, len(pcm))
	for i, s := range pcm {
		made[i] = int16(max(math.MinInt16, min(math.MaxInt16, float64(s)*scale)))
	}
	return made
}

// over is a and b at once, for as long as a lasts.
func over(a, b []int16) []int16 {
	made := make([]int16, len(a))
	for i, s := range a {
		made[i] = int16(max(math.MinInt16, min(math.MaxInt16, int(s)+int(b[i%len(b)])))) // #nosec G115 -- within bounds
	}
	return made
}

// hiss is a fan or a road: noise with more low in it than high.
func hiss(samples int) []int16 {
	dice := rand.New(rand.NewPCG(1, 1)) // #nosec G404 -- the same each time
	made, low := make([]int16, samples), 0.0
	for i := range made {
		low = 0.95*low + dice.NormFloat64()
		made[i] = int16(1000 * low)
	}
	return made
}

// taps are short and loud, like typing or a cup put down.
func taps(samples int) []int16 {
	dice := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- the same each time
	made := make([]int16, samples)
	for from := second / 4; from+second/20 < samples; from += second/5 + dice.IntN(second/2) {
		for i := range second / 20 {
			made[from+i] = int16(9000 * dice.NormFloat64() / 3 * math.Exp(-float64(i)/(second/100)))
		}
	}
	return made
}

// TestAccuracyOfASoftVoice has nothing played, and nothing raise the level of
// the microphone.
func TestAccuracyOfASoftVoice(t *testing.T) {
	r := newRealWith(t, noTranscriber, 200*time.Millisecond)
	const people = 30
	for _, level := range []float64{-25, -35, -45} {
		heard := 0
		for i := range people {
			f := r.listen(t, slices.Concat(at(level, trimmed(r.clips["australian"][i].pcm)), make([]int16, 4*second)), nil)
			if len(f.starts) > 0 {
				heard++
			}
		}
		t.Logf("%v dB: %d of %d heard", level, heard, people)
		if level >= -35 {
			assert.Equal(t, people, heard)
		}
	}
}

// TestAccuracyOfInterruptions has a reply played all along, so that only what
// reaches the sensitivity's bar is taken for the user.
func TestAccuracyOfInterruptions(t *testing.T) {
	r := newRealWith(t, noTranscriber, 200*time.Millisecond)
	const people, long = 30, 4 * second
	reply := func(i int) []int16 { return trimmed(r.clips["finished"][i].pcm) }
	room := func(i int) []int16 {
		mixed := make([]int16, long)
		for j := range 4 {
			mixed = over(mixed, at(-30, r.clips["australian"][(i+7*j)%len(r.clips["australian"])].pcm))
		}
		return mixed
	}
	user := func(level float64) func(int) []int16 {
		return func(i int) []int16 {
			said := at(level, trimmed(r.clips["australian"][i].pcm))
			return over(said[:min(long, len(said))], at(-55, reply(i)))
		}
	}
	echo := func(level float64) func(int) []int16 {
		return func(i int) []int16 {
			heard := at(level, reply(i))
			return heard[:min(long, len(heard))]
		}
	}
	sounds := []struct {
		name string
		make func(int) []int16
	}{
		{"user, close", user(-20)}, {"user, usual", user(-26)}, {"user, far", user(-34)},
		{"echo -35 dB", echo(-35)}, {"echo -42 dB", echo(-42)}, {"echo -50 dB", echo(-50)}, {"echo -58 dB", echo(-58)},
		{"others -35 dB", func(i int) []int16 { return at(-35, room(i)) }}, {"others -45 dB", func(i int) []int16 { return at(-45, room(i)) }},
		{"hiss", func(int) []int16 { return at(-30, hiss(long)) }}, {"taps", func(int) []int16 { return at(-30, taps(long)) }},
	}
	for _, s := range []pb.Sensitivity{pb.Sensitivity_SENSITIVITY_OFF, pb.Sensitivity_SENSITIVITY_LOW, pb.Sensitivity_SENSITIVITY_NORMAL, pb.Sensitivity_SENSITIVITY_HIGH} {
		t.Run(s.String(), func(t *testing.T) {
			t.Parallel()
			for _, sound := range sounds {
				taken := 0
				var after []time.Duration
				for i := range people {
					f := r.listen(t, slices.Concat(sound.make(i), make([]int16, long)), voiceapi.Bar(s))
					if len(f.starts) > 0 {
						taken++
						after = append(after, time.Duration(f.starts[0]-second/10)*time.Second/second)
					}
				}
				if len(after) > 0 {
					t.Logf("%-14s %2d of %d, half within %v, 95%% within %v", sound.name, taken, people, percentile(after, 50), percentile(after, 95))
				} else {
					t.Logf("%-14s  0 of %d", sound.name, people)
				}
			}
		})
	}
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
