package cli_test

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// orderHeard is a sound over a reply that was written down as an order, and how sure the
// model said it was of its least sure word, before any scale for orders.
type orderHeard struct {
	text string
	sure float64
	own  bool // the reply had just said such a word itself
}

// ordersIn is every sound in pcm that is written down as an order, over a reply of those
// words, which goes on.
func (r *real) ordersIn(t *testing.T, pcm []int16, played []doubt.Said) (orders []orderHeard, sounds int) {
	t.Helper()
	start := time.Unix(1, 0)
	replies := []doubt.Reply{{Began: start.Add(time.Second / 2), Timed: true, Words: played}}
	for _, w := range played {
		replies[0].Text = content.NewText(replies[0].Text.Reveal() + " " + w.Text.Reveal())
	}
	r.listenOver(t, slices.Concat(make([]int16, second/2), pcm, make([]int16, 4*second)), byItsWords(), func(said *provider.Transcription, o *listening.Overheard, at time.Duration) *listening.Verdict {
		sounds++
		j := new(doubt.Orders).Judge(said, replies, &doubt.Over{From: start.Add(at - o.At.Sub(o.From))}, start.Add(at))
		if j.Not != "other words" {
			o := orderHeard{text: said.Text.Reveal(), sure: 1, own: j.Near > 0}
			for _, w := range said.Words {
				o.sure = min(o.sure, w.Confidence)
			}
			orders = append(orders, o)
		}
		return &listening.Verdict{Not: "only counted"}
	})
	return orders, sounds
}

// spread is how many of orders are at least so sure.
func spread(orders []orderHeard) string {
	var s strings.Builder
	for limit := 0; limit < 100; limit += 5 {
		n := 0
		for _, o := range orders {
			if o.sure >= float64(limit)/100 {
				n++
			}
		}
		fmt.Fprintf(&s, " %.2f:%d", float64(limit)/100, n)
	}
	return s.String()
}

// TestSurenessOfAnOrder asks nothing. It shows how sure a model is of people's orders and of
// what it makes of echoes, to choose its limits on: see sure.go of transcribecpp. None of
// the people, replies or voices are those of the tests that judge the limits.
func TestSurenessOfAnOrder(t *testing.T) {
	voices := []string{"af_nova", "af_sarah", "am_eric", "am_puck", "bf_alice", "bf_isabella", "bm_fable", "bm_lewis"}
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, voices)
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	type reply struct {
		pcm    []int16
		played []doubt.Said
	}
	var read []reply
	for _, text := range []string{
		"The bus to the top of the hill has stopped running, so walk up the steps from the station.",
		"Stop the timer when the water boils, then start it again for the pasta. Don't stop stirring.",
		"I stepped through the script. It stops at line forty, starts over, and then stops for good.",
		"Your disk is almost full. The biggest folder is the old photos, and next come the backups.",
		"Cancel the first booking before you make the second. The hotel is quiet, and close to the shops.",
		"The tests pass on Linux. On the other machine two of them fail, since the clock there is wrong.",
	} {
		for _, voice := range voices {
			pcm, played := readTimed(t, kokoro, text, voice)
			read = append(read, reply{pcm, played})
		}
	}
	people := func(word string, level, echo float64) {
		t.Run(fmt.Sprintf("%s at %v dB, echo at %v dB", word, level, echo), func(t *testing.T) {
			t.Parallel()
			files, err := filepath.Glob(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "others", word, "*.wav"))
			require.NoError(t, err)
			if len(files) == 0 {
				t.Skip("accuracy/fetch.py --others gets the recordings")
			}
			slices.Sort(files)
			var surest []orderHeard
			for i, file := range files {
				pcm, _ := readWAV(t, file)
				mic := slices.Concat(make([]int16, second), at(level, trimmed(pcm)), make([]int16, second/2))
				behind := read[i%len(read)]
				if orders, _ := r.ordersIn(t, over(mic, at(echo, behind.pcm)), behind.played); len(orders) > 0 {
					surest = append(surest, slices.MaxFunc(orders, func(a, b orderHeard) int { return cmp.Compare(a.sure, b.sure) }))
				}
			}
			t.Logf("people %d, written as an order and at least so sure:%s", len(files), spread(surest))
		})
	}
	people("stop", -16, -70)
	people("stop", -20, -50)
	people("stop", -30, -50)
	for _, word := range []string{"up", "off", "go", "down", "left"} {
		people(word, -16, -70)
	}
	for _, level := range []float64{-16, -21, -30} {
		for seed := range uint64(4) {
			t.Run(fmt.Sprintf("echo in patches at %v dB, %d", level, seed), func(t *testing.T) {
				t.Parallel()
				dice := rand.New(rand.NewPCG(11, seed)) // #nosec G404 -- the same each time
				var own, others []orderHeard
				sounds := 0
				for _, said := range read {
					orders, n := r.ordersIn(t, patches(dice, at(level, said.pcm)), said.played)
					sounds += n
					for _, o := range orders {
						if o.own {
							own = append(own, o)
						} else {
							others = append(others, o)
						}
					}
				}
				t.Logf("echo sounds %d. Of the reply's own order, at least so sure:%s. Of other words:%s", sounds, spread(own), spread(others))
			})
		}
	}
}
