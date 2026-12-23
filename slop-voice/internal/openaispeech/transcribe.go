package openaispeech

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/openaiapi"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

type transcriber struct{ *openaiapi.Client }

// Transcribe implements provider.Transcriber.
func (t *transcriber) Transcribe(ctx context.Context, audio *content.Buffer) (content.Text, error) {
	ctx, cancel := context.WithTimeout(ctx, t.Profile.Timeout)
	defer cancel()
	form, err := t.form(audio)
	if err != nil {
		return content.Text{}, provider.NewError(t.Profile, provider.ReasonInternal)
	}
	res, err := t.Do(ctx, form)
	if err != nil {
		return content.Text{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var answer struct {
		Text *string `json:"text"`
	}
	if err := t.Decode(ctx, res, &answer); err != nil {
		return content.Text{}, err
	}
	if answer.Text == nil {
		return content.Text{}, provider.NewError(t.Profile, provider.ReasonBadResponse)
	}
	return content.NewText(*answer.Text), nil
}

// form is the upload, with the audio read straight from its buffer: a form
// written out whole would be a second copy that Discard couldn't clear.
func (t *transcriber) form(audio *content.Buffer) (*openaiapi.Call, error) {
	var around bytes.Buffer
	w := multipart.NewWriter(&around)
	for _, field := range [][2]string{{"model", t.Profile.Model}, {"response_format", "json"}} {
		if err := w.WriteField(field[0], field[1]); err != nil {
			return nil, err
		}
	}
	if _, err := w.CreateFormFile("file", "audio.wav"); err != nil {
		return nil, err
	}
	size := audio.Len()
	around.Write(wavHeader(audio.Encoding(), size))
	split := around.Len()
	if err := w.Close(); err != nil {
		return nil, err
	}
	head, tail := around.Bytes()[:split], around.Bytes()[split:]
	return &openaiapi.Call{
		Method: http.MethodPost, Path: []string{"audio", "transcriptions"}, ContentType: w.FormDataContentType(),
		Body:   io.MultiReader(bytes.NewReader(head), audio.Reader(), bytes.NewReader(tail)),
		Length: int64(around.Len()) + int64(size),
	}, nil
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
