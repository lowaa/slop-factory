package content

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

var (
	// ErrDiscarded is the answer once audio has been let go.
	ErrDiscarded = errors.New("content: the audio was discarded")
	// ErrSealed means the utterance is over, so it takes no more audio.
	ErrSealed = errors.New("content: the utterance is over")
	// ErrFull means an utterance is longer than its buffer allows.
	ErrFull = errors.New("content: the audio is longer than its limit")
	// ErrFormat means the audio isn't whole 16-bit samples.
	ErrFormat = errors.New("content: the audio isn't whole 16-bit samples")
)

// BytesPerSample is 16-bit mono PCM's, the only encoding used inside.
const BytesPerSample = 2

// Format is signed 16-bit little-endian mono PCM at SampleRate.
type Format struct{ SampleRate int }

// BytesPerSecond is how much one second of audio takes.
func (f Format) BytesPerSecond() int { return f.SampleRate * BytesPerSample }

// Buffer holds one utterance in memory, up to a limit. Discard clears it.
type Buffer struct {
	format Format
	max    int

	mu        sync.Mutex
	data      []byte
	sealed    bool
	discarded bool
}

// NewBuffer is an empty buffer that takes up to limit bytes.
func NewBuffer(f Format, limit int) *Buffer { return &Buffer{format: f, max: limit} }

// Encoding is the audio's format.
func (b *Buffer) Encoding() Format { return b.format }

// Format implements fmt.Formatter: printing a buffer never shows its audio.
func (b *Buffer) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// Append copies pcm in, all of it or, on an error, none.
func (b *Buffer) Append(pcm []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.discarded:
		return ErrDiscarded
	case b.sealed:
		return ErrSealed
	case len(pcm)%BytesPerSample != 0:
		return ErrFormat
	case len(pcm) > b.max-len(b.data):
		return ErrFull
	}
	if need := len(b.data) + len(pcm); need > cap(b.data) {
		// Grown by hand: append would leave the old copy behind uncleared.
		grown := make([]byte, len(b.data), min(max(2*cap(b.data), need), b.max))
		copy(grown, b.data)
		clear(b.data)
		b.data = grown
	}
	b.data = append(b.data, pcm...)
	return nil
}

// Seal ends the utterance: Append then fails, so its length is settled.
func (b *Buffer) Seal() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sealed = true
}

// Len is how many bytes are held.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.data)
}

// Discard clears the audio and lets it go. Reads and writes then fail.
func (b *Buffer) Discard() {
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.data)
	b.data, b.discarded = nil, true
}

// Reader reads the audio from the start, without another copy of the whole.
func (b *Buffer) Reader() io.Reader { return b.ReaderFrom(0) }

// ReaderFrom is Reader, but starts so many bytes in.
func (b *Buffer) ReaderFrom(at int) io.Reader { return &bufferReader{b: b, at: at} }

type bufferReader struct {
	b  *Buffer
	at int
}

func (r *bufferReader) Read(p []byte) (int, error) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.b.discarded {
		return 0, ErrDiscarded
	}
	if r.at >= len(r.b.data) {
		return 0, io.EOF
	}
	n := copy(p, r.b.data[r.at:])
	r.at += n
	return n, nil
}

// Pipe carries synthesised audio to whoever plays it, holding only a
// bounded amount: a writer waits for the reader to catch up.
type Pipe struct {
	mu      sync.Mutex
	ring    []byte
	start   int
	size    int
	end     error         // what a reader gets once the ring is empty
	dropped bool          // discarded: what was left is gone
	changed chan struct{} // closed and replaced at each change
}

// NewPipe holds up to limit bytes.
func NewPipe(limit int) *Pipe {
	return &Pipe{ring: make([]byte, limit), changed: make(chan struct{})}
}

// Format implements fmt.Formatter: printing a pipe never shows its audio.
func (p *Pipe) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

func (p *Pipe) wake() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// Write copies pcm in, waiting for room until ctx ends or the audio is
// discarded.
func (p *Pipe) Write(ctx context.Context, pcm []byte) error {
	for len(pcm) > 0 {
		n, wait, err := p.put(pcm)
		if err != nil {
			return err
		}
		pcm = pcm[n:]
		if n > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
	return nil
}

func (p *Pipe) put(pcm []byte) (int, <-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropped || p.end != nil {
		return 0, nil, ErrDiscarded
	}
	n := 0
	for n < len(pcm) && p.size < len(p.ring) {
		at := (p.start + p.size) % len(p.ring)
		free := min(len(p.ring)-at, len(p.ring)-p.size)
		c := copy(p.ring[at:at+free], pcm[n:])
		n += c
		p.size += c
	}
	if n > 0 {
		p.wake()
	}
	return n, p.changed, nil
}

// Read takes the next audio, waiting for some. It ends with io.EOF after
// a whole reply, or with what cut it short.
func (p *Pipe) Read(ctx context.Context, out []byte) (int, error) {
	if len(out) == 0 {
		return 0, nil
	}
	for {
		n, wait, err := p.take(out)
		if n > 0 || err != nil {
			return n, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-wait:
		}
	}
}

func (p *Pipe) take(out []byte) (int, <-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropped {
		return 0, nil, p.end
	}
	if p.size == 0 {
		return 0, p.changed, p.end
	}
	n := 0
	for n < len(out) && p.size > 0 {
		run := p.ring[p.start:min(p.start+p.size, len(p.ring))]
		c := copy(out[n:], run)
		clear(run[:c]) // played: nothing needs it again
		n += c
		p.start = (p.start + c) % len(p.ring)
		p.size -= c
	}
	p.wake()
	return n, nil, nil
}

// Finish says the reply is whole: a reader gets the rest, then io.EOF.
func (p *Pipe) Finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.end == nil {
		p.end = io.EOF
		p.wake()
	}
}

// Discard clears what hasn't been read and ends the reply with err, or
// ErrDiscarded for nil. The first ending counts, but audio still waiting
// after Finish is cleared all the same.
func (p *Pipe) Discard(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropped {
		return
	}
	if err == nil {
		err = ErrDiscarded
	}
	// A reply read to its end stays ended by io.EOF.
	if p.end == nil || p.size > 0 {
		p.end = err
	}
	clear(p.ring)
	p.ring, p.start, p.size, p.dropped = nil, 0, 0, true
	p.wake()
}
