package transcribecpp

import (
	"bufio"
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/placed"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

var errFailed = errors.New("transcribecpp: the engine couldn't do it")

// maxThreads is enough for speech. More take turns with whatever else runs.
const maxThreads = 8

// patience is how long a host may take to stop work that was cancelled. It looks many
// times a second, so one that takes this long hangs.
const patience = 10 * time.Second

// starter starts hosts of one model on one card, or on the CPU.
type starter struct {
	placed.Options
	model, card string
	patience    time.Duration
}

// host is one run of the engine.
type host struct {
	*child.Process
	*placed.Loading
	from *bufio.Reader
	// turn is held to talk to it. It isn't a mutex, as whoever waits for it may be
	// cancelled.
	turn chan struct{}
	// sure is how to read what the model says of a token, once it is loaded.
	sure *sureness
	// lead is how much it gets of what came before a short sound.
	lead     lead
	patience time.Duration
	close    sync.Once
}

// Done implements child.Instance.
func (h *host) Done() <-chan struct{} { return h.Process.Done() }

func (o *starter) start() (*host, error) {
	args := []string{o.model, strconv.Itoa(max(1, min(maxThreads, runtime.NumCPU()/2)))}
	if o.card != "" {
		args = append(args, o.card)
	}
	p, err := child.Start(&child.Options{Path: filepath.Join(o.Dir, Program), Args: args, Env: o.Env, Pipes: true})
	if err != nil {
		return nil, err
	}
	h := &host{Process: p, Loading: placed.NewLoading(), from: bufio.NewReader(p.Out), turn: make(chan struct{}, 1), patience: o.patience}
	go h.Run(&placed.Place{Pid: p.Pid, Card: o.card, Proc: o.Proc}, h.load, h.Stop)
	return h, nil
}

// load waits until the model is loaded. Stop ends it.
func (h *host) load() error {
	m, err := receive(h.from)
	if err != nil {
		return errFailed
	}
	status := m.status()
	arch, variant := m.text(), m.text()
	h.sure, h.lead = surenessOf(arch, variant), leadOf(arch, variant)
	switch {
	case status == statusNoCard:
		return placed.ErrNoCard
	case status != statusDone || m.broken:
		return errFailed
	}
	return nil
}

// Stop implements child.Instance.
func (h *host) Stop() {
	select {
	case <-h.Loading.Done():
		h.Process.Stop()
	default:
		h.Kill() // it doesn't listen while it loads
	}
	h.close.Do(func() {
		<-h.Loading.Done()
		h.turn <- struct{}{} // a call that was cancelled may still be reading
		_ = h.Out.Close()
		<-h.turn
	})
}

// transcribe returns once ctx is over, though the host may take a moment more to stop.
func (h *host) transcribe(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	select {
	case h.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	type result struct {
		said *provider.Transcription
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-h.turn }()
		said, err := h.exchange(ctx, r)
		done <- result{said, err}
	}()
	select {
	case d := <-done:
		return d.said, d.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// exchange is for whoever has the turn. After a failure of its own the host may be out
// of step, or crashing, and is seen off here so that the next call doesn't meet it.
func (h *host) exchange(ctx context.Context, r *provider.Recording) (*provider.Transcription, error) {
	if r.Audio.Encoding().SampleRate != sampleRate {
		return nil, errRate
	}
	if _, err := r.Audio.Reader().Read(nil); errors.Is(err, content.ErrDiscarded) {
		return nil, err // it has no length either
	}
	if r.Audio.Len() == 0 {
		return (&answer{}).transcription(h.sure), nil // the engine refuses to look at nothing
	}
	asked := ask(h.In, r, h.lead)
	if asked != nil && !errors.Is(asked, content.ErrDiscarded) {
		h.Kill()
		return nil, errFailed
	}
	// Whatever is sent to cancel is sent before the turn is over: it would end the next
	// call otherwise.
	answered, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		select {
		case <-ctx.Done():
			_, _ = h.In.Write([]byte{opCancel}) // if it is gone, there is nothing to cancel
			select {
			case <-answered:
			case <-time.After(h.patience):
				h.Kill() // or nobody would have a turn again
			}
		case <-answered:
		}
	}()
	m, err := receive(h.from)
	close(answered)
	<-over
	if err != nil {
		h.Kill()
		return nil, errFailed
	}
	defer clear(m.rest)
	if asked != nil {
		return nil, asked
	}
	if m.status() != statusDone {
		return nil, errFailed
	}
	a, err := m.answer()
	if err != nil {
		h.Kill()
		return nil, err
	}
	return a.transcription(h.sure), nil
}
