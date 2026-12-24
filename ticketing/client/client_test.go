package client_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/web/rpc"
	rpcv1 "github.com/lowaa/go-server-kit/web/rpc/gen/serverkit/rpc/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var user = ident.UserPrincipal()

// answers is a server that gives every unary call the answer it was told
// to, and keeps what it was sent.
type answers struct {
	t *testing.T

	mu     sync.Mutex
	answer proto.Message
	err    error
	method string
	sent   proto.Message
	token  string
}

func (a *answers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.method, a.token = path.Base(r.URL.Path), r.Header.Get("Authorization")
	md := pb.File_sloptickets_v1_tickets_proto.Services().Get(0).Methods().ByName(protoreflect.Name(a.method))
	mt, err := protoregistry.GlobalTypes.FindMessageByName(md.Input().FullName())
	assert.NoError(a.t, err)
	a.sent = mt.New().Interface()
	body, err := io.ReadAll(r.Body)
	assert.NoError(a.t, err)
	assert.NoError(a.t, proto.Unmarshal(body, a.sent))
	if a.err != nil {
		assert.NoError(a.t, connecthttp.NewErrorWriter().Write(w, r, a.err))
		return
	}
	out, err := proto.Marshal(a.answer)
	assert.NoError(a.t, err)
	w.Header().Set("Content-Type", "application/proto")
	_, _ = w.Write(out)
}

func serve(t *testing.T) (*answers, string) {
	t.Helper()
	a := &answers{t: t}
	s := httptest.NewServer(a)
	t.Cleanup(s.Close)
	return a, s.URL
}

