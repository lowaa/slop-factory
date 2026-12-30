// Package provider is what Slop Voice asks of speech engines, and the set
// of them that a configuration selects.
package provider

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Provider is what every kind has in common. Building one loads whatever
// it needs; Ready then says whether it can work now.
type Provider interface {
	// Ready checks the provider without sending any conversation content
	// or downloading anything. Its error is an *Error, or ctx's.
	Ready(ctx context.Context) error
	// Close frees what building it took. No call is in progress by then.
	Close() error
}

// Transcriber turns speech into text.
type Transcriber interface {
	Provider
	// Transcribe reads the whole of r's audio, and keeps none of it.
	Transcribe(ctx context.Context, r *Recording) (*Transcription, error)
}

// Recording is one utterance for a Transcriber.
type Recording struct {
	Audio *content.Buffer
	// Vocabulary is names and terms that it may contain, as a hint.
	Vocabulary []content.Text
	// Orders are whole utterances that it may well be, as a hint.
	Orders []string
	// Before is how much of Audio came before the short sound that it is of, or 0 if
	// that isn't known. An engine that such audio confuses may leave most of it out.
	Before time.Duration
}

// Transcription is what was said.
type Transcription struct {
	Text content.Text
	// Words are the text's, in order. Nil if the engine doesn't tell how sure
	// it is of them.
	Words []Word
	// Alone is how sure the engine is of its one word as an order or answer said by itself, from 0
	// to 1, if it isn't as sure of a word like that as it should be. Else it is 0, and
	// Words tells.
	Alone float64
	// Vocabulary is what the engine was told to expect. It may write that down
	// when nobody said it.
	Vocabulary []content.Text
	// Orders are the same, of whole utterances.
	Orders []string
}

// Word is one of them, without the space around it.
type Word struct {
	Text content.Text
	// Confidence is from 0 to 1.
	Confidence float64
}

// Speech is what a Synthesiser is to say.
type Speech struct {
	Text  content.Text
	Voice string
	// Rate is how fast to speak, 1 being as usual. 0 is 1 too.
	Rate float32
	// Pronunciations are this request's own, before any configured ones, as
	// pronounce.Entries. An adapter whose Info doesn't say Pronounces leaves
	// them unused.
	Pronunciations map[string]string
	// Place, if set, is told where the words are in the sound up to a sample, before
	// that much is written. An adapter that can't tell never calls it.
	Place func(until int64, words []WordAt)
}

// WordAt is a word of a Speech and where its sound is, in samples from the start.
type WordAt struct {
	Text     content.Text
	From, To int64
}

// Sink takes synthesised audio. Write waits while the listener is behind,
// and doesn't keep pcm.
type Sink interface {
	Write(ctx context.Context, pcm []byte) error
}

// Synthesiser turns text into speech.
type Synthesiser interface {
	Provider
	// Encoding is the format of the audio it makes.
	Encoding() content.Format
	// Synthesise writes the speech to out as it is made, in whole samples.
	Synthesise(ctx context.Context, s *Speech, out Sink) error
}

// SpeechDetector tells speech from silence and noise.
type SpeechDetector interface {
	Provider
	// Detect starts on a new stream of microphone audio.
	Detect(f content.Format) (SpeechStream, error)
}

// SpeechStream is one microphone's detection, which remembers what it heard.
type SpeechStream interface {
	// Push gives the next audio, and answers how likely it is, from 0 to 1,
	// that someone is speaking in each frame that this completes.
	Push(ctx context.Context, pcm []byte) ([]float64, error)
	// Frame is how many samples each frame has.
	Frame() int
	Close() error
}

// TurnDetector tells a finished turn from a pause for thought.
type TurnDetector interface {
	Provider
	// EndOfTurn reports whether the speaker of audio has finished.
	EndOfTurn(ctx context.Context, audio *content.Buffer) (bool, error)
}

// Prompt is one request to a Summariser.
type Prompt struct {
	// Instructions are the same for every request, and hold no content:
	// other users of the machine may see them.
	Instructions string
	Text         content.Text
}

// Summariser is a language model that can do nothing but answer.
type Summariser interface {
	Provider
	// Summarise answers p. It remembers nothing of it afterwards.
	Summarise(ctx context.Context, p *Prompt) (content.Text, error)
}

// Warmer is a provider whose model isn't always loaded, as another program
// may let go of it.
type Warmer interface {
	// Warm has the model loaded, if that may be needed and costs nothing. It
	// sends no conversation content, and leaves a model elsewhere alone.
	Warm(ctx context.Context) error
}
