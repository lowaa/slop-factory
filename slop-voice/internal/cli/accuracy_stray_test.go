package cli_test

import (
	"encoding/json"
	"fmt"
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

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// tally is what a hands-free page would have sent by itself, and held back.
type tally struct{ sent, brief, madeUp, nothing int }

func (c *tally) String() string {
	return fmt.Sprintf("%d sent, %d held back as brief, %d as made up, %d with no words", c.sent, c.brief, c.madeUp, c.nothing)
}

// tell has the pipeline hear pcm in a quiet room, and adds what came of it. It
// returns what would have been sent.
func (c *tally) tell(t *testing.T, r *real, pcm []int16) []string {
	t.Helper()
	var sent []string
	f := r.listen(t, slices.Concat(make([]int16, second/2), pcm, make([]int16, 4*second)), nil)
	if len(f.said) == 0 {
		c.nothing++
	}
	for i, said := range f.said {
		switch text := said.Text.Reveal(); {
		case strings.Trim(text, " .") == "":
			c.nothing++
		case doubt.Stray(said, f.sounds[i].Speech, true) == doubt.Brief:
			c.brief++
		case doubt.Stray(said, f.sounds[i].Speech, true) == doubt.MadeUp:
			c.madeUp++
		default:
			c.sent++
			sent = append(sent, text)
		}
	}
	return sent
}

// scrap is so much of a recording, from anywhere that isn't a pause.
func scrap(dice *rand.Rand, pcm []int16, long int) []int16 {
	const step = second / 10
	pcm = trimmed(pcm)
	var energy []float64
	for part := range slices.Chunk(pcm, step) {
		sum := 0.0
		for _, s := range part {
			sum += float64(s) * float64(s)
		}
		energy = append(energy, sum)
	}
	for {
		from := dice.IntN(len(energy))
		if energy[from] > slices.Max(energy)/5 {
			return pcm[from*step : min(len(pcm), from*step+long)]
		}
	}
}

// TestAccuracyOfScraps counts what would be sent of talk that isn't meant for
// the microphone, or isn't talk.
func TestAccuracyOfScraps(t *testing.T) {
	r := newReal(t)
	for _, level := range []float64{-26, -40, -50} {
		for _, ms := range []int{150, 300, 500, 700, 1000} {
			t.Run(fmt.Sprintf("%d ms at %v dB", ms, level), func(t *testing.T) {
				t.Parallel()
				c, short, dice := &tally{}, map[string]int{}, rand.New(rand.NewPCG(uint64(ms), 1)) // #nosec G404 G115 -- the same each time
				for i := range 60 {
					clip := r.clips["australian"][(5*i+ms)%len(r.clips["australian"])]
					for _, text := range c.tell(t, r, at(level, scrap(dice, clip.pcm, ms*second/1000))) {
						plain := strings.ToLower(strings.Trim(text, " .!"))
						short[plain]++
						assert.NotContains(t, []string{"thank you", "thanks", "thanks for watching", "bye", "playwright"}, plain)
					}
				}
				t.Log(c)
				if ms <= 300 {
					t.Log(short)
					assert.LessOrEqual(t, c.sent-short["stop"], 3) // the page keeps that to itself
				}
			})
		}
	}
	t.Run("silence, hiss and taps", func(t *testing.T) {
		t.Parallel()
		quiet := &tally{}
		for i := range 20 {
			long := (i + 1) * second / 10
			quiet.tell(t, r, make([]int16, long))
			quiet.tell(t, r, at(-45+float64(i%4)*5, hiss(long)))
			quiet.tell(t, r, at(-30, taps(4*long)))
		}
		t.Log(quiet)
		assert.Zero(t, quiet.sent)
	})
}

// TestAccuracyOfWholeSentences has nothing held back that ended in one turn.
func TestAccuracyOfWholeSentences(t *testing.T) {
	r := newReal(t)
	for name, sound := range map[string]func([]int16) []int16{
		"as recorded": func(pcm []int16) []int16 { return pcm }, "at -42 dB": func(pcm []int16) []int16 { return at(-42, pcm) },
	} {
		for _, set := range []string{"australian", "one_sentence"} {
			t.Run(set+" "+name, func(t *testing.T) {
				t.Parallel()
				whole, split := &tally{}, &tally{}
				for _, clip := range r.clips[set][:100] {
					c := &tally{}
					c.tell(t, r, sound(trimmed(clip.pcm)))
					into := whole
					if c.sent+c.brief+c.madeUp+c.nothing > 1 {
						into = split
					}
					into.sent, into.brief, into.madeUp, into.nothing = into.sent+c.sent, into.brief+c.brief, into.madeUp+c.madeUp, into.nothing+c.nothing
				}
				t.Logf("in one turn: %v. Parts of the others: %v", whole, split)
				assert.LessOrEqual(t, whole.brief+whole.madeUp, 1)
			})
		}
	}
}

// TestAccuracyOfOneWord has people say an answer or a command, and other
// words that might be taken for one.
func TestAccuracyOfOneWord(t *testing.T) {
	r := newReal(t)
	hear := func(word, among string, sound func(i int, pcm []int16) []int16) {
		t.Run(word+among, func(t *testing.T) {
			t.Parallel()
			files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "words", word, "*.wav"))
			require.NoError(t, err)
			require.NotEmpty(t, files)
			slices.Sort(files)
			c, others := &tally{}, map[string]int{}
			for i, file := range files {
				pcm, _ := readWAV(t, file)
				for _, text := range c.tell(t, r, sound(i, pcm)) {
					if text = strings.ToLower(strings.Trim(text, " .!?,")); text != word {
						others[text]++
					}
				}
			}
			t.Logf("%v. Sent as something else: %v", c, others)
			switch {
			case among != "":
				assert.GreaterOrEqual(t, 100*c.sent, 70*len(files), word)
			case slices.Contains([]string{"yes", "no", "stop", "go"}, word):
				assert.GreaterOrEqual(t, 100*c.sent, 80*len(files), word)
				for _, wrong := range []string{"yes", "no", "stop", "cancel", "start"} {
					assert.Zero(t, others[wrong], "%s sent as %s", word, wrong)
				}
			default:
				assert.LessOrEqual(t, 100*c.sent, 5*len(files), word)
			}
		})
	}
	for _, word := range []string{"yes", "no", "stop", "go", "up", "down", "left", "off"} {
		hear(word, "", func(_ int, pcm []int16) []int16 { return pcm })
	}
	hear("stop", " among others", func(i int, pcm []int16) []int16 {
		return over(at(-20, pcm), at(-32, r.among(r.clips["australian"][i])))
	})
}