func newClient(t *testing.T, url string, clk clock.Clock) *client.Client {
	t.Helper()
	c, err := client.New(&client.Options{
		URL: url, Token: func() (string, error) { return "secret", nil }, Logger: slog.New(slog.DiscardHandler), Clock: clk,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Every call sends what it was given, and gives back what it was sent.
func TestCallsCarryTheirArguments(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	c := newClient(t, url, clock.Real{})
	ctx := tickets.WithRequestID(t.Context(), "r1")
	by, me := ident.AgentPrincipal("builder", "7"), &pb.Principal{Agent: "builder", Ticket: "7"}
	ticket := &pb.Ticket{Id: "7", Title: "x"}
	title, version := "new", "v"
	wf := &tickets.Workflow{Ticket: "7", Stage: tickets.StageDevReady,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Dev: "builder"}}
	change := &tickets.WorkflowChange{
		Event: tickets.WorkflowStartWork{WorkflowEventBase: tickets.WorkflowEventBase{
			Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "builder"},
		}},
		Message: &tickets.NewWorkflowMessage{Kind: "handover", Body: "go"},
	}
	isTicket := func(got any) { assert.Equal(t, ident.TicketID("7"), got.(*tickets.Ticket).ID) }
	for _, tc := range []struct {
		method string
		answer proto.Message
		call   func() (any, error)
		sent   proto.Message
		check  func(any)
	}{
		{
			"WhoAmI", &pb.WhoAmIResponse{User: "aaron", Machine: "m1"},
			func() (any, error) { return c.WhoAmI(ctx) }, &pb.WhoAmIRequest{},
			func(got any) { assert.Equal(t, &client.Identity{User: "aaron", Machine: "m1"}, got) },
		},
		{
			"WhoAmI", &pb.WhoAmIResponse{User: "aaron", Machine: "m1", StoreId: "s0a1b2c3d4e"},
			func() (any, error) { return c.StoreOf(ctx, "7") }, &pb.WhoAmIRequest{},
			func(got any) { assert.Equal(t, ident.StoreID("s0a1b2c3d4e"), got) },
		},
		{
			"GetTicket", &pb.GetTicketResponse{Ticket: ticket},
			func() (any, error) { return c.Get(ctx, "7") }, &pb.GetTicketRequest{Id: "7"}, isTicket,
		},
		{
			"ListTickets", &pb.ListTicketsResponse{Tickets: []*pb.Ticket{ticket}, Next: "n"},
			func() (any, error) { return c.List(ctx, &tickets.Query{Limit: 4, After: "p"}) }, &pb.ListTicketsRequest{Limit: 4, After: "p"},
			func(got any) {
				assert.Len(t, got.(*tickets.TicketPage).Tickets, 1)
				assert.Equal(t, tickets.PageToken("n"), got.(*tickets.TicketPage).Next)
			},
		},
		{
			"ListRecentlyDone", &pb.ListRecentlyDoneResponse{Tickets: []*pb.Ticket{ticket}},
			func() (any, error) { return c.RecentlyDone(ctx, 1<<40) }, &pb.ListRecentlyDoneRequest{Limit: api.MaxPage},
			func(got any) { assert.Len(t, got, 1) },
		},
		{
			"CountOutstandingAgentCreated", &pb.CountOutstandingAgentCreatedResponse{Count: 3},
			func() (any, error) { return c.CountOutstandingAgentCreated(ctx) }, &pb.CountOutstandingAgentCreatedRequest{},
			func(got any) { assert.Equal(t, 3, got) },
		},
		{
			"GetBlockers", &pb.GetBlockersResponse{BlockedBy: []*pb.BlockerEdge{{Ticket: &pb.TicketRef{Id: "8"}}}},
			func() (any, error) { return c.Blockers(ctx, "7") }, &pb.GetBlockersRequest{Ticket: "7"},
			func(got any) { assert.Equal(t, ident.TicketID("8"), got.(*tickets.BlockerSet).BlockedBy[0].Ticket.ID) },
		},
		{
			"CreateTicket", &pb.CreateTicketResponse{Ticket: ticket},
			func() (any, error) { return c.Create(ctx, by, &tickets.NewTicket{Title: "x"}) },
			&pb.CreateTicketRequest{RequestId: "r1", By: me, Title: "x", Agent: &pb.AgentSpec{}}, isTicket,
		},
		{
			"UpdateTicket", &pb.UpdateTicketResponse{Ticket: ticket},
			func() (any, error) {
				return c.Update(ctx, by, "7", &tickets.TicketChange{Title: &title, IfVersion: &version})
			},
			&pb.UpdateTicketRequest{RequestId: "r1", By: me, Id: "7", Title: &title, IfVersion: &version}, isTicket,
		},
		{
			"AssignTicket", &pb.AssignTicketResponse{Ticket: ticket},
			func() (any, error) { return c.Assign(ctx, user, "7", "bo") },
			&pb.AssignTicketRequest{RequestId: "r1", By: &pb.Principal{}, Id: "7", Assignee: "bo"}, isTicket,
		},
		{
			"AssignTicket", &pb.AssignTicketResponse{Ticket: ticket},
			func() (any, error) { return c.AssignVersion(ctx, user, "7", "bo", "v") },
			&pb.AssignTicketRequest{RequestId: "r1", By: &pb.Principal{}, Id: "7", Assignee: "bo", IfVersion: "v"}, isTicket,
		},
		{
			"CommentOnTicket", &pb.CommentOnTicketResponse{Comment: &pb.Comment{Id: "c", Body: "hi"}},
			func() (any, error) { return c.Comment(ctx, by, "7", "hi") },
			&pb.CommentOnTicketRequest{RequestId: "r1", By: me, Id: "7", Body: "hi"},
			func(got any) { assert.Equal(t, "hi", got.(*tickets.Comment).Body) },
		},
		{
			"AddBlocker", &pb.AddBlockerResponse{Ticket: ticket, Changed: true},
			func() (any, error) { return c.AddBlocker(ctx, by, "7", "8") },
			&pb.AddBlockerRequest{RequestId: "r1", By: me, Ticket: "7", Blocker: "8"},
			func(got any) { assert.True(t, got.(*tickets.BlockerChange).Changed) },
		},
		{
			"RemoveBlocker", &pb.RemoveBlockerResponse{Ticket: ticket},
			func() (any, error) { return c.RemoveBlocker(ctx, by, "7", "8") },
			&pb.RemoveBlockerRequest{RequestId: "r1", By: me, Ticket: "7", Blocker: "8"},
			func(got any) { assert.False(t, got.(*tickets.BlockerChange).Changed) },
		},
		{
			"ClaimTicket", &pb.ClaimTicketResponse{Ticket: ticket},
			func() (any, error) {
				return c.Claim(ctx, user, "7", &tickets.Machine{ID: "m1", Provides: []string{"gpu"}})
			},
			&pb.ClaimTicketRequest{By: &pb.Principal{}, Id: "7", Machine: "m1", Provides: []string{"gpu"}}, isTicket,
		},
		{
			"ReleaseTicket", &pb.ReleaseTicketResponse{Ticket: ticket},
			func() (any, error) { return c.Release(ctx, user, "7", "m1") },
			&pb.ReleaseTicketRequest{By: &pb.Principal{}, Id: "7", Machine: "m1"}, isTicket,
		},
		{
			"GetWorkflow", &pb.GetWorkflowResponse{Workflow: &pb.Workflow{Ticket: "7", Stage: string(tickets.StageDevReady)}},
			func() (any, error) { return c.GetWorkflow(ctx, "7") }, &pb.GetWorkflowRequest{Ticket: "7"},
			func(got any) {
				assert.Equal(t, ident.TicketID("7"), got.(*tickets.Workflow).Ticket)
				assert.Equal(t, tickets.StageDevReady, got.(*tickets.Workflow).Stage)
			},
		},
		{
			"ListWorkflows", &pb.ListWorkflowsResponse{Workflows: []*pb.Workflow{{Ticket: "7", Stage: string(tickets.StageDevReady)}}},
			func() (any, error) { return c.ListWorkflows(ctx, false) }, &pb.ListWorkflowsRequest{},
			func(got any) {
				rows := got.([]*tickets.Workflow)
				require.Len(t, rows, 1)
				assert.Equal(t, ident.TicketID("7"), rows[0].Ticket)
				assert.Equal(t, tickets.StageDevReady, rows[0].Stage)
			},
		},
		{
			"EnsureWorkflow", &pb.EnsureWorkflowResponse{Workflow: &pb.Workflow{Ticket: "7", Stage: string(tickets.StageDevReady)}},
			func() (any, error) {
				return c.EnsureWorkflow(ctx, by, wf)
			},
			&pb.EnsureWorkflowRequest{RequestId: "r1", By: me, Workflow: api.EncodeWorkflow(wf)},
			func(got any) { assert.Equal(t, ident.TicketID("7"), got.(*tickets.Workflow).Ticket) },
		},
		{
			"ImportWorkflow", &pb.ImportWorkflowResponse{Workflow: &pb.Workflow{Ticket: "7", Stage: string(tickets.StageReviewing)}},
			func() (any, error) {
				return c.ImportWorkflow(ctx, by, wf)
			},
			&pb.ImportWorkflowRequest{RequestId: "r1", By: me, Workflow: api.EncodeWorkflow(wf)},
			func(got any) { assert.Equal(t, ident.TicketID("7"), got.(*tickets.Workflow).Ticket) },
		},
		{
			"ChangeWorkflow", &pb.ChangeWorkflowResponse{Result: &pb.WorkflowResult{
				Workflow: &pb.Workflow{Ticket: "7", Stage: string(tickets.StageDevWorking)},
				Effects:  []string{string(tickets.EffectStopLiveAgents)},
			}},
			func() (any, error) {
				return c.ChangeWorkflow(ctx, by, "7", change)
			},
			&pb.ChangeWorkflowRequest{RequestId: "r1", By: me, Ticket: "7", Change: api.EncodeWorkflowChange(change)},
			func(got any) {
				assert.Equal(t, tickets.StageDevWorking, got.(*tickets.WorkflowResult).Workflow.Stage)
				assert.Equal(t, []tickets.Effect{tickets.EffectStopLiveAgents}, got.(*tickets.WorkflowResult).Effects)
			},
		},
		{
			"RecordWorkflowProgress", &pb.RecordWorkflowProgressResponse{Workflow: &pb.Workflow{
				Ticket: "7", DeliveredMessageId: 4, AppliedEffects: []string{"e"},
			}},
			func() (any, error) {
				return c.RecordWorkflowProgress(ctx, by, "7", "m1", &tickets.WorkflowProgress{
					DeliveredMessageID: 4, AppliedEffects: []string{"e"},
				})
			},
			&pb.RecordWorkflowProgressRequest{RequestId: "r1", By: me, Ticket: "7", DeliveredMessageId: 4, AppliedEffects: []string{"e"}},
			func(got any) {
				assert.Equal(t, int64(4), got.(*tickets.Workflow).DeliveredMessageID)
				assert.Equal(t, []string{"e"}, got.(*tickets.Workflow).AppliedEffects)
			},
		},
		{
			"AckEvents", &pb.AckEventsResponse{},
			func() (any, error) { return nil, c.Handled(ctx, "9") }, &pb.AckEventsRequest{UpTo: "9"}, func(any) {},
		},
	} {
		a.answer, a.err = tc.answer, nil
		got, err := tc.call()
		require.NoError(t, err, tc.method)
		assert.Equal(t, tc.method, a.method)
		assert.Equal(t, "Bearer secret", a.token)
		assert.True(t, proto.Equal(tc.sent, a.sent), "%s was sent %v", tc.method, a.sent)
		tc.check(got)

		a.err = api.Refuse(tickets.ErrNotFound, "ref")
		_, err = tc.call()
		require.ErrorIs(t, err, tickets.ErrNotFound, tc.method)
	}
}

func TestRecordWorkflowProgressRefusesBadInput(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	c := newClient(t, url, clock.Real{})
	ctx := t.Context()
	_, err := c.RecordWorkflowProgress(ctx, user, "7", "m1", nil)
	require.ErrorIs(t, err, tickets.ErrInvalid)
	_, err = c.RecordWorkflowProgress(ctx, user, "7", "", &tickets.WorkflowProgress{DeliveredMessageID: 1})
	require.ErrorIs(t, err, tickets.ErrInvalid)
	assert.Empty(t, a.method, "bad input never reaches the server")
}

func TestAWriteNamesItself(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	c := newClient(t, url, clock.Real{})
	a.answer = &pb.CommentOnTicketResponse{Comment: &pb.Comment{}}
	seen := map[string]bool{}
	for range 2 {
		_, err := c.Comment(t.Context(), user, "1", "x")
		require.NoError(t, err)
		seen[a.sent.(*pb.CommentOnTicketRequest).RequestId] = true
	}
	assert.Len(t, seen, 2)
	assert.NotContains(t, seen, "")
}

func TestNewRefusesABadConfiguration(t *testing.T) {
	t.Parallel()
	good := client.Options{
		URL: "http://127.0.0.1:1", Token: func() (string, error) { return "", nil }, Logger: slog.Default(), Clock: clock.Real{},
	}
	for _, url := range []string{"", "127.0.0.1:1", "ftp://127.0.0.1", "http://", "http://me:pw@127.0.0.1", "http://%zz"} {
		o := good
		o.URL = url
		_, err := client.New(&o)
		require.ErrorIs(t, err, client.ErrAddress, url)
	}
	_, err := client.New(&client.Options{URL: good.URL})
	require.ErrorContains(t, err, "needs Token")
}

// The token isn't sent in the clear to anywhere it could be read on the way.
func TestPlainHTTPGoesNoFurtherThanItMay(t *testing.T) {
	t.Parallel()
	c := newClient(t, "http://192.0.2.1:80", clock.Real{})
	_, err := c.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, client.ErrAddress)
	require.NotErrorIs(t, err, tickets.ErrOutcomeUnknown)
	require.ErrorIs(t, c.Start(t.Context(), ""), client.ErrAddress)

	// Over https any address will do: this one just isn't a server.
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())
	_, err = newClient(t, "https://"+l.Addr().String(), clock.Real{}).Get(t.Context(), "1")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
}

