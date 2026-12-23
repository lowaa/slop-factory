// Package provider is what Slop Voice asks of speech engines, and the set
// of them that a configuration selects.
package provider

import (
	"context"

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
	// Transcribe reads the whole of audio, and keeps none of it.
	Transcribe(ctx context.Context, audio *content.Buffer) (content.Text, error)
}

// Speech is what a Synthesiser is to say.
type Speech struct {
	Text  content.Text
	Voice string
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
	// Push gives the next audio and reports whether someone is speaking.
	Push(ctx context.Context, pcm []byte) (bool, error)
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
