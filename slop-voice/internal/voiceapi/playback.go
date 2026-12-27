package voiceapi

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/speakable"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

const (
	maxPlaybackID     = 64
	maxPronunciations = 50
	// speechChunk is a tenth of a second.
	speechChunk = outputRate / 10 * content.BytesPerSample
)

// playback is one thing being said, or waiting to be.
type playback struct {
	id     string
	asked  *pb.Speak
	source *summary.Source
	ctx    context.Context
	cancel context.CancelFunc
	// over is set before its PlaybackEnded is queued, except for FINISHED:
	// audio still queued then is dropped, not sent.
	over atomic.Bool

	at time.Time // when it was asked for

	// The rest is guarded by playbacks.mu.
	began        time.Time // when the synthesiser got its text
	sounded      time.Time // when the first of it was sent
	told         bool      // the client has said when it was heard
	sent, played int64
	complete     bool // all of it has been sent
	says         content.Text
	timing       timing
}

// playbacks says what is asked for, one at a time and in order.
type playbacks struct {
	c *conversation

	mu    sync.Mutex
	live  map[string]*playback // until heard to the end
	queue []*playback          // those of live yet to be said
	heard time.Time            // when the client last told of speech it had played or stopped
	was   doubt.Reply          // the last to end
	delay *int32               // of the client's device in ms, when it last told, or nil if it can't tell
	added chan struct{}
	// moved is told when there is less speech unheard.
	moved chan struct{}
}

func newPlaybacks(c *conversation) *playbacks {
	return &playbacks{c: c, added: make(chan struct{}, 1), moved: make(chan struct{}, 1), live: map[string]*playback{}}
}

func (ps *playbacks) none() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return len(ps.live) == 0
}

// audible reports whether the microphone may be hearing speech that was sent.
func (ps *playbacks) audible() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for _, p := range ps.live {
		if p.sent > p.played {
			return true
		}
	}
	return !ps.heard.IsZero() && time.Since(ps.heard) < echo
}

// untold is in the log for what nobody can tell.
const untold = "unknown"

// justSaid is how long after a reply a word of it may still be heard to end.
const justSaid = 3 * time.Second

// aloud is what the microphone may be hearing of speech that was sent, a moment
// ago included.
func (ps *playbacks) aloud() []doubt.Reply {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var all []doubt.Reply
	if time.Since(ps.was.Ended) < justSaid {
		all = append(all, ps.was)
	}
	for _, p := range ps.live {
		if p.sent > 0 {
			all = append(all, p.reply())
		}
	}
	return all
}

// delayed is how far behind the client last said its device is, for the log.
func (ps *playbacks) delayed() any {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.delay == nil {
		return untold
	}
	return time.Duration(*ps.delay) * time.Millisecond
}

func (p *playback) reply() doubt.Reply {
	r := doubt.Reply{Text: p.says, Began: p.sounded, Rate: p.asked.GetRate()}
	r.Words, r.Timed = p.timing.said(p.sent, time.Now())
	return r
}

func (ps *playbacks) get(id string) *playback {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.live[id]
}

func (ps *playbacks) add(s *pb.Speak) error {
	id := s.GetPlaybackId()
	source := sourceOf(s)
	if id == "" || len(id) > maxPlaybackID || source == nil {
		return errBadMessage
	}
	p := &playback{id: id, asked: s, source: source, at: time.Now()}
	p.ctx, p.cancel = context.WithCancel(ps.c.ctx)
	ps.mu.Lock()
	taken, full := ps.live[id] != nil, len(ps.live) >= maxPending
	if !taken && !full {
		ps.live[id] = p
		ps.queue = append(ps.queue, p)
	}
	ps.mu.Unlock()
	switch {
	case taken:
		p.cancel()
		return errBadMessage
	case full:
		p.cancel()
		ps.c.metrics.Failed(metrics.Speaking, "too_many")
		ps.sendEnded(p, pb.PlaybackEndReason_PLAYBACK_END_REASON_FAILED, "too_many")
		return nil
	}
	wake(ps.added)
	return nil
}

// wake leaves a word for whoever waits on c, unless there is one already.
func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// next takes the first playback waiting to be said, or nil.
func (ps *playbacks) next() *playback {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if len(ps.queue) == 0 {
		return nil
	}
	p := ps.queue[0]
	ps.queue = slices.Delete(ps.queue, 0, 1)
	return p
}

// remove lets go of p, and reports whether it was still live.
func (ps *playbacks) remove(p *playback) bool {
	ps.mu.Lock()
	was := ps.live[p.id] == p
	if was {
		if p.sent > 0 {
			ps.was = p.reply()
			ps.was.Ended = time.Now()
		}
		delete(ps.live, p.id)
		ps.queue = slices.DeleteFunc(ps.queue, func(q *playback) bool { return q == p })
	}
	ps.mu.Unlock()
	p.cancel()
	if was {
		wake(ps.moved)
		ps.c.settle()
	}
	return was
}

func (ps *playbacks) stop(id string, reason pb.PlaybackEndReason) {
	p := ps.get(id)
	if p == nil {
		return // it ended as the client asked
	}
	ps.mu.Lock()
	complete := p.complete
	if p.sent > 0 {
		ps.heard = time.Now()
	}
	ps.mu.Unlock()
	p.over.Store(true)
	if ps.remove(p) && !complete {
		ps.sendEnded(p, reason, "")
	}
}

