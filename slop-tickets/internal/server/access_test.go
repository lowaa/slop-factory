package server_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/web/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lowaa/slop-factory/slop-tickets/internal/server"
	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var user = ident.UserPrincipal()

// raw is the generated client, sending just what it is told to.
type raw struct {
	pb.TicketingServiceClient
}

func (r *rig) raw(t *testing.T, authorization ...string) raw {
	t.Helper()
	with := func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			info, _ := connect.CallInfoForClientContext(ctx)
			info.RequestHeader().SetValues("Authorization", authorization)
			return next(ctx, spec)
		}
	}
	c, err := rpc.NewClient(&rpc.ClientConfig{HTTP: http.DefaultClient, URL: r.url, Errors: api.Errors,
		Interceptors: []connect.ClientInterceptor{with, api.ReadDetail}})
	require.NoError(t, err)
	return raw{pb.NewTicketingServiceClient(c)}
}

func call[Req, Res any](f func(context.Context, *Req) (*Res, error), m *Req) func(*testing.T) error {
	return func(t *testing.T) error {
		_, err := f(t.Context(), m)
		return err
	}
}

// calls is every method, each called well enough to succeed by the user, or
// by the agent of ticket 1, on machine m1. Ticket 2 is there to act on, and
// 3 to block with.
func calls(c raw, by *pb.Principal, id string) map[string]func(*testing.T) error {
	wfEvent := &pb.WorkflowEvent{Kind: tickets.WorkflowEventCancel.String(), Caller: &pb.WorkflowActor{Kind: "user"}}
	if by.GetAgent() != "" {
		wfEvent = &pb.WorkflowEvent{Kind: tickets.WorkflowEventStartWork.String(),
			Caller: &pb.WorkflowActor{Kind: "agent", Agent: by.GetAgent()}}
	}
	return map[string]func(*testing.T) error{
		"WhoAmI":                       call(c.WhoAmI, &pb.WhoAmIRequest{}),
		"GetTicket":                    call(c.GetTicket, &pb.GetTicketRequest{Id: "2"}),
		"ListTickets":                  call(c.ListTickets, &pb.ListTicketsRequest{}),
		"CountOutstandingAgentCreated": call(c.CountOutstandingAgentCreated, &pb.CountOutstandingAgentCreatedRequest{}),
		"GetBlockers":                  call(c.GetBlockers, &pb.GetBlockersRequest{Ticket: "2"}),
		"ListRecentlyDone":             call(c.ListRecentlyDone, &pb.ListRecentlyDoneRequest{Limit: 3}),
		"CreateTicket":                 call(c.CreateTicket, &pb.CreateTicketRequest{RequestId: id + "1", By: by, Title: "x"}),
		"UpdateTicket":                 call(c.UpdateTicket, &pb.UpdateTicketRequest{RequestId: id + "2", By: by, Id: "1", Title: proto.String("y")}),
		"AssignTicket":                 call(c.AssignTicket, &pb.AssignTicketRequest{RequestId: id + "3", By: by, Id: "1", Assignee: "aaron"}),
		"CommentOnTicket":              call(c.CommentOnTicket, &pb.CommentOnTicketRequest{RequestId: id + "4", By: by, Id: "2", Body: "hi"}),
		"GetWorkflow":                  call(c.GetWorkflow, &pb.GetWorkflowRequest{Ticket: "2"}),
		"EnsureWorkflow": call(c.EnsureWorkflow, &pb.EnsureWorkflowRequest{RequestId: id + "7", By: by, Workflow: &pb.Workflow{
			Ticket: "2", Stage: string(tickets.StageLeadIntake),
			Ctx: &pb.WorkflowContext{Kind: string(tickets.WorkflowEpic), Lead: "builder"},
		}}),
		"ImportWorkflow": call(c.ImportWorkflow, &pb.ImportWorkflowRequest{RequestId: id + "9", By: by, Workflow: &pb.Workflow{
			Ticket: "2", Stage: string(tickets.StageLeadIntake),
			Ctx: &pb.WorkflowContext{Kind: string(tickets.WorkflowEpic), Lead: "builder"},
		}}),
		"ChangeWorkflow": call(c.ChangeWorkflow, &pb.ChangeWorkflowRequest{RequestId: id + "8", By: by, Ticket: "2",
			Change: &pb.WorkflowChange{Event: wfEvent}}),
		"ListWorkflows": call(c.ListWorkflows, &pb.ListWorkflowsRequest{}),
		"RecordWorkflowProgress": call(c.RecordWorkflowProgress, &pb.RecordWorkflowProgressRequest{
			RequestId: id + "10", By: by, Ticket: "1", DeliveredMessageId: 1, AppliedEffects: []string{"effect"}}),
		"AddBlocker":    call(c.AddBlocker, &pb.AddBlockerRequest{RequestId: id + "5", By: by, Ticket: "1", Blocker: "3"}),
		"RemoveBlocker": call(c.RemoveBlocker, &pb.RemoveBlockerRequest{RequestId: id + "6", By: by, Ticket: "1", Blocker: "2"}),
		"ClaimTicket":   call(c.ClaimTicket, &pb.ClaimTicketRequest{By: by, Id: "1", Machine: "m1"}),
		"ReleaseTicket": call(c.ReleaseTicket, &pb.ReleaseTicketRequest{By: by, Id: "2", Machine: "m1"}),
		"AckEvents":     call(c.AckEvents, &pb.AckEventsRequest{}),
		"FollowEvents": func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s, err := c.FollowEvents(ctx, &pb.FollowEventsRequest{})
			if err != nil {
				return err
			}
			_, err = s.Receive()
			return err
		},
	}
}

