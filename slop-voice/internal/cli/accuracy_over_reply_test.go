package cli_test

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/voiceapi"
)

var replyVoices = []string{"af_heart", "af_bella", "am_adam", "am_michael", "bf_emma", "bf_lily", "bm_daniel", "bm_george"}

// replies has some with a stop in them, and some with what sounds like one.
var replies = []string{
	"First I'll stop the server, then I'll stop the queue and start both again.",
	"The build stopped at the last step, so nothing was shipped.",
	"At the top of the list is the shop page. It's in stock.",
	"I started the tests. The start takes a minute, and it's a steep one.",
	"What's the status? Start with the first step, and store what you got.",
	"The status is good. The stack is stable, the store is open, and the stale copy is gone.",
	"The pull request is merged and the checks are green. Do you want me to go on with the next ticket?",
	"I found two places where the timeout is wrong. Both are short, so I fixed them and added a test.",
	"There are three open questions. The first is about the name, and the others are about cost.",
}

// longReplies are ones that somebody listens to in silence. One says "stop"
// itself.
var longReplies = []string{
	"Mars has cold, dry weather. The air is thin and made mostly of carbon dioxide, so it holds little heat. " +
		"A summer afternoon near the equator can reach twenty degrees, and the same place falls to minus seventy at night. " +
		"Winds raise dust that can hide the whole planet for weeks. Clouds of ice form over the high volcanoes. " +
		"It never rains, but frost settles near the poles in winter.",
	"To stop a server, first tell people that it is going down. Then stop new requests from reaching it, and let those in progress finish. " +
		"Stop the service with its own command, and check that nothing is left running. " +
		"To start it again, run the start command and read the log. Last, send it one request before you let everybody back.",
}

// aside is what came of the short sounds over one reply.
type aside struct {
	bar           *listening.Bar // nil is that of normal sensitivity
	played        []doubt.Said   // the words of the reply, if it is known when they were
	heard, orders int
	words         []string // of the orders
}

// over has the pipeline hear pcm while text is read aloud.
func (a *aside) over(t *testing.T, r *real, pcm []int16, text string) *follower {
	t.Helper()
	bar := a.bar
	if bar == nil {
		bar = voiceapi.Bar(pb.Sensitivity_SENSITIVITY_NORMAL)
	}
	start := time.Unix(1, 0)
	silences, replies := &doubt.Orders{}, []doubt.Reply{{Text: content.NewText(text), Began: start.Add(time.Second / 2), Timed: a.played != nil, Words: a.played}}
	return r.listenOver(t, slices.Concat(make([]int16, second/2), pcm, make([]int16, 4*second)), bar, func(said *provider.Transcription, o *listening.Overheard, at time.Duration) *listening.Verdict {
		a.heard++
		j := silences.Judge(said, replies, &doubt.Over{Level: o.Level, From: start.Add(at - o.At.Sub(o.From)), Clean: o.Clean, Still: o.Still, Lone: o.Lone, Quiet: o.Quiet}, start.Add(at))
		if j.Not == "" {
			a.orders++
			a.words = append(a.words, said.Text.Reveal())
		}
		return &listening.Verdict{Not: j.Not, Sure: j.Sure, Maybe: j.Loud && j.Not != ""}
	})
}

// patches is what echo cancellation might leave of pcm: a bit now and then, each
// too short to be taken for the user.
func patches(dice *rand.Rand, pcm []int16) []int16 {
	left := make([]int16, len(pcm))
	for from := dice.IntN(second / 2); from < len(pcm); {
		to := min(len(pcm), from+second*(12+dice.IntN(8))/100)
		copy(left[from:to], pcm[from:to])
		from = to + second*(20+dice.IntN(30))/100
	}
	return left
}

