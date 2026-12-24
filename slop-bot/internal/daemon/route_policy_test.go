package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/control/controltest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// routePolicy is every route's policy, written out: a route registered
// without a line here, or with another policy, fails the test, so a
// route's policy changes only on purpose.
var routePolicy = map[string]api.Who{
	"/slopbot.v1.ArtifactService/UploadArtifact":      api.AgentOnly,
	"/slopbot.v1.ArtifactService/ListArtifacts":       api.Any,
	"/slopbot.v1.ArtifactService/GetArtifact":         api.Any,
	"/slopbot.v1.ArtifactService/DownloadArtifact":    api.UserOnly,
	"/slopbot.v1.DaemonService/GetHealth":             api.Any,
	"/slopbot.v1.MessageService/Tell":                 api.Any,
	"/slopbot.v1.MessageService/GetInbox":             api.Any,
	"/slopbot.v1.MessageService/AckInbox":             api.Any,
	"/slopbot.v1.MessageService/GetInboxLog":          api.UserOnly,
	"/slopbot.v1.AgentService/Ask":                    api.AgentOnly,
	"/slopbot.v1.DecisionService/ListAsks":            api.UserOnly,
	"/slopbot.v1.DecisionService/AnswerPermission":    api.UserOnly,
	"/slopbot.v1.AgentService/Discuss":                api.AgentOnly,
	"/slopbot.v1.DecisionService/ListDiscussions":     api.UserOnly,
	"/slopbot.v1.DecisionService/ResolveDiscussion":   api.UserOnly,
	"/slopbot.v1.AgentService/ReadyToMerge":           api.AgentOnly,
	"/slopbot.v1.AgentService/Done":                   api.AgentOnly,
	"/slopbot.v1.AgentService/SetNote":                api.AgentOnly,
	"/slopbot.v1.DaemonService/GetStatus":             api.Any,
	"/slopbot.v1.DaemonService/CordonHost":            api.UserOnly,
	"/slopbot.v1.DaemonService/DrainHost":             api.UserOnly,
	"/slopbot.v1.DaemonService/UncordonHost":          api.UserOnly,
	"/slopbot.v1.DaemonService/StreamEvents":          api.Any,
	"/slopbot.v1.DaemonService/ListActivity":          api.UserOnly,
	"/slopbot.v1.SettingsService/GetAutonomy":         api.Any,
	"/slopbot.v1.SettingsService/SetAutonomy":         api.UserOnly,
	"/slopbot.v1.SettingsService/GetConcurrency":      api.Any,
	"/slopbot.v1.SettingsService/SetConcurrency":      api.UserOnly,
	"/slopbot.v1.SettingsService/ResetConcurrency":    api.UserOnly,
	"/slopbot.v1.SettingsService/ListHarnesses":       api.Any,
	"/slopbot.v1.SettingsService/GetDefaultHarness":   api.UserOnly,
	"/slopbot.v1.SettingsService/SetDefaultHarness":   api.UserOnly,
	"/slopbot.v1.SettingsService/ResetDefaultHarness": api.UserOnly,
	"/slopbot.v1.SettingsService/ReloadConfig":        api.UserOnly,
	"/slopbot.v1.ObserveService/StreamTranscript":     api.UserOnly,
	"/slopbot.v1.ObserveService/WatchAgent":           api.UserOnly,
	"/slopbot.v1.HookService/CheckTool":               api.Any,
	"/slopbot.v1.HookService/RelayTuiHook":            api.AgentOnly,
	"/slopbot.v1.AttachService/Attach":                api.UserOnly,
	"/slopbot.v1.AttachService/ReportLaunched":        api.UserOnly,
	"/slopbot.v1.AttachService/HandBack":              api.UserOnly,
	"/slopbot.v1.AttachService/Detach":                api.UserOnly,
	"/slopbot.v1.WorktreeService/ListWorktrees":       api.UserOnly,
	"/slopbot.v1.WorktreeService/CleanWorktrees":      api.UserOnly,
	"/slopbot.v1.TicketService/CreateTicket":          api.Any,
	"/slopbot.v1.TicketService/DeleteTicket":          api.UserOnly,
	"/slopbot.v1.TicketService/ReviewDecision":        api.UserOnly,
	"/slopbot.v1.AttachmentService/UploadAttachment":  api.Any,
	"/slopbot.v1.AgentService/Review":                 api.AgentOnly,
	"/slopbot.v1.AgentService/Wait":                   api.AgentOnly,
	"/slopbot.v1.TicketService/ListTickets":           api.Any,
	"/slopbot.v1.TicketService/GetTicket":             api.Any,
	"/slopbot.v1.TicketService/UpdateTicket":          api.Any,
	"/slopbot.v1.TicketService/AssignTicket":          api.Any,
	"/slopbot.v1.TicketService/CommentOnTicket":       api.Any,
	"/slopbot.v1.TicketService/AddBlocker":            api.Any,
	"/slopbot.v1.TicketService/RemoveBlocker":         api.Any,
	"/slopbot.v1.TicketService/RefreshReviews":        api.UserOnly,
	"/slopbot.v1.TicketService/MoveTicket":            api.UserOnly,
	"/slopbot.v1.TicketService/PreviewShare":          api.UserOnly,
	"/slopbot.v1.TicketService/ShareTicket":           api.UserOnly,
	"/slopbot.v1.TicketService/UnshareTicket":         api.UserOnly,
	"/slopbot.v1.TicketService/MoveTicketOffHost":     api.UserOnly,
	"/slopbot.v1.DebtService/AddDebt":                 api.Any,
	"/slopbot.v1.DebtService/ListDebt":                api.Any,
	"/slopbot.v1.DebtService/GetDebt":                 api.Any,
	"/slopbot.v1.DebtService/CloseDebt":               api.Any,
}