func (ps *playbacks) progress(m *pb.PlaybackProgress) {
	p := ps.get(m.GetPlaybackId())
	if p == nil {
		return
	}
	ps.mu.Lock()
	if n := m.GetPlayedSamples(); n > p.played && n <= p.sent {
		p.played = n
		ps.heard = time.Now()
		ps.delay = m.OutputDelayMs
		p.timing.report(n, ps.heard, ps.delay)
	}
	heard := p.complete && p.played == p.sent
	ps.mu.Unlock()
	wake(ps.moved)
	if heard {
		ps.remove(p)
	}
}

func (ps *playbacks) sendEnded(p *playback, reason pb.PlaybackEndReason, failure string) {
	ps.c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_PlaybackEnded{PlaybackEnded: &pb.PlaybackEnded{
		PlaybackId: p.id, Reason: reason, Failure: failure,
	}}})
}

// run speaks until the stream ends.
func (ps *playbacks) run() {
	for {
		if p := ps.next(); p != nil {
			ps.finish(p, ps.say(p))
			continue
		}
		select {
		case <-ps.c.ctx.Done():
			return
		case <-ps.added:
		}
	}
}

// finish reports how p went, unless a stop already has.
func (ps *playbacks) finish(p *playback, err error) {
	if err != nil {
		p.over.Store(true)
		if ps.remove(p) {
			ps.c.failed(metrics.Speaking, err)
			ps.sendEnded(p, pb.PlaybackEndReason_PLAYBACK_END_REASON_FAILED, reasonOf(err))
		}
		return
	}
	ps.mu.Lock()
	p.complete = true
	heard := p.played == p.sent
	ps.mu.Unlock()
	if !p.over.Load() {
		ps.sendEnded(p, pb.PlaybackEndReason_PLAYBACK_END_REASON_FINISHED, "")
	}
	if heard {
		ps.remove(p)
	}
}

func (ps *playbacks) say(p *playback) error {
	// One set for both, so that a reload can't come between them.
	set, err := ps.c.voice.Acquire()
	if err != nil {
		return err
	}
	defer set.Release()
	if len(p.asked.GetPronunciations()) > maxPronunciations {
		return summary.ErrOptions
	}
	started := time.Now()
	speech, err := ps.prepare(p, set)
	if err != nil {
		return err
	}
	ps.prepared(p, speech, time.Since(started))
	ps.c.sendOf(p, &pb.ConverseResponse{Kind: &pb.ConverseResponse_SpeechPrepared{SpeechPrepared: &pb.SpeechPrepared{
		PlaybackId: p.id, SpeechClass: classes[speech.Class], Fallback: string(speech.Fallback),
	}}})
	if speech.Class == speakable.None {
		return nil
	}
	ps.mu.Lock()
	p.says = speech.Text
	ps.mu.Unlock()
	began := ps.synthesising(p)
	reply, err := ps.c.session.Speak(set, &session.Choice{Profile: p.asked.GetProfile(), Consents: p.asked.GetConsents()}, &provider.Speech{
		Text: speech.Text, Voice: p.asked.GetVoice(), Rate: p.asked.GetRate(), Pronunciations: p.asked.GetPronunciations(),
		Place: func(until int64, words []provider.WordAt) {
			ps.mu.Lock()
			defer ps.mu.Unlock()
			p.timing.place(until, words)
		},
	})
	if err != nil {
		return err
	}
	defer reply.Discard()
	if reply.Encoding().SampleRate != outputRate {
		return errors.New("voiceapi: the synthesiser's sample rate isn't the stream's")
	}
	pcm := make([]byte, speechChunk)
	defer clear(pcm)
	for {
		n, err := reply.Read(p.ctx, pcm)
		if n > 0 {
			if !began.IsZero() {
				ps.c.metrics.FirstAudio(time.Since(began))
				began = time.Time{}
			}
			if err := ps.room(p, int64(n/content.BytesPerSample)); err != nil {
				return err
			}
			ps.c.sendOf(p, &pb.ConverseResponse{Kind: &pb.ConverseResponse_SpeechAudio{SpeechAudio: &pb.SpeechAudio{
				PlaybackId: p.id, Pcm: slices.Clone(pcm[:n]),
			}}})
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// prepared counts how a reply was put into words. Going without a summariser
// is a choice, not a failure.
func (ps *playbacks) prepared(p *playback, speech *summary.Speech, took time.Duration) {
	if speech.Refused != "" {
		ps.c.log.Warn("a summary was refused", "rule", speech.Refused)
	}
	switch {
	case speech.Fallback == provider.ReasonUnconfigured:
	case speech.Fallback != "":
		ps.c.metrics.Failed(string(config.Summary), speech.Fallback)
	case p.source.Kind == summary.Reply:
		ps.c.metrics.Summarised(took)
	}
}

// prepare contains a panic, whose value could quote the reply.
func (ps *playbacks) prepare(p *playback, set *provider.Set) (speech *summary.Speech, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("voiceapi: preparing the speech panicked")
		}
	}()
	return ps.c.prepare.Prepare(p.ctx, set, p.source)
}

// room waits until the listener is close enough behind to be sent n more
// samples of p, and counts them as sent. What is unheard of the playbacks
// before p counts too, or a queue of them would run far ahead.
func (ps *playbacks) room(p *playback, n int64) error {
	ahead := int64(ps.c.limits.Ahead.Seconds() * outputRate)
	for {
		ps.mu.Lock()
		var unheard int64
		for _, q := range ps.live {
			unheard += q.sent - q.played
		}
		if unheard == 0 || unheard+n <= ahead {
			if p.sent == 0 {
				p.sounded = time.Now()
			}
			p.sent += n
			ps.mu.Unlock()
			return nil
		}
		ps.mu.Unlock()
		select {
		case <-ps.moved:
		case <-p.ctx.Done():
			return p.ctx.Err()
		}
	}
}
