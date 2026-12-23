package harness

import (
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
)

func TestFailedLimit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 16, 30, 0, 0, time.Local)
	for text, want := range map[string]time.Time{
		"try again at 6:00 PM.":                now.Add(90 * time.Minute),
		"try again at Dec 23rd, 2026 3:00 PM.": time.Date(2026, 12, 23, 15, 0, 0, 0, time.Local),
		"resets 1am":                           time.Date(2026, 12, 19, 1, 0, 0, 0, time.Local),
		"resets Jan 2, 3pm":                    time.Date(2027, 1, 2, 15, 0, 0, 0, time.Local),
		"try again at 33:12PM":                 {},
		"unknown":                              {},
	} {
		assert.Equal(t, want.UTC(), FailedLimit(text, clock.NewFake(now)).ResetsAt, text)
	}
	assert.False(t, FailedLimit("resets 1am", nil).ResetsAt.IsZero())
}