func TestARedirectDoesNotTakeTheToken(t *testing.T) {
	t.Parallel()
	a, elsewhere := serve(t)
	s := httptest.NewServer(http.RedirectHandler(elsewhere, http.StatusTemporaryRedirect))
	t.Cleanup(s.Close)
	_, err := newClient(t, s.URL, clock.Real{}).Get(t.Context(), "1")
	require.Error(t, err)
	assert.Empty(t, a.token)
}

func TestATokenThatCannotBeRead(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	gone := errors.New("no such file")
	c, err := client.New(&client.Options{
		URL: url, Token: func() (string, error) { return "", gone }, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()
	_, err = c.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, gone)
	require.NotErrorIs(t, err, tickets.ErrOutcomeUnknown)
	require.NotErrorIs(t, err, tickets.ErrUnreachable)
	assert.Empty(t, a.method)
}

// Without an answer, a write may have landed, unless it never left.
func TestNoAnswer(t *testing.T) {
	t.Parallel()
	hangUp := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	c := newClient(t, hangUp.URL, clock.Real{})
	_, err := c.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, tickets.ErrOutcomeUnknown)
	_, err = c.Get(t.Context(), "1")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	hangUp.Close()
	_, err = c.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	require.NotErrorIs(t, err, tickets.ErrOutcomeUnknown)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.Get(ctx, "1")
	require.ErrorIs(t, err, context.Canceled)
}

