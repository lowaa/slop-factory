package transcribecpp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestWhatALeadSkips(t *testing.T) {
	t.Parallel()
	const size = 2 * sampleRate // a second
	for name, tc := range map[string]struct {
		lead, before time.Duration
		size, skips  int
	}{
		"no lead":                       {0, time.Second / 2, size, 0},
		"no sound that is known":        {time.Second / 10, 0, size, 0},
		"less than the lead":            {time.Second / 2, time.Second / 4, size, 0},
		"more than the lead":            {time.Second / 4, time.Second / 2, size, size / 4},
		"audio that has been discarded": {time.Second / 4, time.Second / 2, 0, 0},
	} {
		assert.Equal(t, tc.skips, lead(tc.lead).skipped(tc.before, tc.size), name)
	}
}
