package rpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testpb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1/controltestv1connect"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
)

var mine = Of[testpb.MineRequest, testpb.MineResponse](controltestv1connect.ControlTestServiceMineProcedure)

func TestDescribeFindsAMethodAndItsCaller(t *testing.T) {
	t.Parallel()
	md, err := Describe(mine)
	require.NoError(t, err)
	assert.Equal(t, pb.Caller_CALLER_USER_ONLY, CallerOf(md))

	md, err = Describe(Of[testpb.UnlabelledRequest, testpb.UnlabelledResponse](controltestv1connect.ControlTestServiceUnlabelledProcedure))
	require.NoError(t, err)
	assert.Equal(t, pb.Caller_CALLER_UNSPECIFIED, CallerOf(md))
}

func TestDescribeRefusesWhatIsntInTheSchema(t *testing.T) {
	t.Parallel()
	_, err := Describe(Of[testpb.MineRequest, testpb.MineResponse]("/slopbot.controltest.v1.ControlTestService/New"))
	assert.Error(t, err)
	_, err = Describe(Of[testpb.MineRequest, testpb.MineResponse]("/slopbot.controltest.v1.MineRequest"))
	assert.ErrorContains(t, err, "isn't a method")
	_, err = Describe(Of[testpb.MineRequest, testpb.TheirsResponse](controltestv1connect.ControlTestServiceMineProcedure))
	assert.ErrorContains(t, err, "bound to")
}
