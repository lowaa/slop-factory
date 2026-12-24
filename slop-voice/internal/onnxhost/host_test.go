package onnxhost_test

import (
	"context"
	"encoding/gob"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// echo answers with its own inputs, unless told to wait or fail.
type echo struct {
	running, resume chan struct{}
	closed          chan struct{}
	seen            []*onnxhost.Tensor
}

func (e *echo) Load(m *onnxhost.Model) (onnxhost.Session, error) {
	if m.Path != "good" {
		return nil, errors.New("no such model")
	}
	return e, nil
}

func (e *echo) Run(ctx context.Context, in []*onnxhost.Tensor) ([]*onnxhost.Tensor, error) {
	e.running <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.resume:
	}
	e.seen = in
	return []*onnxhost.Tensor{{Shape: in[0].Shape, Float32: append([]float32(nil), in[0].Float32...)}}, nil
}

func (e *echo) Close() error { close(e.closed); return errors.New("closing failed") }

type parent struct {
	*echo
	t     *testing.T
	out   *gob.Encoder
	in    *gob.Decoder
	pipe  io.Closer
	ended chan error
}

func serve(t *testing.T) *parent {
	t.Helper()
	theirs, ours := io.Pipe()
	answers, write := io.Pipe()
	p := &parent{
		echo: &echo{running: make(chan struct{}), resume: make(chan struct{}), closed: make(chan struct{})},
		t:    t, out: gob.NewEncoder(ours), in: gob.NewDecoder(answers), pipe: ours, ended: make(chan error, 1),
	}
	go func() { p.ended <- onnxhost.Serve(theirs, write, p.echo) }()
	return p
}

func (p *parent) ask(q *onnxhost.Request) { p.t.Helper(); require.NoError(p.t, p.out.Encode(q)) }

func (p *parent) hear() *onnxhost.Response {
	p.t.Helper()
	a := &onnxhost.Response{}
	require.NoError(p.t, p.in.Decode(a))
	return a
}

func (p *parent) load() {
	p.t.Helper()
	p.ask(&onnxhost.Request{ID: 1, Op: onnxhost.Load, Session: 7, Model: &onnxhost.Model{Path: "good"}})
	require.Equal(p.t, &onnxhost.Response{ID: 1}, p.hear())
}

func (p *parent) run(id uint64) {
	p.t.Helper()
	in := onnxhost.Pack(&onnxhost.Tensor{Shape: []int64{2}, Float32: []float32{1, 2}})
	p.ask(&onnxhost.Request{ID: id, Op: onnxhost.Run, Session: 7, Inputs: []*onnxhost.Packed{in}})
}

func TestAnswersARunAndClearsItsInput(t *testing.T) {
	p := serve(t)
	p.load()
	p.run(2)
	<-p.running
	p.resume <- struct{}{}
	a := p.hear()
	require.Len(t, a.Outputs, 1)
	assert.Equal(t, &onnxhost.Tensor{Shape: []int64{2}, Float32: []float32{1, 2}}, a.Outputs[0].Unpack())
	assert.Equal(t, []float32{0, 0}, p.seen[0].Float32)
	require.NoError(t, p.pipe.Close())
	require.NoError(t, <-p.ended)
}

func TestCancelsTheRunItNames(t *testing.T) {
	p := serve(t)
	p.load()
	p.run(2)
	<-p.running
	p.ask(&onnxhost.Request{ID: 99, Op: onnxhost.Cancel})
	p.ask(&onnxhost.Request{ID: 2, Op: onnxhost.Cancel})
	assert.Equal(t, &onnxhost.Response{ID: 2, Failed: true}, p.hear())
}

func TestClosesOnlyOnceItsRunsAreDone(t *testing.T) {
	p := serve(t)
	p.load()
	p.run(2)
	<-p.running
	p.ask(&onnxhost.Request{ID: 3, Op: onnxhost.Close, Session: 7})
	p.run(4) // refused, which shows that the close has been taken
	assert.Equal(t, &onnxhost.Response{ID: 4, Failed: true}, p.hear())
	select {
	case <-p.closed:
		t.Fatal("closed during a run")
	default:
	}
	p.resume <- struct{}{}
	assert.Equal(t, uint64(2), p.hear().ID)
	assert.Equal(t, &onnxhost.Response{ID: 3, Failed: true}, p.hear(), "its own failure to close")
	p.ask(&onnxhost.Request{ID: 5, Op: onnxhost.Close, Session: 7})
	assert.Equal(t, &onnxhost.Response{ID: 5, Failed: true}, p.hear(), "closed already")
}

func TestSaysThatAModelDidNotLoad(t *testing.T) {
	p := serve(t)
	p.ask(&onnxhost.Request{ID: 1, Op: onnxhost.Load, Session: 7, Model: &onnxhost.Model{Path: "bad"}})
	assert.Equal(t, &onnxhost.Response{ID: 1, Failed: true}, p.hear())
}

func TestEndsOnNonsense(t *testing.T) {
	require.Error(t, onnxhost.Serve(strings.NewReader("nonsense"), io.Discard, &echo{}))
}

func TestPacksWholeNumbers(t *testing.T) {
	want := &onnxhost.Tensor{Shape: []int64{3}, Int64: []int64{-1, 0, 1 << 40}}
	assert.Equal(t, want, onnxhost.Pack(want).Unpack())
}
