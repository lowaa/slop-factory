package voiceapi

import (
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

const (
	// farthest is the longest that a device may take to sound speech for what the
	// microphone hears to be matched with it.
	farthest = 500 * time.Millisecond
	// silent is how long a client that is playing speech may say nothing of it. It
	// tells of every speechChunk.
	silent = time.Second
)

// timing is when the words of a playback were played: the synthesiser says where
// they are in its sound, and the client how far it has got.
type timing struct {
	words   []provider.WordAt
	placed  int64 // the samples that words is complete for
	reports []progress
	delayed bool // by more than farthest, or nobody knows
}

type progress struct {
	played int64
	at     time.Time
}

func (t *timing) place(until int64, words []provider.WordAt) {
	t.words, t.placed = append(t.words, words...), until
}

func (t *timing) report(played int64, at time.Time, delayMs *int32) {
	t.reports = append(t.reports, progress{played, at})
	t.delayed = delayMs == nil || time.Duration(*delayMs)*time.Millisecond > farthest
}

// said is the words with when each was played or will be, or false if that would be
// a guess. sent is how much the client was given.
func (t *timing) said(sent int64, now time.Time) ([]doubt.Said, bool) {
	if len(t.reports) == 0 || t.delayed || t.placed < sent {
		return nil, false
	}
	last := t.reports[len(t.reports)-1]
	if last.played < sent && now.Sub(last.at) > silent {
		return nil, false
	}
	said := make([]doubt.Said, len(t.words))
	// Playing may fall behind and never gets ahead, and a report may be late and never
	// early. So a word began at the earliest that any report from it on allows.
	began, n := last.start(), len(t.reports)
	for i, w := range slices.Backward(t.words) {
		for ; n > 0 && t.reports[n-1].played >= w.From; n-- {
			if start := t.reports[n-1].start(); start.Before(began) {
				began = start
			}
		}
		said[i] = doubt.Said{Text: w.Text, From: began.Add(lasting(w.From)), To: began.Add(lasting(w.To))}
	}
	return said, true
}

// start is when the playback would have begun, had it been played without a break.
func (r progress) start() time.Time { return r.at.Add(-lasting(r.played)) }

func lasting(samples int64) time.Duration {
	return time.Duration(samples) * time.Second / outputRate
}