// What the kit's own errors say of a call: that it is over, or only that
// nobody knows.
func TestTheServersWordOnACallItDidNotFinish(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	c := newClient(t, url, clock.Real{})
	say := func(name string, code connect.Code) {
		d, err := connectproto.NewErrorDetail(&rpcv1.ErrorDetail{Code: name})
		require.NoError(t, err)
		a.err = connect.NewError(code, name).WithDetail(d)
	}
	for name, code := range map[string]connect.Code{
		"timeout": connect.CodeDeadlineExceeded, "canceled": connect.CodeCanceled, "stopping": connect.CodeUnavailable,
	} {
		say(name, code)
		_, err := c.Comment(t.Context(), user, "1", "x")
		require.ErrorIs(t, err, tickets.ErrOutcomeUnknown, name)
		_, err = c.Get(t.Context(), "1")
		require.ErrorIs(t, err, tickets.ErrUnreachable, name)
	}
	say("too_large", connect.CodeResourceExhausted)
	_, err := c.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, rpc.ErrTooLarge)
	require.NotErrorIs(t, err, tickets.ErrUnreachable, "sent again it would be too large again")

	a.err = connect.NewError(connect.CodeUnimplemented, "no such method")
	_, err = c.Get(t.Context(), "1")
	require.ErrorIs(t, err, api.ErrUnsupported)
}

// A page of long tickets is larger than Connect takes by default.
func TestALargeAnswer(t *testing.T) {
	t.Parallel()
	a, url := serve(t)
	a.answer = &pb.ListTicketsResponse{Tickets: []*pb.Ticket{{Body: strings.Repeat("x", 5<<20)}}}
	page, err := newClient(t, url, clock.Real{}).List(t.Context(), nil)
	require.NoError(t, err)
	assert.Len(t, page.Tickets[0].Body, 5<<20)
}