// withTickets is a rig with tickets 1 to 3, the first claimed by m1.
func withTickets(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, &tickets.Config{AgentsMaySetUrgent: true})
	for _, title := range []string{"home", "other", "blocker"} {
		_, err := r.store.Create(t.Context(), user, &tickets.NewTicket{Title: title, Status: tickets.StatusOpen})
		require.NoError(t, err)
	}
	_, err := r.store.Claim(t.Context(), user, "1", &tickets.Machine{ID: "m1"})
	require.NoError(t, err)
	_, err = r.store.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: "2", Stage: tickets.StageLeadIntake, Parent: "1", Epic: "1",
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowEpic, Lead: "builder"},
	})
	require.NoError(t, err)
	_, err = r.store.EnsureWorkflow(t.Context(), user, &tickets.Workflow{
		Ticket: "1", Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "builder"},
	})
	require.NoError(t, err)
	return r
}

func methods() []protoreflect.MethodDescriptor {
	ms := pb.File_sloptickets_v1_tickets_proto.Services().Get(0).Methods()
	out := make([]protoreflect.MethodDescriptor, ms.Len())
	for i := range out {
		out[i] = ms.Get(i)
	}
	return out
}

// No method answers without a live token.
func TestEveryMethodNeedsALiveToken(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	good := r.secret(t, "m1")
	revoked := r.secret(t, "gone")
	require.NoError(t, r.store.RevokeToken(t.Context(), 2))
	for name, header := range map[string][]string{
		"no token":           nil,
		"a blank one":        {"Bearer "},
		"a made-up one":      {"Bearer slt_00"},
		"a revoked one":      {"Bearer " + revoked},
		"without its scheme": {good},
		"another scheme":     {"Basic " + good},
		"two":                {"Bearer " + good, "Bearer " + good},
	} {
		all := calls(r.raw(t, header...), &pb.Principal{}, "x")
		for _, md := range methods() {
			f, ok := all[string(md.Name())]
			require.True(t, ok, "%s isn't tested: add it to calls", md.Name())
			err := f(t)
			assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "%s with %s: %v", md.Name(), name, err)
			assert.ErrorIs(t, err, api.ErrUnauthenticated)
		}
	}
	got, err := r.store.List(t.Context(), nil)
	require.NoError(t, err)
	assert.Len(t, got.Tickets, 3, "and nothing was written")
	for name, f := range calls(r.raw(t, "Bearer "+good), &pb.Principal{}, "x") {
		assert.NoError(t, f(t), "%s with a good one", name)
	}
}

