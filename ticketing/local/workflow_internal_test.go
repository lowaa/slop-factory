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
