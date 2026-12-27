package voiceapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/web/rpc"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/doubt"
	"github.com/lowaa/slop-factory/slop-voice/internal/listening"
	"github.com/lowaa/slop-factory/slop-voice/internal/metrics"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
	"github.com/lowaa/slop-factory/slop-voice/internal/summary"
)

const (
	inputRate  = 16000
	outputRate = 24000
	// confirmEvery is how much microphone audio one InputProgress covers.
	confirmEvery = inputRate / 10
	// maxPending is how many playbacks may be wanted at once.
	maxPending = 16
)

// wire is the stream's two directions. A blocked call of either returns only
// once the handler has, as the kit's cancellation doesn't reach them.
type wire interface {
	Receive() (*pb.ConverseRequest, error)
	Send(res *pb.ConverseResponse) error
}

// outgoing is a message to send, and the playback it is audio of.
type outgoing struct {
	res *pb.ConverseResponse
	of  *playback
}

// conversation is one open stream. Its loop alone handles what arrives;
// transcribing and speaking go on beside it.
type conversation struct {
	api     *API
	metrics *metrics.Metrics
	voice   Voice
	prepare Preparer
	limits  *Limits
	wire    wire
	session *session.Session

	ctx  context.Context
	end  context.CancelCauseFunc
	in   chan *pb.ConverseRequest
	out  chan *outgoing
	work sync.WaitGroup
	// settled is told when a transcript or a playback is done with.
	settled chan struct{}

	log       *slog.Logger
	listener  *listening.Listener // from Start on
	playbacks *playbacks
	silences  doubt.Orders // the listener's alone

	interruptions *interruptions
	goodbye       bool // the client closed the stream; ended sets it
}

func newConversation(a *API, w wire) *conversation {
	c := &conversation{
		api: a, metrics: a.metrics, voice: a.voice, prepare: a.prepare, limits: a.limits, wire: w, log: a.log,
		session: session.New(&session.Options{Logger: a.log, MaxAhead: a.limits.Ahead}),
		in:      make(chan *pb.ConverseRequest), out: make(chan *outgoing, maxPending),
		settled: make(chan struct{}, 1), interruptions: newInterruptions(),
	}
	c.playbacks = newPlaybacks(c)
	return c
}

// run serves the stream to its end. Its errors are the kit's or this
// package's: a client's reason for closing is its own words, and the kit
// would log them.
func (c *conversation) run(ctx context.Context) error {
	c.ctx, c.end = context.WithCancelCause(ctx)
	defer func() {
		c.end(context.Canceled)
		c.session.Close()
		c.work.Wait()
	}()
	go c.receive()
	written := make(chan struct{})
	go func() { defer close(written); c.write() }()
	c.work.Go(c.playbacks.run)
	err := c.loop(ctx)
	// Whatever is being sent goes out whole before the stream's end does,
	// unless the client has stopped reading.
	c.end(context.Canceled)
	select {
	case <-written:
	case <-time.After(time.Second):
	}
	return err
}

func (c *conversation) receive() {
	for {
		m, err := c.wire.Receive()
		if errors.Is(err, io.EOF) {
			close(c.in)
			return
		}
		if err != nil {
			c.end(err)
			return
		}
		select {
		case c.in <- m:
		case <-c.ctx.Done():
			clear(m.GetInputAudio().GetPcm())
			return
		}
	}
}

func (c *conversation) write() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case o := <-c.out:
			// Audio of a playback that has ended meanwhile isn't wanted.
			if o.of == nil || !o.of.over.Load() {
				late := time.AfterFunc(c.limits.Write, func() { c.end(errTooSlow) })
				err := c.wire.Send(o.res)
				late.Stop()
				if err != nil {
					c.end(err)
				}
			}
			clear(o.res.GetSpeechAudio().GetPcm())
		}
	}
}

// send queues res. It is dropped if the stream ends first.
func (c *conversation) send(res *pb.ConverseResponse) { c.sendOf(nil, res) }

func (c *conversation) sendOf(p *playback, res *pb.ConverseResponse) {
	select {
	case c.out <- &outgoing{res: res, of: p}:
	case <-c.ctx.Done():
		clear(res.GetSpeechAudio().GetPcm())
	}
}