// Every route the daemon serves refuses whom its policy says, over the
// socket, before its handler can run: an agent's token on a user-only
// route, and the user on an agent-only one.
func TestEveryRouteHoldsItsPolicy(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)

	routes := d.server.Routes()
	registered := map[string]bool{}
	for _, r := range routes {
		registered[r.Procedure] = true
		want, listed := routePolicy[r.Procedure]
		if !assert.True(t, listed, "%s has no policy in routePolicy", r.Procedure) {
			continue
		}
		assert.Equal(t, want, r.Who, r.Procedure)
		assert.Equal(t, r.Procedure == api.HealthRoute.RPC.Procedure(), r.Unversioned, "%s: only health answers every API version", r.Procedure)
		if !r.Unversioned {
			assert.Equal(t, "version_skew", rpcRefusal(t, control.Dialer(p.Socket()), "", r.Procedure, 0), "%s answers a CLI from before API versions", r.Procedure)
		}
		switch r.Who {
		case api.UserOnly:
			assert.Equal(t, "user_only_route", rpcRefusal(t, control.Dialer(p.Socket()), token, r.Procedure, api.Version), r.Procedure)
		case api.AgentOnly:
			assert.Equal(t, "agent_only_route", rpcRefusal(t, control.Dialer(p.Socket()), "", r.Procedure, api.Version), r.Procedure)
		}
	}
	for procedure := range routePolicy {
		assert.True(t, registered[procedure], "%s is in routePolicy but not served", procedure)
	}
}

// Every route's refusal reaches a client that is still sending its request:
// a CLI of another version is told so, not that its write failed.
func TestEveryRouteRefusesAClientStillSendingItsRequest(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	late := controltest.ServeLateBodies(t, p.Socket()+".late", d.server.Handler(tokenResolver{d.state.Agents}))
	for _, r := range d.server.Routes() {
		if !r.Unversioned {
			assert.Equal(t, "version_skew", rpcRefusal(t, late.Dial, "", r.Procedure, 0), r.Procedure)
		}
	}
}

// dialer is an http.Transport's DialContext.
type dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// rpcRefusal calls procedure over dial, as token ("" for the user), speaking
// apiVersion, with an empty request, and returns the error code it is
// refused with. It knows the method from the schema alone, as a proxy
// would.
func rpcRefusal(t *testing.T, dial dialer, token, procedure string, apiVersion int) string {
	t.Helper()
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(strings.ReplaceAll(procedure[1:], "/", ".")))
	require.NoError(t, err)
	md := d.(protoreflect.MethodDescriptor)
	// Kept alive, as the CLI's connection is. Told it is to close, the daemon
	// may refuse and hang up before the request is all sent, and the client
	// then reports its failed write.
	hc := &http.Client{Transport: &http.Transport{DialContext: dial}}
	defer hc.CloseIdleConnections()
	c := connect.NewClient(connecthttp.NewTransport(hc, "http://slop-bot"))
	ctx, info := connect.NewClientContext(context.Background())
	if token != "" {
		info.RequestHeader().Set("Authorization", "Bearer "+token)
	}
	if apiVersion != 0 {
		info.RequestHeader().Set(control.APIVersionHeader, strconv.Itoa(apiVersion))
	}
	spec := connect.Spec{Procedure: procedure}
	var stream connect.ClientStream
	switch {
	case md.IsStreamingClient():
		spec.StreamType = connect.StreamTypeClient
		stream, err = c.CallClientStream(ctx, spec)
		require.NoError(t, err)
		_ = stream.CloseSend() // refused already, perhaps: Receive says so
	case md.IsStreamingServer():
		spec.StreamType = connect.StreamTypeServer
		stream, err = c.CallServerStream(ctx, spec, &emptypb.Empty{})
		require.NoError(t, err)
	default:
		err = c.CallUnary(ctx, spec, &emptypb.Empty{}, &emptypb.Empty{})
	}
	if stream != nil {
		err = stream.Receive(&emptypb.Empty{})
		_ = stream.Close()
	}
	var ce *connect.Error
	if !assert.ErrorAs(t, err, &ce, procedure) || !assert.NotEmpty(t, ce.Details(), "%s: %v", procedure, err) {
		return ""
	}
	// The kit adds a detail of its own after it.
	v, err := connectproto.UnmarshalErrorDetail(ce.Details()[0])
	require.NoError(t, err)
	return v.(*pb.ErrorDetail).GetCode()
}

