// Package kokorotest is the files of a made-up Kokoro, with small dictionaries,
// for tests.
package kokorotest

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Phonemes are those the model has, numbered from 1 in this order.
const Phonemes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyzˈˌəɐðʊɪɹɾᵻ .,!?;:—()“”"

// Dictionary is one in Misaki's format. A letter is said as itself, stressed.
func Dictionary() string {
	words := map[string]any{
		"build": "bˈIld", "the": "ðə", "test": "tˈEst", "ready": "ɹˈEdi", "one": "wˈʊn", "two": "tˈU", "apple": "ˈApl",
		"use": map[string]any{"DEFAULT": "jˈUz", "NOUN": "jˈUs"}, "read": map[string]any{"DEFAULT": "ɹˈId", "VBN": "ɹˈEd"},
		"ID": map[string]any{"DEFAULT": "ˈId", "NOUN": nil}, "ASCII": "ˈAski", "Linux": "lˈInəks", "it": "It", "not": "nˌOt",
		"retry": "ɹitɹˈI", "cache": "kˈAS", "stop": "stˈOp", "need": "nˈId", "want": "wˈOnt", "monitor": "mˈOnItə", "fix": "fˈIks",
		"cube": "kjˈUb", "control": "kəntɹˈOl", "write": "ɹˈIt",
	}
	for l := 'A'; l <= 'Z'; l++ {
		words[string(l)] = "ˈ" + string(l)
	}
	raw, _ := json.Marshal(words) // strings and nils
	return string(raw)
}

// Install writes the model's files, for the voices given, to a new directory.
func Install(t testing.TB, voices ...string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, content []byte) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o600))
	}
	numbers := map[string]int{}
	for _, r := range Phonemes {
		numbers[string(r)] = len(numbers) + 1
	}
	tokenizer, err := json.Marshal(map[string]any{"model": map[string]any{"vocab": numbers}})
	require.NoError(t, err)
	write("tokenizer.json", tokenizer)
	for _, dialect := range []string{"gb", "us"} {
		write(dialect+"_gold.json", []byte(Dictionary()))
		write(dialect+"_silver.json", []byte(`{"build": "wrong", "silver": "sˈIlvə"}`))
	}
	write("g2p-vocab.json", []byte(`{"src": ["<pad>", "<us>", "<gb>", "g", "u", "e", "s"], "tgt": ["<pad>", "<bos>", "<eos>", "G", "ˈE", "s"], "max_src": 8, "max_tgt": 6}`))
	for i, name := range voices {
		style := make([]byte, 4*510*256)
		for n := range 510 {
			// What the engine is told of the voice: which it is, and for what length.
			binary.LittleEndian.PutUint32(style[4*256*n:], math.Float32bits(float32(i+1)))
			binary.LittleEndian.PutUint32(style[4*256*n+4:], math.Float32bits(float32(n+1)))
		}
		write(name+".bin", style)
	}
	return dir
}
