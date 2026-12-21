package rpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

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

func TestACodecCarriesMessagesInAndOutOfEnvelopes(t *testing.T) {
	t.Parallel()
	into := (&testpb.EchoRequest{}).ProtoReflect().Type()
	c := binaryOf(into)
	want := &testpb.EchoRequest{Text: "hi"}
	inEnvelope, err := c.Marshal(&envelope{m: want})
	require.NoError(t, err)
	bare, err := c.Marshal(want)
	require.NoError(t, err)
	assert.Equal(t, bare, inEnvelope)

	var e envelope
	require.NoError(t, c.Unmarshal(bare, &e))
	assert.True(t, proto.Equal(want, e.m))
	got := &testpb.EchoRequest{}
	require.NoError(t, c.Unmarshal(bare, got))
	assert.True(t, proto.Equal(want, got))

	assert.Error(t, c.Unmarshal([]byte("\xff"), &e), "an answer that can't be read is an error at once")
	require.NoError(t, binaryOf(into).ofRequests().Unmarshal([]byte("\xff"), &e))
	var unreadable *UnreadableError
	assert.ErrorAs(t, e.unreadable, &unreadable, "a request's is the handler's")

	_, err = c.Marshal("text")
	assert.Error(t, err)
	assert.Error(t, c.Unmarshal(bare, new(string)))
	assert.True(t, proto.Equal(&testpb.EchoRequest{}, messageOf(nil, into)), "an empty message, which Connect doesn't read")
}
