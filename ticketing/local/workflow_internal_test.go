package local

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkflowCodecErrors(t *testing.T) {
	t.Parallel()
	_, err := decodeWorkflowCtx("{")
	require.Error(t, err)
	effects, err := decodeEffects("")
	require.NoError(t, err)
	require.Nil(t, effects)
	_, err = decodeEffects("{")
	require.Error(t, err)
}

func TestAppliedEffectsCodec(t *testing.T) {
	t.Parallel()
	for _, effects := range [][]string{nil, {}, {"stop", "merged\"quote"}} {
		encoded := encodeAppliedEffects(effects)
		got, err := decodeAppliedEffects(encoded)
		require.NoError(t, err, encoded)
		if effects == nil {
			effects = []string{}
		}
		require.Equal(t, effects, got)
	}
	_, err := decodeAppliedEffects("{")
	require.Error(t, err)
	_, err = decodeAppliedEffects("null")
	require.NoError(t, err)
}