func TestListingArtifactsOfNoTicketIsABadRequest(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	_, err := control.Call(t.Context(), userClient(p), api.ArtifactListRoute, nil)
	assert.ErrorIs(t, err, control.ErrBadRequest)
}

// Every method of the schema says who may call it, and the daemon serves
// every one: a method is in slopbot.v1 because a route is it.
func TestEveryMethodOfTheSchemaHasACallerAndIsServed(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	served := map[string]bool{}
	for _, r := range d.server.Routes() {
		assert.False(t, served[r.Procedure], "%s is two routes'", r.Procedure)
		served[r.Procedure] = true
	}
	protoregistry.GlobalFiles.RangeFilesByPackage("slopbot.v1", func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			for j := range f.Services().Get(i).Methods().Len() {
				md := f.Services().Get(i).Methods().Get(j)
				procedure := "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
				assert.NotEqual(t, pb.Caller_CALLER_UNSPECIFIED, rpc.CallerOf(md), "%s doesn't say who may call it", procedure)
				assert.True(t, served[procedure], "%s isn't served", procedure)
				delete(served, procedure)
			}
		}
		return true
	})
	assert.Empty(t, served, "served, and not in the schema")
}

func TestTheHookRelayRefusesTheUserAndAnotherAgentsSession(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(context.Background(), &state.NewAgent{
		ID: ident.AgentID("t1-aaaaaa"), Ticket: "1", Harness: "agy", Driver: "tui",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	hook := func(token, session string) error {
		_, err := control.Call(t.Context(), agentClient(p, token), api.HookTUIRoute, &api.HookTUI{Session: session, Event: "Stop"})
		return err
	}
	assert.Equal(t, http.StatusForbidden, refusedStatus(hook("", "agy-t1-aaaaaa")))
	assert.Equal(t, http.StatusForbidden, refusedStatus(hook(token, "agy-t2-bbbbbb")))
	assert.NotEqual(t, http.StatusForbidden, refusedStatus(hook(token, "agy-t1-aaaaaa")), "its own session gets past the ownership check")
}

// refusedStatus is the status the daemon refused a call with, or 0.
func refusedStatus(err error) int {
	var refused *control.APIError
	if errors.As(err, &refused) {
		return refused.Status
	}
	return 0
}

// readEvents reads the whole event log as c sees it.
func readEvents(t *testing.T, c *control.Client) []map[string]any {
	t.Helper()
	s, err := control.OpenStream(t.Context(), c, api.EventsRoute, nil)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	var out []map[string]any
	for {
		_, err := s.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err)
		var e map[string]any
		require.NoError(t, json.Unmarshal(s.Line(), &e))
		out = append(out, e)
	}
}

// An agent following the log sees that things happened to other agents,
// never what they said: their questions, the user's messages to them, or
// their conversation; and event types not known to be safe not at all.
func TestAnAgentSeesOtherAgentsEventsRedacted(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	for _, e := range []*state.NewEvent{
		{Type: "agent.asked", Agent: "t2-bbbbbb", Ticket: "2", Payload: []byte(`{"question":"the secret plan?"}`)},
		{Type: "user.told", Agent: "t2-bbbbbb", Payload: []byte(`{"body":"psst"}`)},
		{Type: "harness.text", Agent: "t2-bbbbbb", Payload: []byte(`{"text":"thinking"}`)},
		{Type: "merge.refused", Agent: "t2-bbbbbb", Payload: []byte(`{"kind":"push","detail":"git push origin main"}`)},
		{Type: "some.future_event", Agent: "t2-bbbbbb", Payload: []byte(`{"detail":"x"}`)},
		{Type: "message.queued", Agent: "t1-aaaaaa", Payload: []byte(`{"to":"t1-aaaaaa","from":"user"}`)},
	} {
		_, err := d.state.Events.Append(ctx, e)
		require.NoError(t, err)
	}

	got := readEvents(t, agentClient(p, token))
	types := []string{}
	for _, e := range got {
		types = append(types, e["type"].(string))
		if e["agent"] != "t1-aaaaaa" {
			assert.Nil(t, e["payload"], "%s's payload is another agent's", e["type"])
		}
	}
	assert.Equal(t, []string{"agent.asked", "user.told", "message.queued"}, types)
	mine := got[len(got)-1]
	assert.NotNil(t, mine["payload"], "its own events are whole")

	assert.Len(t, readEvents(t, userClient(p)), 6, "the user sees everything")
}