// TestAccuracyOfStopOverAReply has 150 people say "stop" while a reply is read
// aloud, and the reply's echo say what it says.
func TestAccuracyOfStopOverAReply(t *testing.T) {
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, replyVoices)
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	type reply struct {
		text string
		pcm  []int16
	}
	readOut := func(texts []string) (read []reply) {
		for _, text := range texts {
			for _, voice := range replyVoices {
				said := &recorder{}
				require.NoError(t, kokoro.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: voice}, said))
				read = append(read, reply{text, trimmed(resampled(said.pcm, kokoro.Encoding().SampleRate))})
			}
		}
		return read
	}
	read, long := readOut(replies), readOut(longReplies)
	files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "words", "stop", "*.wav"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	slices.Sort(files)
	t.Run("all", func(t *testing.T) {
		others, same := read[len(read)-3*len(replyVoices):], read[:2*len(replyVoices)]
		for _, c := range []struct {
			level, echo float64
			over        []reply
			what        string
			after       int // s of the reply
			least       int // in 100
		}{
			{-16, -70, others, "others", 0, 80},
			{-20, -70, others, "others", 0, 80},
			{-20, -50, others, "others", 0, 80},
			{-26, -50, others, "others", 0, 80},
			{-30, -50, others, "others", 0, 80},
			{-35, -50, others, "others", 0, 0},
			{-13, -70, same, "ones that say stop too", 3, 80},
			{-16, -70, same, "ones that say stop too", 3, 80},
		} {
			level := c.level
			t.Run(fmt.Sprintf("stop at %v dB, echo at %v dB, over %s", level, c.echo, c.what), func(t *testing.T) {
				t.Parallel()
				before, after := 0, 0
				all := &aside{}
				for i, file := range files {
					pcm, _ := readWAV(t, file)
					behind := c.over[len(c.over)-1-i%len(c.over)]
					heard := over(slices.Concat(make([]int16, c.after*second), at(level, trimmed(pcm)), make([]int16, second/2)), at(c.echo, behind.pcm))
					if len(r.listen(t, slices.Concat(make([]int16, second/2), heard, make([]int16, 4*second)), voiceapi.Bar(pb.Sensitivity_SENSITIVITY_NORMAL)).starts) > 0 {
						before++
					}
					if len(all.over(t, r, heard, behind.text).starts) > 0 {
						after++
					}
				}
				t.Logf("%d of %d without looking for an order, %d with", before, len(files), after)
				assert.GreaterOrEqual(t, 100*after, c.least*len(files))
			})
		}
		for _, echo := range []struct {
			name string
			make func(*rand.Rand, []int16) []int16
			read []reply
			most int // false stops, as last measured
		}{
			{"of long replies at -70 dB", func(_ *rand.Rand, pcm []int16) []int16 { return at(-70, pcm) }, long, 0},
			{"of long replies at -42 dB", func(_ *rand.Rand, pcm []int16) []int16 { return at(-42, pcm) }, long, 2},
			{"of long replies in patches at -30 dB", func(dice *rand.Rand, pcm []int16) []int16 { return patches(dice, at(-30, pcm)) }, long, 1},
			{"all through at -42 dB", func(_ *rand.Rand, pcm []int16) []int16 { return at(-42, pcm) }, read, 1},
			{"all through at -48 dB", func(_ *rand.Rand, pcm []int16) []int16 { return at(-48, pcm) }, read, 0},
			{"in patches at -30 dB", func(dice *rand.Rand, pcm []int16) []int16 { return patches(dice, at(-30, pcm)) }, read, 3},
			{"in patches at -20 dB", func(dice *rand.Rand, pcm []int16) []int16 { return patches(dice, at(-20, pcm)) }, read, 3},
			{"of long replies in patches at -20 dB", func(dice *rand.Rand, pcm []int16) []int16 { return patches(dice, at(-20, pcm)) }, long, 0},
			{"in patches at -26 dB", func(dice *rand.Rand, pcm []int16) []int16 { return patches(dice, at(-26, pcm)) }, read, 3},
		} {
			t.Run("echo "+echo.name, func(t *testing.T) {
				t.Parallel()
				dice := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- the same each time
				all, bar, samples := &aside{}, 0, 0
				for _, said := range echo.read {
					orders := all.orders
					if f := all.over(t, r, echo.make(dice, said.pcm), said.text); len(f.starts) > all.orders-orders {
						bar++
					}
					samples += len(said.pcm)
				}
				t.Logf("%d replies of %d s in all, %d transcriptions, %d taken for an order (%s), %d ended by the bar", len(echo.read), samples/second, all.heard, all.orders, strings.Join(all.words, " "), bar)
				assert.LessOrEqual(t, all.orders, echo.most)
			})
		}
	})
	var after []time.Duration
	for line := range strings.Lines(r.logs.String()) {
		if _, took, ok := strings.Cut(line, `a short order was heard over a reply"`); ok {
			_, took, _ = strings.Cut(took, " after=")
			d, err := time.ParseDuration(strings.Fields(took)[0])
			require.NoError(t, err)
			after = append(after, d)
		}
	}
	t.Logf("from the end of the order to hearing it: half within %v, 95%% within %v", percentile(after, 50), percentile(after, 95))
}

