package config

// Kind is one of the jobs a provider does. Each is chosen on its own.
type Kind string

const (
	Transcription   Kind = "transcription"
	Synthesis       Kind = "synthesis"
	SpeechDetection Kind = "speech_detection"
	TurnDetection   Kind = "turn_detection"
)

// Kinds is every kind, in the order they are shown.
func Kinds() []Kind { return []Kind{Transcription, Synthesis, SpeechDetection, TurnDetection} }

// AdapterInfo is what an adapter supports, which decides the settings its
// profiles take.
type AdapterInfo struct {
	Kinds []Kind
	// Local adapters run a model on this machine, so they take a device.
	// The others call an endpoint, so they take that and a credential.
	Local bool
	// Managed adapters are local ones whose models are in the catalogue.
	Managed bool
}