// TestAccuracyOfShortCommands has Kokoro's voices say what no recordings are of.
func TestAccuracyOfShortCommands(t *testing.T) {
	voices := []string{"af_heart", "af_bella", "af_nova", "am_adam", "am_eric", "am_michael", "bf_alice", "bf_emma", "bf_lily", "bm_daniel", "bm_george", "bm_lewis"}
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, voices)
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	for _, phrase := range []string{"Cancel.", "Go ahead.", "Cancel that.", "Cancel the turn.", "Second.", "Third.", "Two.", "Merge it.", "Do it.", "Carry on.", "Run the tests.", "Try again.", "Not yet.", "Show me.", "Start the build.", "Start over.", "Stop the server.", "Dismiss that.", "Dismiss all.", "Discard that.", "Send that.", "Thank you."} {
		t.Run(phrase, func(t *testing.T) {
			t.Parallel()
			c, sent := &tally{}, map[string]int{}
			for _, voice := range voices {
				said := &recorder{}
				require.NoError(t, kokoro.Synthesise(t.Context(), &provider.Speech{Text: content.NewText(phrase), Voice: voice}, said))
				for _, text := range c.tell(t, r, at(-26, resampled(said.pcm, kokoro.Encoding().SampleRate))) {
					sent[text]++
				}
			}
			t.Logf("%v: %v", c, sent)
			switch {
			case phrase == "Thank you.":
				assert.Zero(t, c.sent)
			case strings.HasSuffix(phrase, " that."), phrase == "Dismiss all.":
				// The page heeds these though they are brief.
				assert.Equal(t, len(voices), c.sent+c.brief, phrase)
			case strings.Contains(phrase, " "):
				assert.Equal(t, len(voices), c.sent, phrase)
				assert.Zero(t, sent["Stop."], phrase)
			}
		})
	}
}

