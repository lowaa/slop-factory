package voiceapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

func TestWhenWordsWerePlayed(t *testing.T) {
	t.Parallel()
	const second = outputRate
	began := time.Unix(100, 0)
	after := func(s float64) time.Time { return began.Add(time.Duration(s * float64(time.Second))) }
	told := func(delay *int32, reports ...[2]float64) *timing {
		tm := &timing{}
		tm.place(second, []provider.WordAt{{Text: content.NewText("one"), From: second / 2, To: second}})
		tm.place(3*second, []provider.WordAt{{Text: content.NewText("two"), From: 2 * second, To: 3 * second}})
		for _, r := range reports { // the s of it that were played, and when that was told
			tm.report(int64(r[0]*second), after(r[1]), delay)
		}
		return tm
	}
	ms := proto.Int32
	for name, c := range map[string]struct {
		of       *timing
		sent     int64
		now      float64
		one, two float64 // when they began, or 0 for not known
	}{
		"as it was played":                    {told(ms(40), [2]float64{0.5, 0.5}, [2]float64{1, 1}), 3 * second, 1.1, 0.5, 2},
		"later, as it was asked for before":   {told(ms(40), [2]float64{0.5, 1.5}, [2]float64{1, 2}), 3 * second, 2.1, 1.5, 3},
		"a report was late":                   {told(ms(40), [2]float64{0.5, 0.9}, [2]float64{1, 1}), 3 * second, 1.1, 0.5, 2},
		"the last was":                        {told(ms(40), [2]float64{0.6, 0.6}, [2]float64{1, 1.4}), 3 * second, 1.4, 0.5, 2.4},
		"it paused between them":              {told(ms(40), [2]float64{1, 1}, [2]float64{2.5, 4.5}), 3 * second, 4.6, 0.5, 4},
		"all of it was played, long ago":      {told(ms(40), [2]float64{1, 1}, [2]float64{3, 3}), 3 * second, 9, 0.5, 2},
		"nothing was told":                    {told(ms(40)), 3 * second, 1.1, 0, 0},
		"nothing any more":                    {told(ms(40), [2]float64{1, 1}), 3 * second, 2.1, 0, 0},
		"the device is too slow":              {told(ms(501), [2]float64{1, 1}), 3 * second, 1.1, 0, 0},
		"it is just fast enough":              {told(ms(500), [2]float64{1, 1}), 3 * second, 1.1, 0.5, 2},
		"nobody knows how slow it is":         {told(nil, [2]float64{1, 1}), 3 * second, 1.1, 0, 0},
		"the words of the end aren't told of": {told(ms(40), [2]float64{1, 1}), 3*second + 1, 1.1, 0, 0},
	} {
		said, ok := c.of.said(c.sent, after(c.now))
		assert.Equal(t, c.one != 0, ok, name)
		if !ok {
			assert.Nil(t, said, name)
			continue
		}
		assert.WithinDuration(t, after(c.one), said[0].From, time.Microsecond, name)
		assert.WithinDuration(t, after(c.one+0.5), said[0].To, time.Microsecond, name)
		assert.WithinDuration(t, after(c.two), said[1].From, time.Microsecond, name)
		assert.Equal(t, "two", said[1].Text.Reveal())
	}
}
