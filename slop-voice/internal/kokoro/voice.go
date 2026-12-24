package kokoro

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/lowaa/slop-factory/slop-voice/internal/pronounce"
)

const (
	// styleSize is how many numbers say how a voice sounds, and styles how
	// many sets of them it has: one for each length of input.
	styleSize = 256
	styles    = 510
)

// voice is one of the model's, as in its .bin file.
type voice struct {
	dialect pronounce.Dialect
	style   []float32
}

func readVoice(dir, name string) (*voice, error) {
	raw, err := os.ReadFile(filepath.Join(dir, name+".bin")) // #nosec G304 -- an installed model's file
	if err != nil {
		return nil, fmt.Errorf("kokoro: %w", err)
	}
	if len(raw) != 4*styles*styleSize {
		return nil, fmt.Errorf("kokoro: the voice %s isn't of the size expected", name)
	}
	v := &voice{dialect: pronounce.American, style: make([]float32, styles*styleSize)}
	if name[0] == 'b' {
		v.dialect = pronounce.British
	}
	for i := range v.style {
		v.style[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return v, nil
}

// styleFor is the voice for an input of n phonemes.
func (v *voice) styleFor(n int) []float32 { return v.style[(n-1)*styleSize : n*styleSize] }

// tokens numbers phonemes as the model does.
type tokens map[rune]int64

func readTokens(dir string) (tokens, error) {
	raw, err := os.ReadFile(filepath.Join(dir, phonemesFile)) // #nosec G304 -- an installed model's file
	if err != nil {
		return nil, fmt.Errorf("kokoro: %w", err)
	}
	var file struct {
		Model struct {
			Vocab map[string]int64 `json:"vocab"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("kokoro: %w", err)
	}
	if len(file.Model.Vocab) == 0 {
		return nil, errors.New("kokoro: the tokenizer has no phonemes")
	}
	t := tokens{}
	for s, id := range file.Model.Vocab {
		r, _ := utf8.DecodeRuneInString(s)
		t[r] = id
	}
	return t, nil
}

// of is phonemes as the model takes them, between two zeros. It leaves out
// what the model has no sound for, and what is over its limit.
func (t tokens) of(phonemes string) []int64 {
	ids := []int64{0}
	for _, r := range phonemes {
		if id, ok := t[r]; ok && len(ids) <= styles {
			ids = append(ids, id)
		}
	}
	return append(ids, 0)
}
