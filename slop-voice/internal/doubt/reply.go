package doubt

import (
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// fastest is more letters a second than any voice reads, spaces included: over the
// first words of a reply they come to 22 at most, and pauses and numbers only slow
// them down (accuracy/README.md).
const fastest = 25

// Reply is what is being read aloud, or was a moment ago.
type Reply struct {
	Text content.Text
	// Began is when the first of it could be heard, and Ended when the last could,
	// or zero while it goes on.
	Began, Ended time.Time
	Rate         float32 // how fast it is read, 1 or 0 being as usual
}

// read is every word that can have been heard of it by at. It has too many rather
// than too few: one that is missing couldn't be told from the user's.
func (r *Reply) read(at time.Time) []string {
	if !r.Ended.IsZero() && r.Ended.Before(at) {
		at = r.Ended
	}
	rate := float64(r.Rate)
	if rate == 0 {
		rate = 1
	}
	words := plainWords(r.Text)
	left := at.Sub(r.Began).Seconds() * fastest * rate
	for i, w := range words {
		if left < 0 {
			return words[:i]
		}
		left-- // the space
		for _, c := range w {
			if c < 0x80 { // a voice may leave out what isn't its language's
				left--
			}
		}
	}
	return words
}

// Orders tells the user's orders to be silent from the echo of a conversation's
// replies. Its zero value has heard none.
type Orders struct {
	refused []refused
}

// refused is an order that may have been an echo, and was as loud as the user's and
// surely heard.
type refused struct {
	order string
	at    time.Time
}

// Judgement is what a short sound over a reply was taken for.
type Judgement struct {
	Not  string  // why it isn't the user's order to be silent, or "" if it is
	Sure float64 // how sure the engine was of its words
	// The rest is only for an order that the reply has in it too. Echoes is how many
	// words read by then it can be the echo of, Before how many like it were refused
	// since the reply began, and Lacks what it took to count all the same.
	Echoes, Before int
	Lacks          string
	// Loud: it was as loud and sure as the user's, so if it was refused it may
	// have been.
	Loud bool
}

// Judge says what said was, a sound over replies that ended at at.
func (o *Orders) Judge(said *provider.Transcription, replies []Reply, over *Over, at time.Time) *Judgement {
	j := &Judgement{Sure: leastSure(said)}
	if !silencing(said) {
		j.Not = "other words"
		return j
	}
	since, has := at, false
	for i := range replies {
		j.Echoes += echoes(said, replies[i].read(at))
		has = has || echoes(said, plainWords(replies[i].Text)) > 0
		if replies[i].Began.Before(since) {
			since = replies[i].Began
		}
	}
	if has {
		o.weigh(j, strings.Join(telling(said), " "), over, since, at)
		return j
	}
	needed := sureOrder
	if over.Clean {
		needed = sureAlone
	}
	if j.Sure < needed {
		j.Not = "not sure"
	}
	return j
}

// weigh decides on an order that is in the replies too, which began at since. Until
// they have read it out it can't be its echo, but scraps of other words are heard as
// orders as well, so it takes more than in a reply without it.
func (o *Orders) weigh(j *Judgement, order string, over *Over, since, at time.Time) {
	o.refused = slices.DeleteFunc(o.refused, func(r refused) bool { return r.at.Before(since) })
	for _, r := range o.refused {
		if r.order == order {
			j.Before++
		}
	}
	j.Loud = over.Level >= loudOrder && j.Sure >= sureOrder
	switch {
	case !j.Loud:
		j.Lacks = "loud and sure"
	case over.Clean && over.Still:
	case !over.Lone:
		j.Lacks = "no other sound"
	case j.Echoes == 0:
	case !over.Quiet:
		j.Lacks = "quiet"
	case j.Sure < surelySaid:
		j.Lacks = "surer"
	case j.Before < j.Echoes:
		// Each echo is of a word of its own, so with more of them than words one was
		// the user's.
		j.Lacks = "more than its echoes"
	}
	if j.Lacks == "" {
		return
	}
	j.Not = "in the reply"
	if j.Loud && j.Sure >= surelySaid {
		o.refused = append(o.refused, refused{order: order, at: at})
	}
}

// telling is the words of an order that say what it is. The echo of "stop" and the
// start of the next word is heard as "stop it" too, so the rest prove nothing.
func telling(said *provider.Transcription) []string {
	return slices.DeleteFunc(plainWords(said.Text), func(w string) bool { return w == "it" || w == "be" || w == "please" })
}

// echoes is how many times all of said may be from the words read aloud. A word's
// start is easily lost, and "stopped" and "top" are also heard as "stop".
func echoes(said *provider.Transcription, read []string) int {
	least := len(read)
	for _, heard := range telling(said) {
		part := heard
		if len(heard) > 3 {
			part = heard[1:]
		}
		n := 0
		for _, w := range read {
			if strings.Contains(w, part) || (heard == "stop" && soundsLikeStop.MatchString(w)) {
				n++
			}
		}
		least = min(least, n)
	}
	return least
}
