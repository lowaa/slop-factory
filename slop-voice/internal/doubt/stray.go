package doubt

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// These come from TestAccuracyOfScraps and what accuracy/README.md says of it.
const (
	// brief is the most speech that an engine makes a phrase of which nobody
	// said.
	brief = 400 * time.Millisecond
	// briefWord is that for a word alone: "stop" can be this long, and be
	// heard as "start".
	briefWord = 704 * time.Millisecond
	// briefAnswer is less than it takes to say even "no".
	briefAnswer = 250 * time.Millisecond
	// guessed is the confidence of a word that the engine only guessed at. One
	// said alone has little to go by, so most are far from sure.
	guessed = 0.25
	// sureOrder is that for an order over a reply that echoes, and sureAlone over
	// one that doesn't (TestAccuracyOfStopOverAReply).
	sureOrder = 0.6
	sureAlone = 0.25
	// loudOrder is how loud, in dB, somebody at the microphone is at least: a phone's
	// "stop" is -13 to -18.
	loudOrder = -20
)

var (
	// answers are what people do say on its own, in one word.
	answers = set("yes yeah yep yup no nope nah ok okay stop cancel go continue wait quiet correct right sure")
	// stock is what Whisper writes for hardly any speech: its training was full
	// of videos and their goodbyes.
	stock = regexp.MustCompile(`^(?:(?:thank you|thanks|thank you (?:very|so) much|(?:thanks|thank you) for (?:listening|watching)|` +
		`bye|goodbye|good night|good luck|(?:ill )?see you(?: next time| soon| later)?|have a (?:great|good|nice) day|` +
		`please subscribe|god bless(?: you)?|i love you|im sorry|sorry|amen|peace|you|mhm|hmm|um|uh|ah|oh)(?: |$))+$`)
)

// Stray is why nobody may have said any of said, or 0. speech is how long there
// was speech in it. alone means that nobody pressed anything to say it: a
// microphone that is always open hears more than what is meant for it.
func Stray(said *provider.Transcription, speech time.Duration, alone bool) Reason {
	words := plainWords(said.Text)
	if len(words) == 0 {
		return 0
	}
	distinct := map[string]bool{}
	for _, w := range words {
		distinct[w] = true
	}
	one := len(distinct) == 1
	switch {
	case one && answers[words[0]]:
		if alone && (speech < briefAnswer || (said.Words != nil && leastSure(said) < guessed)) {
			return Brief
		}
	case stock.MatchString(strings.Join(words, " ")), hinted(distinct, said.Vocabulary), listed(words, said.Orders):
		return MadeUp
	case alone && (speech <= brief || (one && speech <= briefWord)):
		return Brief
	}
	return 0
}

// silences are the whole utterances that the Voice page takes for "stop reading
// aloud": spoken_order.ts has them too.
var silences = set("stop cancel quiet silence shush")

// Over is how a sound came over a reply.
type Over struct {
	Level float64 // in dB
	// Clean: no other sound as loud came lately. Still: nothing loud at all has,
	// speech or not, and the reply has gone on for long enough to tell.
	Clean, Still bool
}

// NotSilence is why said, a short sound while aloud was being read, isn't
// somebody's order to be silent, or "" if it is. It may be an echo of that:
// scraps of one are often guessed to be "stop". Over a clean reply it needn't be as
// sure. Over a still one, what is sure and as loud as somebody at the microphone
// counts even if aloud has the word too. sure is how sure the engine was.
func NotSilence(said *provider.Transcription, aloud []content.Text, over *Over) (why string, sure float64) {
	sure = leastSure(said)
	needed := sureOrder
	if over.Clean {
		needed = sureAlone
	}
	near := over.Clean && over.Still && over.Level >= loudOrder && sure >= sureOrder
	switch {
	case !silencing(said):
		why = "other words"
	case !near && slices.ContainsFunc(aloud, func(t content.Text) bool { return echoes(said, t) }):
		why = "in the reply"
	case sure < needed:
		why = "not sure"
	}
	return why, sure
}

func silencing(said *provider.Transcription) bool {
	words := slices.DeleteFunc(plainWords(said.Text), func(w string) bool { return w == "please" })
	switch len(words) {
	case 1:
		return silences[words[0]]
	case 2:
		return slices.Contains([]string{"be quiet", "stop it", "stop talking", "stop speaking", "stop reading"}, strings.Join(words, " "))
	}
	return false
}

// soundsLikeStop are what "stop" is taken for, and so the other way round.
var soundsLikeStop = regexp.MustCompile(`^(?:start|step)`)

// echoes reports whether all of said may be from what is being read aloud. A
// word's start is easily lost, and "stopped" and "top" are also heard as "stop".
func echoes(said *provider.Transcription, aloud content.Text) bool {
	read := plainWords(aloud)
	for _, heard := range plainWords(said.Text) {
		part := heard
		if len(heard) > 3 {
			part = heard[1:]
		}
		if !slices.ContainsFunc(read, func(w string) bool {
			return strings.Contains(w, part) || (heard == "stop" && soundsLikeStop.MatchString(w))
		}) {
			return false
		}
	}
	return true
}

// hinted reports whether words are all from the vocabulary, in any order: that
// is how an engine repeats its hints. It also takes them for a site's name.
func hinted(words map[string]bool, vocabulary []content.Text) bool {
	if len(vocabulary) == 0 {
		return false
	}
	hints := map[string]bool{"com": true}
	for _, term := range vocabulary {
		for _, w := range plainWords(term) {
			hints[w] = true
		}
	}
	for w := range words {
		if !hints[w] {
			return false
		}
	}
	return true
}

// listed reports whether words are several of the orders and nothing else. One
// alone is what somebody says; an engine that repeats its hints writes a list.
func listed(words []string, orders []string) bool {
	left, found := strings.Join(words, " ")+" ", map[string]bool{}
	for left != "" {
		at := slices.IndexFunc(orders, func(o string) bool { return strings.HasPrefix(left, strings.ToLower(o)+" ") })
		if at < 0 {
			return false
		}
		found[orders[at]] = true
		left = left[len(orders[at])+1:]
	}
	return len(found) > 1
}

func leastSure(said *provider.Transcription) float64 {
	least := 1.0
	for _, w := range said.Words {
		least = min(least, w.Confidence)
	}
	return least
}

// plainWords is t's words without marks: "go-server-kit" is three.
func plainWords(t content.Text) []string {
	return strings.FieldsFunc(strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(t.Reveal())), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
