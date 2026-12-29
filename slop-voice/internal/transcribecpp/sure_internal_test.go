package transcribecpp

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAScale(t *testing.T) {
	t.Parallel()
	points := []point{{0, 0}, {0.2, 0.6}, {0.4, 0.8}, {1, 1}}
	for says, worth := range map[float64]float64{0: 0, 0.1: 0.3, 0.2: 0.6, 0.3: 0.7, 0.4: 0.8, 0.7: 0.9, 1: 1} {
		assert.InDelta(t, worth, scaled(points, says), 1e-9, "%v", says)
	}
}

// The surer is always worth more, and none is worth more than sure.
func TestTheScalesThatAreUsed(t *testing.T) {
	t.Parallel()
	for variant, points := range alone {
		assert.Contains(t, choices, variant)
		assert.Equal(t, point{0, 0}, points[0])
		assert.Equal(t, point{1, 1}, points[len(points)-1])
		for i := 1; i < len(points); i++ {
			assert.Greater(t, points[i].says, points[i-1].says, variant)
			assert.Greater(t, points[i].worth, points[i-1].worth, variant)
		}
	}
}
