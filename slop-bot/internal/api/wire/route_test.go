package wire

import (
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	testpb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/controltest/v1"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
)

// That every real route's values arrive is TestEveryRouteCarriesWhatJSONWould,
// in internal/control; here is what a mapping refuses.

func descriptor(m proto.Message) protoreflect.MessageDescriptor { return m.ProtoReflect().Descriptor() }

func TestAMappingThatDoesntFitIsRefused(t *testing.T) {
	t.Parallel()
	type echo struct {
		Text string `json:"text"`
	}
	type number struct {
		Text int `json:"text"`
	}
	type extra struct {
		Text  string `json:"text"`
		Extra string `json:"extra"`
	}
	type optional struct {
		Text *string `json:"text"`
	}
	type list struct {
		Text []string `json:"text"`
	}
	req, res := descriptor(&testpb.EchoRequest{}), descriptor(&testpb.EchoResponse{})
	good := Shape{In: reflect.TypeFor[echo](), Out: reflect.TypeFor[echo](), Request: req, Response: res}
	_, err := NewRoute(&good)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, want string
		change     func(*Shape)
	}{
		{"a body field the schema lacks", `"extra"`, func(s *Shape) { s.In = reflect.TypeFor[extra]() }},
		{"an answer field the schema lacks", `"extra"`, func(s *Shape) { s.Out = reflect.TypeFor[extra]() }},
		{"a request field nothing fills", "nothing the route takes", func(s *Shape) { s.Request = descriptor(&testpb.EchoRequestNewer{}) }},
		{"another type", "can't be", func(s *Shape) { s.In = reflect.TypeFor[number]() }},
		{"an optional the message can't leave out", "can't be left out", func(s *Shape) { s.In = reflect.TypeFor[optional]() }},
		{"a list of one", "can't be", func(s *Shape) { s.Out = reflect.TypeFor[list]() }},
		{"a list answer", "can't be", func(s *Shape) { s.Out = reflect.TypeFor[[]echo]() }},
		{"an answer that is no struct", "can't be", func(s *Shape) { s.Out, s.Response = reflect.TypeFor[string](), descriptor(&testpb.WhoAmIResponse{}) }},
		{"a query value the schema lacks", `"id"`, func(s *Shape) { s.Query = []string{"id"} }},
		{"a query value the body has too", `"text"`, func(s *Shape) { s.Query = []string{"text"} }},
		{"a parameter that isn't text", "kind is nothing the route takes", func(s *Shape) { s.In, s.Request = nil, descriptor(&testpb.WhoAmIResponse{}) }},
		{"a parameter that can be left out", "assignee is nothing the route takes", func(s *Shape) {
			s.In, s.Request = nil, descriptor(&pb.ListTicketsRequest{})
			s.Query = []string{"status"}
		}},
		{"a stream whose message has no opening", "opened", func(s *Shape) { s.Stream = true }},
	} {
		s := good
		tc.change(&s)
		_, err := NewRoute(&s)
		assert.ErrorContains(t, err, tc.want, tc.name)
	}
}

func routeOf(t *testing.T, out reflect.Type, query []string, m *rpc.Method) *Route {
	t.Helper()
	r, err := NewRoute(&Shape{Out: out, Query: query, Stream: true,
		Request: descriptor(m.NewRequest()), Response: descriptor(m.NewResponse())})
	require.NoError(t, err)
	return r
}

func TestParametersAndAQueryArriveAsTheirHandlerReadsThem(t *testing.T) {
	t.Parallel()
	route := api.TranscriptRoute
	r := routeOf(t, reflect.TypeFor[api.TranscriptEntry](), route.Query, route.RPC)
	q := url.Values{"tail": {"20"}, "since": {"2026-12-21T01:02:03.5Z"}, "full": {""}, "after": {"7"}}
	m := route.RPC.NewRequest()
	require.NoError(t, r.EncodeRequest([]string{"t1\xff"}, q, nil, m))
	got := r.DecodeRequest(m, nil)
	assert.Equal(t, q, got.Query)
	assert.Equal(t, map[string]string{"target": "t1\uFFFD"}, got.Params)

	m = route.RPC.NewRequest()
	require.NoError(t, r.EncodeRequest([]string{"t1"}, url.Values{"tail": {""}, "since": {""}}, nil, m))
	assert.Empty(t, r.DecodeRequest(m, nil).Query, "a value left empty is one not given")

	for _, bad := range []url.Values{{"after": {"x"}}, {"after": {"1", "2"}}, {"since": {"yesterday"}}, {"unknown": {"1"}}} {
		assert.ErrorIs(t, r.EncodeRequest([]string{"t1"}, bad, nil, route.RPC.NewRequest()), ErrValue, "%v", bad)
	}
	assert.Error(t, r.EncodeRequest(nil, nil, nil, route.RPC.NewRequest()), "a parameter short")
}