// byItsWords has all but long speech judged by its words, as a phone's short "stop" is.
func byItsWords() *listening.Bar {
	bar := *voiceapi.Bar(pb.Sensitivity_SENSITIVITY_NORMAL)
	bar.MinSpeech = 450 * time.Millisecond
	return &bar
}

// TestAccuracyOfAnEarlyStop has 150 people say "stop" in the first seconds of a reply
// that says it too, and again when nothing came of it. Then replies that say it two and
// three times come back as echo.
func TestAccuracyOfAnEarlyStop(t *testing.T) {
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, replyVoices)
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	say := func(t *testing.T, text, voice string) []int16 {
		said := &recorder{}
		require.NoError(t, kokoro.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: voice}, said))
		return trimmed(resampled(said.pcm, kokoro.Encoding().SampleRate))
	}
	files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "words", "stop", "*.wav"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	slices.Sort(files)
	for _, reply := range []struct {
		name, text  string
		first, both int // the least in 100 that end it at once, and with the second
	}{
		{"says it later on", "Honey bees live in groups of many thousands. They talk by dancing, and share where the flowers are. In winter they gather in a ball, and never stop moving to keep warm.", 88, 88},
		{"starts with it", "Stop signs were first used in Detroit. They were white, and later yellow. Red came much later, once a dye was found that didn't fade.", 0, 25},
	} {
		behind := say(t, reply.text, replyVoices[0])
		for _, at1 := range []float64{1, 1.5, 2, 2.5} {
			t.Run(fmt.Sprintf("stop %v s into a reply that %s", at1, reply.name), func(t *testing.T) {
				t.Parallel()
				first, again := 0, 0
				for i, file := range files {
					pcm, _ := readWAV(t, file)
					word, at2 := at(-16, trimmed(pcm)), at1+[]float64{1.5, 1.75, 2}[i%3]
					mic := make([]int16, int((at2+1.5)*second))
					copy(mic[int(at1*second):], word)
					copy(mic[int(at2*second):], word)
					all := &aside{bar: byItsWords()}
					starts := all.over(t, r, over(mic, at(-70, behind)), reply.text).starts
					switch {
					case len(starts) == 0:
					case starts[0] < int64((at2+0.5)*second): // over begins with half a second of silence
						first++
					default:
						again++
					}
				}
				t.Logf("%d of %d the first time, %d more the second", first, len(files), again)
				assert.GreaterOrEqual(t, 100*first, reply.first*len(files))
				assert.GreaterOrEqual(t, 100*(first+again), reply.both*len(files))
			})
		}
	}
	filler := strings.Fields("the red bus goes along the river and over a bridge to a market where people buy bread and apples and then it goes back by the old road")
	t.Run("echo of replies that say it again and again", func(t *testing.T) {
		t.Parallel()
		dice, all, replies := rand.New(rand.NewPCG(3, 4)), &aside{bar: byItsWords()}, 0 // #nosec G404 -- the same each time
		for _, voice := range replyVoices {
			word, read := say(t, "Stop.", voice), map[int][]int16{}
			for n := 2; n <= len(filler); n += 3 {
				read[n] = say(t, strings.Join(filler[:n], " ")+".", voice)
			}
			for _, times := range []int{2, 3} {
				for _, gap := range []float64{1, 1.5, 2, 3, 5} {
					rest, words := make([]int16, max(0, int(gap*second)-len(word))), 0
					for n, pcm := range read {
						if n > words && len(pcm) <= len(rest) {
							words = n
						}
					}
					if words > 0 {
						copy(rest, at(-21, read[words]))
					}
					text, mic := "", []int16(nil)
					for n := range times {
						if n > 0 {
							text += strings.Join(filler[:words], " ") + ". "
							mic = append(mic, patches(dice, rest)...)
						}
						text += "Stop. "
						mic = append(mic, at(-21, word)...)
					}
					all.over(t, r, mic, text)
					replies++
				}
			}
		}
		t.Logf("%d replies, %d transcriptions, %d taken for an order (%s)", replies, all.heard, all.orders, strings.Join(all.words, " "))
		assert.Zero(t, all.orders)
	})
}

