package api_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

func TestAWindowLapsesAtItsLapseTime(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)
	l := &api.HarnessLimit{LapsesAt: at}
	assert.False(t, l.Lapsed(at.Add(-time.Second)))
	assert.True(t, l.Lapsed(at))
	assert.True(t, l.Lapsed(at.Add(time.Hour)))
	assert.False(t, (&api.HarnessLimit{}).Lapsed(at), "a daemon that didn't say never lapses it")
}