// What a machine may do for an agent, or with claims, by what each method
// says it does: another machine's claim gives it nothing.
func TestAnotherMachinesClaimGivesNothing(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	agent := &pb.Principal{Agent: "builder", Ticket: "1"}
	m2 := calls(r.raw(t, "Bearer "+r.secret(t, "m2")), agent, "x")
	m2user := calls(r.raw(t, "Bearer "+r.secret(t, "m2")), &pb.Principal{}, "y")
	nobody := calls(r.raw(t, "Bearer "+r.secret(t, "m1")), nil, "z")
	before, err := r.store.List(t.Context(), &tickets.Query{WithComments: true})
	require.NoError(t, err)
	for _, md := range methods() {
		name := string(md.Name())
		switch api.AccessOf(md) {
		case pb.Access_ACCESS_WRITE:
			want := tickets.ErrNotOnMachine
			if name == "AssignTicket" || name == "EnsureWorkflow" || name == "ImportWorkflow" {
				want = tickets.ErrUserOnly // refused to any agent, before that
			}
			assert.ErrorIs(t, m2[name](t), want, name)
			assert.ErrorIs(t, nobody[name](t), tickets.ErrInvalidPrincipal, name)
		case pb.Access_ACCESS_CLAIM:
			assert.ErrorIs(t, m2user[name](t), tickets.ErrOtherMachine, "%s for m1", name)
			assert.ErrorIs(t, nobody[name](t), tickets.ErrInvalidPrincipal, name)
		default:
			assert.NoError(t, m2[name](t), name)
		}
	}
	after, err := r.store.List(t.Context(), &tickets.Query{WithComments: true})
	require.NoError(t, err)
	assert.Equal(t, before, after)

	for name, f := range calls(r.raw(t, "Bearer "+r.secret(t, "m1")), agent, "w") {
		switch name {
		case "AssignTicket", "ClaimTicket", "ReleaseTicket", "EnsureWorkflow", "ImportWorkflow":
			assert.ErrorIs(t, f(t), tickets.ErrUserOnly, name)
		default:
			assert.NoError(t, f(t), "%s where the claim is", name)
		}
	}
}

func TestTwoMachinesClaimAtOnce(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	machines := []ident.MachineID{"m1", "m2"}
	for range 20 {
		tk, err := r.store.Create(t.Context(), user, &tickets.NewTicket{Title: "wanted"})
		require.NoError(t, err)
		errs := make([]error, len(machines))
		var ready, wg sync.WaitGroup
		ready.Add(len(machines))
		for i, m := range machines {
			c := r.client(t, m)
			wg.Go(func() {
				ready.Done()
				ready.Wait()
				_, errs[i] = c.Claim(context.Background(), user, tk.ID, &tickets.Machine{ID: m})
			})
		}
		wg.Wait()
		winner := 0
		if errs[0] != nil {
			winner = 1
		}
		require.NoError(t, errs[winner])
		require.ErrorIs(t, errs[1-winner], tickets.ErrClaimed)
		got, err := r.store.Get(t.Context(), tk.ID)
		require.NoError(t, err)
		assert.Equal(t, machines[winner], got.ClaimedBy)
	}
}

