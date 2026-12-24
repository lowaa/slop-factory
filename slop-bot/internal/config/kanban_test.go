package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheKanbanIsOnWithTheWebListenerUnlessTurnedOff(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"":                                      false,
		"web: {kanban: true}\n":                 false,
		"web: {enabled: true}\n":                true,
		"web: {enabled: true, kanban: true}\n":  true,
		"web: {enabled: true, kanban: false}\n": false,
	} {
		c, err := parse(t, in)
		require.NoError(t, err)
		assert.Equal(t, want, c.Web.ServesKanban(), in)
	}
}
