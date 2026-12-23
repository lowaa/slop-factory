package voiceapi

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lowaa/go-server-kit/web/rpc"

	pb "github.com/lowaa/slop-factory/slop-voice/api/gen/slopvoice/v1"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
	"github.com/lowaa/slop-factory/slop-voice/internal/session"
)

const (
	inputRate  = 16000
	outputRate = 24000
	// confirmEvery is how much microphone audio one InputProgress covers.
	confirmEvery = inputRate / 10
	// maxPending is how many transcripts, or playbacks, may be wanted at once.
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

	input        input
	transcribing atomic.Int32
	playbacks    *playbacks
}

// input is the microphone's side, used by the loop alone.
type input struct {
	utterance *session.Utterance
	// number counts utterances, and failed is one whose rest is ignored.
	number              int64
	failed              bool
	received, confirmed int64
}

func newConversation(a *API, w wire) *conversation {
	c := &conversation{
		voice: a.voice, prepare: a.prepare, limits: a.limits, wire: w,
		session: session.New(&session.Options{Logger: a.log, MaxAhead: a.limits.Ahead}),
		in:      make(chan *pb.ConverseRequest), out: make(chan *outgoing, maxPending),
		settled: make(chan struct{}, 1),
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
	started, expiring := false, false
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
			if err := c.take(m, &started); err != nil {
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
	cause := context.Cause(c.ctx)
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
	return c.input.utterance == nil && c.transcribing.Load() == 0 && c.playbacks.none()
}

func (c *conversation) settle() {
	select {
	case c.settled <- struct{}{}:
	default: // the loop has yet to look since the last one
	}
}

func (c *conversation) take(m *pb.ConverseRequest, started *bool) error {
	if start := m.GetStart(); start != nil || !*started {
		if *started || !understood(start) {
			return errBadMessage
		}
		*started = true
		c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Ready{Ready: &pb.Ready{
			HeartbeatSeconds:      int32(c.limits.Heartbeat.Seconds()),
			RenewAfterSeconds:     int32(c.limits.Renew.Seconds()),
			MaxUnconfirmedInputMs: int32(c.limits.Ahead.Seconds() * 1000),
		}}})
		return nil
	}
	switch k := m.GetKind().(type) {
	case *pb.ConverseRequest_InputAudio:
		return c.listen(k.InputAudio.GetPcm())
	case *pb.ConverseRequest_EndOfInput:
		c.endOfInput()
	case *pb.ConverseRequest_Speak:
		return c.playbacks.add(k.Speak)
	case *pb.ConverseRequest_StopPlayback:
		c.playbacks.stop(k.StopPlayback.GetPlaybackId())
	case *pb.ConverseRequest_PlaybackProgress:
		c.playbacks.progress(k.PlaybackProgress)
	case *pb.ConverseRequest_Heartbeat:
	default:
		return errBadMessage // a client newer than the server
	}
	return nil
}

func understood(s *pb.Start) bool {
	pcm := func(f *pb.AudioFormat, rate int32) bool {
		return f.GetEncoding() == pb.Encoding_ENCODING_PCM_S16LE && f.GetSampleRate() == rate
	}
	return pcm(s.GetInput(), inputRate) && pcm(s.GetOutput(), outputRate)
}

func (c *conversation) listen(pcm []byte) error {
	defer clear(pcm) // the utterance has its own copy
	if len(pcm) == 0 || len(pcm) > maxChunk || len(pcm)%content.BytesPerSample != 0 {
		return errBadMessage
	}
	in := &c.input
	if in.utterance == nil && !in.failed {
		in.number++
		set, err := c.voice.Set()
		if err == nil {
			in.utterance, err = c.session.Listen(set, "")
		}
		if err != nil {
			c.inputFailed(reasonOf(err))
		}
	}
	if in.utterance != nil {
		if err := in.utterance.Write(pcm); errors.Is(err, content.ErrFull) {
			c.inputFailed("too_long")
		} else if err != nil {
			return err
		}
	}
	in.received += int64(len(pcm) / content.BytesPerSample)
	if in.received-in.confirmed >= confirmEvery {
		c.confirm()
	}
	return nil
}

func (c *conversation) confirm() {
	c.input.confirmed = c.input.received
	c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputProgress{InputProgress: &pb.InputProgress{ReceivedSamples: c.input.received}}})
}

// inputFailed gives up on the current utterance. What is left of it is
// ignored until EndOfInput.
func (c *conversation) inputFailed(reason string) {
	if c.input.utterance != nil {
		c.input.utterance.Discard()
		c.input.utterance = nil
	}
	c.input.failed = true
	c.sendInputFailed(c.input.number, reason)
}

func (c *conversation) sendInputFailed(utterance int64, reason string) {
	c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_InputFailed{InputFailed: &pb.InputFailed{Utterance: utterance, Reason: reason}}})
}

func (c *conversation) endOfInput() {
	in := &c.input
	if in.received != in.confirmed {
		c.confirm()
	}
	in.failed = false
	u, number := in.utterance, in.number
	if u == nil {
		return // nothing was said, or it has failed already
	}
	in.utterance = nil
	if c.transcribing.Load() >= maxPending {
		u.Discard()
		c.sendInputFailed(number, "too_many")
		return
	}
	c.transcribing.Add(1)
	c.work.Go(func() {
		defer c.settle()
		defer c.transcribing.Add(-1)
		said, err := u.Transcribe(c.ctx)
		if err != nil {
			c.sendInputFailed(number, reasonOf(err))
			return
		}
		c.send(&pb.ConverseResponse{Kind: &pb.ConverseResponse_Transcript{Transcript: &pb.Transcript{
			// A provider's bad UTF-8 would fail the whole stream.
			Utterance: number, Text: strings.ToValidUTF8(said.Reveal(), "\uFFFD"), Final: true,
		}}})
	})
}

// reasonOf is err as a fixed code for the page.
func reasonOf(err error) string {
	switch {
	case errors.Is(err, service.ErrLoading):
		return "loading"
	case errors.Is(err, provider.ErrNoProfile):
		return "unconfigured"
	case errors.Is(err, session.ErrNoVoice):
		return "no_such_voice"
	case errors.Is(err, errSpeechUnavailable):
		return "speech_unavailable"
	}
	return string(provider.ReasonOf(err))
}