func TestWritesNeedARequestID(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.raw(t, "Bearer "+r.secret(t, "m1"))
	for _, id := range []string{"", strings.Repeat("x", 129)} {
		_, err := c.CommentOnTicket(t.Context(), &pb.CommentOnTicketRequest{RequestId: id, By: &pb.Principal{}, Id: "2", Body: "x"})
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
}

// A write made again under its request id is one write; anything else under
// it is refused.
func TestAWriteSentAgain(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.client(t, "m1")
	ctx := tickets.WithRequestID(t.Context(), "once")
	first, err := c.Comment(ctx, user, "2", "hello")
	require.NoError(t, err)
	r.restart(t)
	again, err := c.Comment(ctx, user, "2", "hello")
	require.NoError(t, err)
	assert.Equal(t, first, again)
	_, err = c.Comment(ctx, user, "2", "goodbye")
	require.ErrorIs(t, err, tickets.ErrRequestReused)
	_, err = c.Create(ctx, user, &tickets.NewTicket{Title: "hello"})
	require.ErrorIs(t, err, tickets.ErrRequestReused)
	got, err := c.Get(t.Context(), "2")
	require.NoError(t, err)
	assert.Len(t, got.Comments, 1)
}

func TestAFeedResumesAcrossAServerRestart(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.client(t, "m1")
	require.NoError(t, c.Start(t.Context(), ""))
	var got []string
	take := func(n int) {
		for range n {
			ev := <-c.Events()
			got = append(got, string(ev.Ticket)+" "+string(ev.Kind))
		}
	}
	take(2) // of five: the rest are on their way, or not yet sent
	r.stop()
	// Written while nobody serves, as if just before a crash.
	r.start(t, strings.TrimPrefix(r.url, "http://"))
	_, err := r.store.Comment(t.Context(), user, "1", "while it was away")
	require.NoError(t, err)
	take(4)
	assert.Equal(t, []string{"1 created", "2 created", "3 created", "2 workflow", "1 workflow", "1 commented"}, got)
	require.NoError(t, c.Handled(t.Context(), ""))
}

// A revoked token's feed ends, and not only once there is news.
func TestRevokingATokenEndsItsFeed(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	r.stop()
	fake := clock.NewFake(time.Now())
	r.clock = fake
	r.start(t, "127.0.0.1:0")
	c := r.raw(t, "Bearer "+r.secret(t, "m1"))
	s, err := c.FollowEvents(t.Context(), &pb.FollowEventsRequest{})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	next := func() *pb.FollowEventsResponse {
		m, err := s.Receive()
		require.NoError(t, err)
		return m
	}
	assert.Equal(t, int32(15), next().GetHeartbeat().GetEverySeconds())
	for range 5 {
		assert.NotNil(t, next().GetEvent())
	}
	fake.BlockUntil(3) // the feed's wait, its token's next look and the pruning's
	fake.Advance(15 * time.Second)
	assert.NotNil(t, next().GetHeartbeat(), "a quiet feed says it is there")

	require.NoError(t, r.store.RevokeToken(t.Context(), 1))
	// No BlockUntil: the last look at the token may still be under way, and
	// end the feed itself.
	fake.Advance(15 * time.Second)
	for err == nil {
		_, err = s.Receive()
	}
	require.ErrorIs(t, err, api.ErrUnauthenticated)
}

func TestAnUnknownFieldIsRefused(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.raw(t, "Bearer "+r.secret(t, "m1"))
	field99 := []byte{0x98, 0x06, 0x01}
	get := &pb.GetTicketRequest{Id: "1"}
	get.ProtoReflect().SetUnknown(field99)
	_, err := c.GetTicket(t.Context(), get)
	require.ErrorIs(t, err, api.ErrUnsupported)
	require.ErrorContains(t, err, "field number 99 of sloptickets.v1.GetTicketRequest")
	follow := &pb.FollowEventsRequest{}
	follow.ProtoReflect().SetUnknown(field99)
	s, err := c.FollowEvents(t.Context(), follow)
	require.NoError(t, err)
	_, err = s.Receive()
	require.ErrorIs(t, err, api.ErrUnsupported)

	json := pb.NewTicketingServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, r.url, connecthttp.WithProtoJSON())))
	_, err = json.WhoAmI(t.Context(), &pb.WhoAmIRequest{})
	require.ErrorContains(t, err, "415", "JSON would drop such a field unseen")
}

