package cli_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// answer is "send" said as one, not cut out of a sentence.
const answer = "Send."

// lone is a word said alone as it was heard.
type lone struct {
	Set, Among, Said, Heard string
	Sure                    float64
	// Counts is that the page takes it for an answer, if it waits for that word.
	Counts bool
}

// saying are Kokoro's voices that say "send" as an answer: nobody has recorded that.
var saying = map[string][]string{
	"choosing": {"af_alloy", "af_bella", "af_jessica", "af_nicole", "af_river", "af_sky", "am_echo", "am_fenrir", "am_michael", "am_puck", "bf_alice", "bf_isabella", "bm_daniel", "bm_george"},
	"judging":  {"af_aoede", "af_heart", "af_kore", "af_nova", "af_sarah", "am_adam", "am_eric", "am_liam", "am_onyx", "am_santa", "bf_emma", "bf_lily", "bm_fable", "bm_lewis"},
}

// TestAccuracyOfAnAnswer has Kokoro's voices say "send", and people say it and what
// sounds like it in the middle of a sentence, and scraps of other talk, in quiet and
// with others talking.
func TestAccuracyOfAnAnswer(t *testing.T) {
	r := newRealSaying(t, realTranscriber(t), 200*time.Millisecond, slices.Concat(saying["choosing"], saying["judging"]))
	kokoro, _, err := r.set.Synthesiser("")
	require.NoError(t, err)
	dir := filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), "alone")
	var all []lone
	hear := func(t *testing.T, set, among, said string, pcm []int16) {
		f := r.listen(t, slices.Concat(make([]int16, second/2), pcm, make([]int16, 4*second)), nil)
		for _, s := range f.said {
			one := lone{Set: set, Among: among, Said: said, Heard: strings.ToLower(strings.Trim(s.Text.Reveal(), " .!?,")), Counts: len(doubt.Find(s)) == 0 || doubt.Answers(s)}
			if len(s.Words) == 1 {
				one.Sure = s.Words[0].Confidence
			}
			all = append(all, one)
		}
	}
	// One after another: all at once, a slow engine keeps the last ones waiting for too long.
	t.Run("of", func(t *testing.T) {
		for set, others := range map[string][]*clip{"choosing": r.clips["australian"][:150], "judging": r.clips["australian"][150:300]} {
			words, err := filepath.Glob(filepath.Join(dir, set, "*"))
			require.NoError(t, err)
			require.NotEmpty(t, words)
			for _, word := range words {
				said := filepath.Base(word)
				t.Run(set+" "+said, func(t *testing.T) {
					files, err := filepath.Glob(filepath.Join(word, "*.wav"))
					require.NoError(t, err)
					for i, file := range files {
						pcm, _ := readWAV(t, file)
						pcm = at(-26, trimmed(pcm))
						hear(t, set, "quiet", said, pcm)
						hear(t, set, "others", said, over(pcm, at(-38, others[i%len(others)].pcm)))
					}
				})
			}
			for _, voice := range saying[set] {
				t.Run(set+" answer by "+voice, func(t *testing.T) {
					for i, rate := range []float32{0.8, 1, 1.2, 1.4} {
						said := &recorder{}
						require.NoError(t, kokoro.Synthesise(t.Context(), &provider.Speech{Text: content.NewText("Send."), Voice: voice, Rate: rate}, said))
						pcm := at(-26, trimmed(resampled(said.pcm, kokoro.Encoding().SampleRate)))
						hear(t, set, "quiet", answer, pcm)
						hear(t, set, "others", answer, over(pcm, at(-38, others[i].pcm)))
						hear(t, set, "loud", answer, over(pcm, at(-32, others[i+4].pcm)))
					}
				})
			}
			// Other people's talk for each set.
			t.Run(set+" scraps", func(t *testing.T) {
				dice := rand.New(rand.NewPCG(uint64(len(set)), 5)) // #nosec G404 -- the same each time
				for i, c := range others {
					hear(t, set, "scrap", "scrap", at(-26, scrap(dice, c.pcm, (250+i%6*90)*second/1000)))
				}
			})
		}
	})
	model := os.Getenv("SLOP_VOICE_ACCURACY_MODEL")
	raw, err := json.Marshal(all)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("SLOP_VOICE_ACCURACY"), fmt.Sprintf("answers-%s.json", model)), raw, 0o600))
	taken(t, all, "choosing")
	meant, others := taken(t, all, "judging")
	// Parakeet writes hardly more of them down as "send". Whisper takes more of the others.
	assert.GreaterOrEqual(t, meant, 0.35)
	assert.LessOrEqual(t, others, 0.02)
}

// taken logs how much is written down as "send", by how sure of it the model was. It
// returns the shares that count of the answers, and of all that isn't "send".
func taken(t *testing.T, all []lone, set string) (meant, others float64) {
	t.Helper()
	count := func(how string, holds func(one lone) bool) map[string]float64 {
		said, as := map[string]int{}, map[string]int{}
		for _, one := range all {
			kind := one.Said
			if kind != answer && kind != "send" {
				kind = "others"
			}
			if one.Set == set {
				said[kind]++
				if one.Heard == "send" && holds(one) {
					as[kind]++
				}
			}
		}
		t.Logf("%s, %s: %d of %d answers, %d of %d cut out of a sentence, and %d of %d others",
			set, how, as[answer], said[answer], as["send"], said["send"], as["others"], said["others"])
		shares := map[string]float64{}
		for kind, n := range said {
			shares[kind] = float64(as[kind]) / float64(n)
		}
		return shares
	}
	for _, sure := range []float64{0, 0.1, 0.2, 0.25, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8} {
		count(fmt.Sprintf("at least %.2f sure", sure), func(one lone) bool { return one.Sure >= sure })
	}
	shares := count("that count", func(one lone) bool { return one.Counts })
	return shares[answer], shares["others"]
}
