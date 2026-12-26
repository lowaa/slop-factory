// Package speechform is the upload that transcription servers take.
package speechform

import (
	"bytes"
	"encoding/binary"
	"io"
	"mime/multipart"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Form is one request's body.
type Form struct {
	ContentType string
	Body        io.Reader
	Length      int64
}

// New is r with some fields. The audio is read straight from its buffer: a
// form written out whole would be a second copy that Discard couldn't clear.
func New(r *provider.Recording, fields ...[2]string) *Form {
	var around bytes.Buffer // which takes all it is given: writing to it can't fail
	w := multipart.NewWriter(&around)
	if h := hint(r); h != "" {
		fields = append(fields, [2]string{"prompt", h})
	}
	for _, field := range fields {
		_ = w.WriteField(field[0], field[1])
	}
	_, _ = w.CreateFormFile("file", "audio.wav")
	size := r.Audio.Len()
	around.Write(wavHeader(r.Audio.Encoding(), size))
	split := around.Len()
	_ = w.Close()
	head, tail := around.Bytes()[:split], around.Bytes()[split:]
	return &Form{
		ContentType: w.FormDataContentType(),
		Body:        io.MultiReader(bytes.NewReader(head), r.Audio.Reader(), bytes.NewReader(tail)),
		Length:      int64(around.Len()) + int64(size),
	}
}

// hint is what r may contain, as words that might have come before. The orders
// are last, where an engine heeds them most.
func hint(r *provider.Recording) string {
	var sentences []string
	if len(r.Vocabulary) > 0 {
		terms := make([]string, len(r.Vocabulary))
		for i, t := range r.Vocabulary {
			terms[i] = t.Reveal()
		}
		sentences = append(sentences, strings.Join(terms, ", ")+".")
	}
	for _, order := range r.Orders {
		sentences = append(sentences, order+".")
	}
	return strings.Join(sentences, " ")
}

const wavHeaderSize = 44

func wavHeader(f content.Format, size int) []byte {
	h := make([]byte, 0, wavHeaderSize)
	u16 := func(v int) { h = binary.LittleEndian.AppendUint16(h, uint16(v)) } // #nosec G115 -- small constants
	u32 := func(v int) { h = binary.LittleEndian.AppendUint32(h, uint32(v)) } // #nosec G115 -- far below 4 GiB: utterances are bounded
	h = append(h, "RIFF"...)
	u32(wavHeaderSize - 8 + size)
	h = append(h, "WAVEfmt "...)
	u32(16) // the fmt chunk's length
	u16(1)  // PCM
	u16(1)  // mono
	u32(f.SampleRate)
	u32(f.BytesPerSecond())
	u16(content.BytesPerSample)
	u16(8 * content.BytesPerSample)
	h = append(h, "data"...)
	u32(size)
	return h
}
