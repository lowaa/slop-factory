// Package sayso guesses how words are said with the model of that name
// (https://huggingface.co/rednaSander/sayso, Apache-2.0).
package sayso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnx"
	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

// The model's files.
const (
	Encoder    = "g2p-encoder.onnx"
	Decoder    = "g2p-decoder.onnx"
	Vocabulary = "g2p-vocab.json"
)

const threads = 2

type vocabulary struct {
	Src    []string `json:"src"`
	Tgt    []string `json:"tgt"`
	MaxSrc int      `json:"max_src"`
	MaxTgt int      `json:"max_tgt"`
}

// Guesser implements pronounce.Guesser. Its sessions are closed with the
// engine they are in.
type Guesser struct {
	encoder, decoder *onnx.Session
	vocabulary       *vocabulary
	letters          map[string]int64
	begin, end       int64
}

// Load loads the model from dir into e.
func Load(ctx context.Context, e *onnx.Engine, dir string) (*Guesser, error) {
	raw, err := os.ReadFile(filepath.Join(dir, Vocabulary)) // #nosec G304 -- an installed model's file
	if err != nil {
		return nil, fmt.Errorf("sayso: %w", err)
	}
	g := &Guesser{vocabulary: &vocabulary{}, letters: map[string]int64{}}
	if err := json.Unmarshal(raw, g.vocabulary); err != nil {
		return nil, fmt.Errorf("sayso: %w", err)
	}
	for i, s := range g.vocabulary.Src {
		g.letters[s] = int64(i)
	}
	g.begin, g.end = int64(slices.Index(g.vocabulary.Tgt, "<bos>")), int64(slices.Index(g.vocabulary.Tgt, "<eos>"))
	if g.begin < 0 || g.end < 0 {
		return nil, errors.New("sayso: the vocabulary has no start or end")
	}
	if g.encoder, err = e.Load(ctx, &onnx.Model{
		Path: filepath.Join(dir, Encoder), Threads: threads, Inputs: []string{"src"}, Outputs: []string{"mem"},
	}); err != nil {
		return nil, err
	}
	g.decoder, err = e.Load(ctx, &onnx.Model{
		Path: filepath.Join(dir, Decoder), Threads: threads, Inputs: []string{"tgt", "mem"}, Outputs: []string{"logits"},
	})
	return g, err
}

// Guess implements pronounce.Guesser. It can't tell for a word that is too
// long or has none of the letters it knows.
func (g *Guesser) Guess(ctx context.Context, d pronounce.Dialect, word string) (string, error) {
	src := []int64{g.letters["<"+string(d)+">"]}
	for _, r := range word {
		if id, ok := g.letters[string(r)]; ok {
			src = append(src, id)
		}
	}
	if len(src) == 1 || len(src) > g.vocabulary.MaxSrc {
		return "", nil
	}
	mem, err := g.encoder.Run(ctx, &onnx.Tensor{Shape: []int64{1, int64(len(src))}, Int64: src})
	if err != nil {
		return "", err
	}
	defer mem[0].Clear()
	var said strings.Builder
	tgt := []int64{g.begin}
	for len(tgt) < g.vocabulary.MaxTgt {
		out, err := g.decoder.Run(ctx, &onnx.Tensor{Shape: []int64{1, int64(len(tgt))}, Int64: tgt}, mem[0])
		if err != nil {
			return "", err
		}
		next, err := g.likeliest(out[0])
		if err != nil {
			return "", err
		}
		if next == g.end || next == g.begin || next == 0 {
			break
		}
		said.WriteString(g.vocabulary.Tgt[next])
		tgt = append(tgt, next)
	}
	return said.String(), nil
}

// likeliest is the best next phoneme: the model scores all, for each so far.
func (g *Guesser) likeliest(scores *onnx.Tensor) (int64, error) {
	n := len(g.vocabulary.Tgt)
	if len(scores.Float32) < n {
		return 0, onnx.ErrFailed
	}
	last := scores.Float32[len(scores.Float32)-n:]
	return int64(slices.Index(last, slices.Max(last))), nil
}
