// Package onnxhost is the engine process's side of running ONNX models: it
// answers requests on a pipe with whatever runtime it is given. Package onnx
// is the other side.
package onnxhost

import (
	"encoding/binary"
	"math"
)

// Tensor is a named tensor's values, of whichever type is set.
type Tensor struct {
	Shape   []int64
	Float32 []float32
	Int64   []int64
}

// Clear overwrites the values.
func (t *Tensor) Clear() {
	clear(t.Float32)
	clear(t.Int64)
}

// Model is one to load, and the tensors to exchange with it, in order.
type Model struct {
	Path string
	// Threads is how many a run may use.
	Threads         int
	Inputs, Outputs []string
	// Inner are values the model works out on the way and doesn't hand out, each of
	// float32. They come after Outputs.
	Inner []string
}

// Op is what a request asks for.
type Op int

// Load and Close are of a session, Run is in one, and Cancel is of another
// request, which it names by ID and which it isn't answered itself.
const (
	Load Op = iota + 1
	Run
	Close
	Cancel
)

// Request is one message to the engine.
type Request struct {
	ID      uint64
	Op      Op
	Session uint64
	Model   *Model
	Inputs  []*Packed
}

// Response answers the request of the same ID. Failed has no words of the
// runtime's: they could quote the input.
type Response struct {
	ID      uint64
	Failed  bool
	Outputs []*Packed
}

// Packed is a Tensor as it is sent: gob takes numbers one by one, but bytes
// as they are.
type Packed struct {
	Shape   []int64
	Integer bool
	Data    []byte
}

// Pack copies t.
func Pack(t *Tensor) *Packed {
	p := &Packed{Shape: t.Shape, Integer: t.Int64 != nil}
	if p.Integer {
		p.Data = make([]byte, 0, 8*len(t.Int64))
		for _, v := range t.Int64 {
			p.Data = binary.LittleEndian.AppendUint64(p.Data, uint64(v)) // #nosec G115 -- the same bits
		}
		return p
	}
	p.Data = make([]byte, 0, 4*len(t.Float32))
	for _, v := range t.Float32 {
		p.Data = binary.LittleEndian.AppendUint32(p.Data, math.Float32bits(v))
	}
	return p
}

// Unpack copies p back, and clears it.
func (p *Packed) Unpack() *Tensor {
	defer clear(p.Data)
	t := &Tensor{Shape: p.Shape}
	if p.Integer {
		t.Int64 = make([]int64, len(p.Data)/8)
		for i := range t.Int64 {
			t.Int64[i] = int64(binary.LittleEndian.Uint64(p.Data[8*i:])) // #nosec G115 -- the same bits
		}
		return t
	}
	t.Float32 = make([]float32, len(p.Data)/4)
	for i := range t.Float32 {
		t.Float32[i] = math.Float32frombits(binary.LittleEndian.Uint32(p.Data[4*i:]))
	}
	return t
}