// readTimed is text as a voice says it, and when each word is played by aside.over.
func readTimed(t *testing.T, kokoro provider.Synthesiser, text, voice string) ([]int16, []doubt.Said) {
	t.Helper()
	said, words := &recorder{}, []doubt.Said{}
	when := func(sample int64) time.Time {
		return time.Unix(1, 0).Add(time.Second/2 + time.Duration(sample)*time.Second/time.Duration(kokoro.Encoding().SampleRate))
	}
	require.NoError(t, kokoro.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(text), Voice: voice, Place: func(_ int64, more []provider.WordAt) {
		for _, w := range more {
			words = append(words, doubt.Said{Text: w.Text, From: when(w.From), To: when(w.To)})
		}
	}}, said))
	require.NotEmpty(t, words, "engines/onnx.sh builds an engine that tells")
	return resampled(said.pcm, kokoro.Encoding().SampleRate), words
}

// TestAccuracyOfAReplysOwnStop has it known when a reply said "stop".
func TestAccuracyOfAReplysOwnStop(t *testing.T) {
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, replyVoices)
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "words", "stop", "*.wav"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	text := "Stop signs were first used in Detroit. They were white, and later yellow. Red came much later, once a dye was found that didn't fade."
	behind, played := readTimed(t, kokoro, text, replyVoices[0])
	for _, from := range []float64{1.5, 2} {
		t.Run(fmt.Sprintf("stop %v s into it", from), func(t *testing.T) {
			t.Parallel()
			ended := 0
			for _, file := range files {
				pcm, _ := readWAV(t, file)
				mic := slices.Concat(make([]int16, int(from*second)), at(-16, trimmed(pcm)), make([]int16, second))
				if len((&aside{bar: byItsWords(), played: played}).over(t, r, over(mic, at(-70, behind)), text).starts) > 0 {
					ended++
				}
			}
			t.Logf("%d of %d", ended, len(files))
			assert.GreaterOrEqual(t, 100*ended, 80*len(files))
		})
	}
	type echo struct {
		text   string
		pcm    []int16
		played []doubt.Said
	}
	var said []echo
	for _, voice := range replyVoices {
		for _, text := range []string{
			"Stop the service first, with its own command. Then stop the queue as well. Last, start both again.",
			"Stop, look and listen. That is what we were told. Do not stop on the track, and never stop looking.",
			"You asked how to end it. Press stop once. Press stop twice to clear it, and hold stop to shut it down.",
		} {
			pcm, words := readTimed(t, kokoro, text, voice)
			said = append(said, echo{text, at(-21, pcm), words})
		}
	}
	// ended is how many of the replies ended themselves, by how late they came back.
	var mu sync.Mutex
	ended, replies := map[float64]int{}, 0
	lates := []float64{0, 0.3, 0.6, 1}
	t.Run("echo", func(t *testing.T) {
		for seed := range uint64(6) {
			dice := rand.New(rand.NewPCG(5, 7+seed)) // #nosec G404 -- the same each time
			for _, late := range lates {
				var left [][]int16
				for _, e := range said {
					left = append(left, slices.Concat(make([]int16, int(late*second)), patches(dice, e.pcm)))
				}
				replies += len(left)
				t.Run(fmt.Sprintf("%v s late, %d", late, seed), func(t *testing.T) {
					t.Parallel()
					for i, e := range said {
						if a := (&aside{bar: byItsWords(), played: e.played}); len(a.over(t, r, left[i], e.text).starts) > 0 {
							mu.Lock()
							ended[late]++
							mu.Unlock()
							t.Logf("reply %d: %s", i, strings.Join(a.words, " "))
						}
					}
				})
			}
		}
	})
	all := 0
	for _, late := range lates {
		all += ended[late]
		t.Logf("%v s late: %d of %d", late, ended[late], replies/len(lates))
	}
	// Scraps of other words are heard as "stop" now and then, wherever the reply's own
	// was. On 27 December 2026 that ended 18 of these 576, and 8 of the 144 that were 1 s
	// late.
	assert.LessOrEqual(t, all, byChance(18, 576, replies), "of %d", replies)
	assert.LessOrEqual(t, ended[1], byChance(8, 144, replies/len(lates)), "of those 1 s late")
}

// byChance is the most of n that a rate measured as had of of comes to by chance: three
// standard deviations of a binomial over it, which about 3 such runs in 1000 go beyond.
// So 18 of 576 (3.1%) may be 30 (5.2%), and 8 of 144 (5.6%) may be 16 (11%).
func byChance(had, of, n int) int {
	rate := float64(had) / float64(of)
	return int(float64(n)*rate + 3*math.Sqrt(float64(n)*rate*(1-rate)))
}