func (c *conversation) loop(ctx context.Context) error {
	silence := time.NewTimer(c.limits.Silence)
	defer silence.Stop()
	beat := time.NewTicker(c.limits.Heartbeat)
	defer beat.Stop()
	limit := time.NewTimer(c.limits.Stream)
	defer limit.Stop()
	expiring := false
	for {
		if expiring && c.idle() {
			return errStreamLimit
		}
		select {
		case <-c.ctx.Done():
			return c.ended(ctx)
		case m, more := <-c.in:
			if !more {
				return nil // the client has moved to another stream, or is done
			}
			silence.Reset(c.limits.Silence)
			if err := c.take(m); err != nil {
				return err
			}
		case <-silence.C:
			return errSilent
		case <-beat.C:
			c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Heartbeat{Heartbeat: &pb.Heartbeat{}}})
		case <-limit.C:
			if expiring {
				return errStreamLimit
			}
			expiring = true
			limit.Reset(c.limits.Grace)
		case <-c.settled:
		}
	}
}

// ended is why the stream was cut short, in words fit for the log.
func (c *conversation) ended(ctx context.Context) error {
	cause := reallyWhy(ctx, context.Cause(c.ctx))
	c.goodbye = saidGoodbye(cause)
	for _, known := range []error{
		errTooSlow, rpc.ErrStopping, rpc.ErrUnauthenticated, rpc.ErrTooLarge, rpc.ErrUnreadable,
	} {
		if errors.Is(cause, known) {
			return known
		}
	}
	if ctx.Err() != nil || errors.Is(cause, rpc.ErrCanceled) {
		return rpc.ErrCanceled // the client went away
	}
	return rpc.ErrInternal
}

// idle reports whether ending the stream would cut nobody off.
func (c *conversation) idle() bool {
	return (c.listener == nil || c.listener.Idle()) && c.playbacks.none()
}

func (c *conversation) settle() {
	wake(c.settled)
}

func (c *conversation) take(m *pb.ConverseRequest) error {
	if start := m.GetStart(); start != nil || c.listener == nil {
		return c.start(start)
	}
	switch k := m.GetKind().(type) {
	case *pb.ConverseRequest_InputAudio:
		return c.hear(k.InputAudio.GetPcm())
	case *pb.ConverseRequest_EndOfInput:
		return tooFast(c.listener.End())
	case *pb.ConverseRequest_DiscardInput:
		return tooFast(c.listener.Discard())
	case *pb.ConverseRequest_Speak:
		return c.playbacks.add(k.Speak)
	case *pb.ConverseRequest_StopPlayback:
		c.stopPlayback(k.StopPlayback)
	case *pb.ConverseRequest_SetSensitivity:
		if !c.interruptions.set(k.SetSensitivity.GetSensitivity()) {
			return errBadMessage
		}
	case *pb.ConverseRequest_SetListening:
		return c.setListening(k.SetListening)
	case *pb.ConverseRequest_PlaybackProgress:
		c.playbacks.progress(k.PlaybackProgress)
	case *pb.ConverseRequest_PlaybackAudible:
		c.playbacks.audibleAfter(k.PlaybackAudible)
	case *pb.ConverseRequest_TurnReport:
		c.turnOver(k.TurnReport)
	case *pb.ConverseRequest_Heartbeat:
	default:
		return errBadMessage // a client newer than the server
	}
	return nil
}

func (c *conversation) start(m *pb.Start) error {
	if c.listener != nil || !understood(m) {
		return errBadMessage
	}
	mode := modes[m.GetMode()]
	c.metrics.StreamOpened(openings[m.GetReason()], inputs[mode])
	c.listen(mode)
	if mode != listening.Dictation { // which nothing is said back to
		c.warm()
	}
	c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Ready{Ready: &pb.Ready{
		HeartbeatSeconds:      int32(c.limits.Heartbeat.Seconds()),
		RenewAfterSeconds:     int32(c.limits.Renew.Seconds()),
		MaxUnconfirmedInputMs: int32(c.limits.Ahead.Seconds() * 1000),
		TakesTimings:          true,
	}}})
	return nil
}

// warm has what may have been unloaded since it was last used loaded again,
// while the user is still talking.
func (c *conversation) warm() {
	set, err := c.voice.Acquire()
	if err != nil {
		return
	}
	c.work.Go(func() {
		defer set.Release()
		set.Warm(c.ctx)
	})
}

func (c *conversation) setListening(m *pb.SetListening) error {
	names := texts(m.GetNames())
	if !summary.Names(names) {
		return errBadMessage
	}
	return tooFast(c.listener.Choose(&session.Choice{Profile: m.GetProfile(), Consents: m.GetConsents(), Names: names}))
}

func understood(s *pb.Start) bool {
	pcm := func(f *pb.AudioFormat, rate int32) bool {
		return f.GetEncoding() == pb.Encoding_ENCODING_PCM_S16LE && f.GetSampleRate() == rate
	}
	return modes[s.GetMode()] != 0 && pcm(s.GetInput(), inputRate) && pcm(s.GetOutput(), outputRate)
}

