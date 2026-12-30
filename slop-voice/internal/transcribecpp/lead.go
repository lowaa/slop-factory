package transcribecpp

import (
	"time"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// lead is how much of what came before a short sound a model gets, or 0 for all of it.
type lead time.Duration

// leads are by the variant of Parakeet. It knows many languages, and the more there is
// before a clipped word, the more often it writes it down in another one.
// accuracy/README.md says how each was chosen.
var leads = map[string]lead{"tdt-0.6b-ultra": lead(300 * time.Millisecond)}

func leadOf(arch, variant string) lead {
	if arch != parakeet {
		return 0
	}
	return leads[variant]
}

// skipped is how many bytes to leave out of size bytes of audio, so much of which came
// before the sound.
func (l lead) skipped(before time.Duration, size int) int {
	over := before - time.Duration(l)
	if l == 0 || over <= 0 {
		return 0
	}
	if skip := int(over*sampleRate/time.Second) * content.BytesPerSample; skip < size {
		return skip
	}
	return 0
}