// Builds on Connect v1 know an error by this schema's own detail alone.
func TestErrorsCarryTheDetailOlderBuildsRead(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	get := func(authorization string, m *pb.GetTicketRequest) string {
		ctx, info := connect.NewClientContext(t.Context())
		info.RequestHeader().Set("Authorization", authorization)
		_, err := pb.NewTicketingServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, r.url))).GetTicket(ctx, m)
		said := (*connect.Error)(nil)
		require.ErrorAs(t, err, &said)
		for _, d := range said.Details() {
			m, err := connectproto.UnmarshalErrorDetail(d)
			require.NoError(t, err)
			if detail, ok := m.(*pb.ErrorDetail); ok {
				assert.NotEmpty(t, detail.RequestId)
				return detail.Code
			}
		}
		return ""
	}
	token := "Bearer " + r.secret(t, "m1")
	assert.Equal(t, "unauthenticated", get("", &pb.GetTicketRequest{}))
	assert.Equal(t, "not_found", get(token, &pb.GetTicketRequest{Id: "99"}))
	unknown := &pb.GetTicketRequest{}
	unknown.ProtoReflect().SetUnknown([]byte{0x98, 0x06, 0x01})
	assert.Equal(t, "unsupported", get(token, unknown))
	require.NoError(t, r.store.Close())
	assert.Equal(t, "internal", get(token, &pb.GetTicketRequest{Id: "1"}))
}

// The server's own trouble is told as such, without its detail.
func TestAServerFailureIsNotARefusal(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.client(t, "m1")
	_, err := c.WhoAmI(t.Context())
	require.NoError(t, err)
	require.NoError(t, r.store.Close())
	_, err = c.Get(t.Context(), "1")
	require.ErrorIs(t, err, api.ErrInternal)
	assert.NotContains(t, err.Error(), "sql")
}

func TestHealthAnswersThisHostAlone(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	get := func() int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, r.url+"/healthz", nil)
		require.NoError(t, err)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = res.Body.Close()
		return res.StatusCode
	}
	assert.Equal(t, http.StatusOK, get())
	require.NoError(t, r.store.Close())
	assert.Equal(t, http.StatusServiceUnavailable, get(), "it can't read its database")

	s, err := server.New(&server.Options{Store: r.store, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	require.NoError(t, err)
	for _, from := range []string{"100.64.0.9:5", "192.168.1.2:5", "nonsense"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.RemoteAddr = from
		s.ServeHTTP(w, req)
		assert.Equal(t, http.StatusNotFound, w.Code, from)
	}
}

func TestListenRefusesAnyOtherAddress(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"0.0.0.0:0", "[::]:0", ":0", "192.168.1.2:0", "localhost:0"} {
		_, err := server.Listen(t.Context(), bad)
		require.ErrorContains(t, err, "refusing to listen", bad)
	}
}

// A page is bounded whatever it is asked for.
func TestPagesAreBounded(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	for range api.MaxPage {
		_, err := r.store.Create(t.Context(), user, &tickets.NewTicket{Title: "x"})
		require.NoError(t, err)
	}
	c := r.client(t, "m1")
	for _, limit := range []int{0, 5000} {
		page, err := c.List(t.Context(), &tickets.Query{Limit: limit})
		require.NoError(t, err)
		assert.Len(t, page.Tickets, api.MaxPage)
		assert.NotEmpty(t, page.Next)
	}
	all, err := tickets.ListAll(t.Context(), c, nil)
	require.NoError(t, err)
	assert.Len(t, all, api.MaxPage+3)
	_, err = c.List(t.Context(), &tickets.Query{Limit: -1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
}

func TestTheClientsExtraCalls(t *testing.T) {
	t.Parallel()
	r := withTickets(t)
	c := r.client(t, "m2")
	who, err := c.WhoAmI(t.Context())
	require.NoError(t, err)
	assert.Equal(t, tickets.UserID("aaron"), who.User)
	assert.Equal(t, ident.MachineID("m2"), who.Machine)
	_, err = c.AssignVersion(t.Context(), user, "2", "aaron", "stale")
	require.ErrorIs(t, err, tickets.ErrVersionChanged)
	for _, id := range []ident.TicketID{"2", "3"} {
		inProgress := tickets.StatusInProgress
		_, err := c.Update(t.Context(), user, id, &tickets.TicketChange{Status: &inProgress})
		require.NoError(t, err)
	}
	doneStatus := tickets.StatusDone
	_, err = c.Update(t.Context(), user, "3", &tickets.TicketChange{Status: &doneStatus})
	require.NoError(t, err)
	done, err := c.RecentlyDone(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, done, 1)
	assert.Equal(t, ident.TicketID("3"), done[0].ID)
	assert.False(t, errors.Is(err, tickets.ErrUnreachable))
}