// Two parameters are told apart by the order the message declares them in.
func TestParametersAreInTheSchemasOrder(t *testing.T) {
	t.Parallel()
	route := api.RemoveBlockerRoute
	r, err := NewRoute(&Shape{Out: reflect.TypeFor[api.BlockerChange](),
		Request: descriptor(route.RPC.NewRequest()), Response: descriptor(route.RPC.NewResponse())})
	require.NoError(t, err)
	m := route.RPC.NewRequest()
	require.NoError(t, r.EncodeRequest([]string{"7", "9"}, nil, nil, m))
	assert.Equal(t, map[string]string{"id": "7", "blocker": "9"}, r.DecodeRequest(m, nil).Params)
}

func TestARepeatedQueryValueArrivesWhole(t *testing.T) {
	t.Parallel()
	route := api.ListTicketsRoute
	r, err := NewRoute(&Shape{Out: reflect.TypeFor[[]api.Ticket](), Query: route.Query,
		Request: descriptor(route.RPC.NewRequest()), Response: descriptor(route.RPC.NewResponse())})
	require.NoError(t, err)
	q := url.Values{"status": {"open", "blocked"}, "assignee": {"ada"}}
	m := route.RPC.NewRequest()
	require.NoError(t, r.EncodeRequest(nil, q, nil, m))
	assert.Equal(t, q, r.DecodeRequest(m, nil).Query)
}

func TestAStreamsOpeningIsNoItem(t *testing.T) {
	t.Parallel()
	r := routeOf(t, reflect.TypeFor[api.Event](), api.EventsRoute.Query, api.EventsRoute.RPC)
	m := api.EventsRoute.RPC.NewResponse()
	r.Open(m)
	assert.True(t, r.Opened(m))
	assert.False(t, r.DecodeAnswer(m, &api.Event{}))

	at := time.Date(2026, 12, 21, 1, 2, 3, 4, time.UTC)
	item := api.EventsRoute.RPC.NewResponse()
	require.NoError(t, r.EncodeAnswer(&api.Event{Seq: 3, At: at, Payload: []byte(`{ "a": 1 }`)}, item))
	assert.False(t, r.Opened(item))
	var got api.Event
	require.True(t, r.DecodeAnswer(item, &got))
	assert.Equal(t, at, got.At)
	assert.Equal(t, `{"a":1}`, string(got.Payload), "compact, as it is in a line of JSON")
	assert.Error(t, r.EncodeAnswer(&api.Event{Payload: []byte(`{`)}, api.EventsRoute.RPC.NewResponse()), "a payload that isn't JSON")
}

// What a newer build added is found wherever it is in the message.
func TestUnknownFieldLooksInsideMessages(t *testing.T) {
	t.Parallel()
	newer, err := proto.Marshal(&testpb.EchoRequestNewer{Text: "hi", Extra: "x"})
	require.NoError(t, err)
	m := &testpb.EchoRequest{}
	require.NoError(t, proto.Unmarshal(newer, m))
	assert.Equal(t, "slopbot.controltest.v1.EchoRequest", UnknownField(m))
	assert.Empty(t, UnknownField(&testpb.EchoRequest{Text: "hi"}))

	inner := &pb.StreamOpened{}
	inner.ProtoReflect().SetUnknown(newer)
	assert.Equal(t, "slopbot.v1.StreamOpened", UnknownField(&testpb.CountResponse{Item: &testpb.CountResponse_Opened{Opened: inner}}))
}