func (c *conversation) stopPlayback(m *pb.StopPlayback) {
	reason := pb.PlaybackEndReason_PLAYBACK_END_REASON_STOPPED
	if m.GetInterruption() != nil {
		reason = pb.PlaybackEndReason_PLAYBACK_END_REASON_INTERRUPTED
		if c.playbacks.get(m.GetPlaybackId()) != nil {
			c.metrics.Interrupted()
		}
		if took, ok := c.interruptions.silent(m.GetInterruption()); ok {
			c.log.Info("a reply was talked over", "silent_after", took.Round(time.Millisecond))
		}
	}
	c.playbacks.stop(m.GetPlaybackId(), reason)
}

// bar is what it takes to be heard now, or nil when nothing is playing.
func (c *conversation) bar() *listening.Bar {
	if !c.playbacks.audible() {
		return nil
	}
	return c.interruptions.current()
}

// orders tells the user's order to be silent from a word of what is read aloud
// now, however long it takes to write down.
func (c *conversation) orders(o *listening.Overheard) func(*provider.Transcription) *listening.Verdict {
	aloud, delay := c.playbacks.aloud(), c.playbacks.delayed()
	return func(said *provider.Transcription) *listening.Verdict {
		j := c.silences.Judge(said, aloud, &doubt.Over{Level: o.Level, From: o.From, Clean: o.Clean, Still: o.Still, Lone: o.Lone, Quiet: o.Quiet}, o.At)
		v := &listening.Verdict{Not: j.Not, Sure: j.Sure, Maybe: j.Loud && j.Not != ""}
		if j.Echoes > 0 || j.Lacks != "" {
			v.Log = append(v.Log, "echoes", j.Echoes, "before", j.Before, "near", j.Near, "timed", j.Timed)
		}
		if j.Lacks != "" {
			v.Log = append(v.Log, "lacks", j.Lacks)
		}
		if j.Not == "" || j.Lacks != "" {
			v.Log = append(v.Log, "delay", delay, "own", own(j))
		}
		if j.Not == "" {
			rule := "usual"
			if j.ByTiming {
				rule = "timing"
			}
			v.Log = append(v.Log, "rule", rule)
		}
		return v
	}
}

// own is, for the log, how long after the reply's own such word an order was said.
func own(j *doubt.Judgement) any {
	switch {
	case !j.Timed:
		return untold
	case j.Own == nil:
		return "none"
	}
	return j.Own.Round(10 * time.Millisecond)
}

func (c *conversation) listen(mode listening.Mode) {
	c.listener = listening.New(&listening.Options{
		Source: c.voice, Session: c.session, Logger: c.log, Mode: mode, Format: content.Format{SampleRate: inputRate},
		// A client keeps to Ahead, give or take the message it is sending.
		Backlog: 2 * c.limits.Ahead,
		Events:  &heard{c: c, dictation: mode == listening.Dictation, input: inputs[mode], ended: map[int64]time.Time{}},
		Bar:     c.bar,
		Orders:  c.orders,
	})
	c.work.Go(func() { c.listener.Run(c.ctx) })
}

func (c *conversation) hear(pcm []byte) error {
	defer clear(pcm) // the listener has its own copy
	if len(pcm) == 0 || len(pcm) > maxChunk || len(pcm)%content.BytesPerSample != 0 {
		return errBadMessage
	}
	return tooFast(c.listener.Hear(pcm))
}

// tooFast ends a stream whose client was told how much may wait, and sends more.
func tooFast(err error) error {
	if err != nil {
		return errBadMessage
	}
	return nil
}

// reasons are this package's and those below it, for what isn't a provider's
// failure.
var reasons = []struct {
	err  error
	code string
}{
	{service.ErrLoading, "loading"},
	{provider.ErrNoProfile, "unconfigured"},
	{provider.ErrNotOffered, "no_such_profile"},
	{content.ErrFull, "too_long"},
	{listening.ErrTooMany, "too_many"},
	{provider.ErrConsent, "consent_needed"},
	{session.ErrNoVoice, "no_such_voice"},
	{session.ErrRate, "no_such_option"},
	{session.ErrPronunciations, "no_such_option"},
	{summary.ErrOptions, "no_such_option"},
}

// reasonOf is err as a fixed code for the page.
func reasonOf(err error) string {
	for _, r := range reasons {
		if errors.Is(err, r.err) {
			return r.code
		}
	}
	return string(provider.ReasonOf(err))
}
