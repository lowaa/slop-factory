package voiceapi

import (
	"sync"
	"time"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
)

// echo is how long after speech has been played the microphone may still hear
// it: from the room, and for what the device had yet to play.
const echo = 500 * time.Millisecond

// order is the least speech in a "stop" of nearly everyone's (accuracy/README.md).
const order = 90 * time.Millisecond

// bars are what talking over a reply takes. What is left of the reply's echo
// sounds like speech to a detector, however quiet it is, so loudness tells the
// two apart where likelihood can't. "Stop" has less speech in it than MinSpeech,
// and is heard by what it says.
var bars = map[pb.Sensitivity]*listening.Bar{
	pb.Sensitivity_SENSITIVITY_OFF:    {Closed: true},
	pb.Sensitivity_SENSITIVITY_LOW:    {Threshold: 0.8, MinSpeech: 300 * time.Millisecond, Level: -34, Order: order},
	pb.Sensitivity_SENSITIVITY_NORMAL: {Threshold: 0.7, MinSpeech: 200 * time.Millisecond, Level: -39, Order: order},
	pb.Sensitivity_SENSITIVITY_HIGH:   {Threshold: 0.6, MinSpeech: 150 * time.Millisecond, Level: -48, Order: order},
}

// Bar is what talking over a reply takes at a sensitivity, or nil if there is
// no such one.
func Bar(s pb.Sensitivity) *listening.Bar {
	if s == pb.Sensitivity_SENSITIVITY_UNSPECIFIED {
		s = pb.Sensitivity_SENSITIVITY_NORMAL
	}
	return bars[s]
}

// interruptions is how readily someone is heard over speech, and how soon it
// falls silent for them.
type interruptions struct {
	mu        sync.Mutex
	bar       *listening.Bar
	utterance int64
	at        time.Time
}

func newInterruptions() *interruptions {
	return &interruptions{bar: Bar(pb.Sensitivity_SENSITIVITY_NORMAL)}
}

// set reports whether s is one there is.
func (i *interruptions) set(s pb.Sensitivity) bool {
	bar := Bar(s)
	if bar == nil {
		return false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.bar = bar
	return true
}

func (i *interruptions) current() *listening.Bar {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.bar
}

// started notes when an utterance was noticed.
func (i *interruptions) started(utterance int64) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.utterance, i.at = utterance, time.Now()
}

// silent is how long the client took to fall silent for m's utterance. It has
// one trip over the network too many in it, that of m itself.
func (i *interruptions) silent(m *pb.Interruption) (took time.Duration, ok bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if m.GetUtterance() != i.utterance || i.at.IsZero() {
		return 0, false
	}
	return time.Since(i.at) + time.Duration(max(0, m.GetSilentInMs()))*time.Millisecond, true
}