// TestAccuracyOfAVoiceFurtherAway leaves how loud each utterance was for
// accuracy/distance.ts, which has the page's rule tell the user from someone
// behind them. The two talk in turns, or the other one goes on all through.
func TestAccuracyOfAVoiceFurtherAway(t *testing.T) {
	r := newRealWith(t, noTranscriber, 200*time.Millisecond)
	const sentences, pause = 10, second * 3 / 2
	spoken := map[string][]*clip{}
	for _, c := range r.clips["australian"] {
		if len(spoken[c.Speaker]) < sentences {
			spoken[c.Speaker] = append(spoken[c.Speaker], c)
		}
	}
	type utterance struct {
		Conversation string
		Below        float64
		ByUser       bool
		Level        float64
	}
	var mu sync.Mutex
	var all []utterance
	t.Run("in turns and at once", func(t *testing.T) {
		for speaker, clips := range spoken {
			if len(clips) < 5 {
				continue
			}
			for _, below := range []float64{10, 15, 20, 25} {
				for _, throughout := range []bool{false, true} {
					name := fmt.Sprintf("%s, %v dB, throughout %v", speaker, below, throughout)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						pcm, user := r.conversation(clips, below, pause, throughout)
						f := r.listen(t, pcm, nil)
						mu.Lock()
						defer mu.Unlock()
						for i, s := range f.sounds {
							all = append(all, utterance{name, below, user(f.starts[i]-second/5, f.ends[i]), s.Level})
						}
					})
				}
			}
		}
	})
	raw, err := json.MarshalIndent(all, "", " ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "levels.json"), raw, 0o600))
}

// conversation is a user's clips, and someone else so much quieter. user
// reports whether the user spoke between two samples of it.
func (r *real) conversation(clips []*clip, below float64, pause int, throughout bool) (pcm []int16, user func(from, to int64) bool) {
	others := r.clips["finished"]
	usual := 0.0
	for _, c := range clips {
		usual += loudness(trimmed(c.pcm)) / float64(len(clips))
	}
	var turns [][2]int64
	for i, c := range clips {
		said, other := trimmed(c.pcm), at(usual-below, trimmed(others[i].pcm))
		if throughout {
			clear(other)
		}
		turns = append(turns, [2]int64{int64(len(pcm)), int64(len(pcm) + len(said))})
		pcm = slices.Concat(pcm, said, make([]int16, pause), other, make([]int16, pause))
	}
	if throughout {
		var behind []int16
		for _, c := range others[len(clips):] {
			behind = append(behind, at(usual-below, trimmed(c.pcm))...)
		}
		pcm = over(pcm, behind)
	}
	return append(pcm, make([]int16, 4*second)...), func(from, to int64) bool {
		return slices.ContainsFunc(turns, func(turn [2]int64) bool { return min(to, turn[1])-max(from, turn[0]) > second/5 })
	}
}

// TestLengthOfSpeech counts how much speech the detector finds in single words
// that somebody meant and in scraps of other talk. The Voice page puts what has
// hardly any out of the way. It needs no transcriber, so any machine will do.
func TestLengthOfSpeech(t *testing.T) {
	r := newRealWith(t, noTranscriber, 200*time.Millisecond)
	limits := []time.Duration{128, 160, 192, 224, 256, 288, 320, 352, 400}
	count := func(name string, sounds func(t *testing.T) [][]int16) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			within, all, unheard := make([]int, len(limits)), 0, 0
			for _, pcm := range sounds(t) {
				f := r.listen(t, slices.Concat(make([]int16, second/2), pcm, make([]int16, 4*second)), nil)
				if len(f.sounds) == 0 {
					unheard++
				}
				for _, s := range f.sounds {
					all++
					for i, limit := range limits {
						if s.Speech <= limit*time.Millisecond {
							within[i]++
						}
					}
				}
			}
			t.Logf("%s: %d utterances, %d recordings with none. With at most %d ms of speech: %d", name, all, unheard, limits, within)
		})
	}
	for _, level := range []float64{-26, -40, -50} {
		for _, ms := range []int{150, 300, 500, 700} {
			count(fmt.Sprintf("scraps of %d ms at %v dB", ms, level), func(*testing.T) (all [][]int16) {
				dice := rand.New(rand.NewPCG(uint64(ms), 1)) // #nosec G404 G115 -- those of TestAccuracyOfScraps
				for i := range 60 {
					clip := r.clips["australian"][(5*i+ms)%len(r.clips["australian"])]
					all = append(all, at(level, scrap(dice, clip.pcm, ms*second/1000)))
				}
				return all
			})
		}
	}
	for _, word := range []string{"yes", "no", "stop", "go", "up", "down", "left", "off"} {
		count(word, func(t *testing.T) (all [][]int16) {
			files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "words", word, "*.wav"))
			require.NoError(t, err)
			require.NotEmpty(t, files)
			for _, file := range files {
				pcm, _ := readWAV(t, file)
				all = append(all, pcm)
			}
			return all
		})
	}
}
