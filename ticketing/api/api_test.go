package api_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// filled is a T with every field set to something of its own, so that a
// conversion that drops or swaps one shows.
func filled[T any](t *testing.T) *T {
	t.Helper()
	v, n := new(T), 0
	fill(t, reflect.ValueOf(v).Elem(), &n)
	return v
}

func fill(t *testing.T, v reflect.Value, n *int) {
	t.Helper()
	*n++
	switch v.Interface().(type) {
	case ident.Principal:
		v.Set(reflect.ValueOf(ident.AgentPrincipal(ident.AgentID(fmt.Sprint("agent-", *n)), "7")))
		return
	case time.Time:
		v.Set(reflect.ValueOf(time.Unix(int64(*n), 5).UTC()))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprint("s", *n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(int64(*n))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), n)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		fill(t, v.Index(0), n)
		fill(t, v.Index(1), n)
	case reflect.Struct:
		for i := range v.NumField() {
			fill(t, v.Field(i), n)
		}
	default:
		t.Fatalf("can't fill a %s", v.Type())
	}
}

// sent is m as the other end reads it.
func sent[M proto.Message](t *testing.T, m M) M {
	t.Helper()
	b, err := proto.Marshal(m)
	require.NoError(t, err)
	out, ok := m.ProtoReflect().New().Interface().(M)
	require.True(t, ok)
	require.NoError(t, proto.Unmarshal(b, out))
	return out
}

// Everything in the contract's types crosses the wire. A field added to one
// and not to the schema fails here.
func TestEveryFieldComesBack(t *testing.T) {
	t.Parallel()
	ticket := filled[tickets.Ticket](t)
	assert.Equal(t, ticket, api.DecodeTicket(sent(t, api.EncodeTicket(ticket))))
	page := &pb.ListTicketsResponse{Tickets: api.EncodeTickets([]*tickets.Ticket{ticket})}
	assert.Equal(t, []*tickets.Ticket{ticket}, api.DecodeTickets(sent(t, page).Tickets))
	comment := filled[tickets.Comment](t)
	assert.Equal(t, comment, api.DecodeComment(sent(t, api.EncodeComment(comment))))
	query := filled[tickets.Query](t)
	assert.Equal(t, query, api.DecodeQuery(sent(t, api.EncodeQuery(query))))
	nt := filled[tickets.NewTicket](t)
	assert.Equal(t, nt, api.DecodeNew(sent(t, api.EncodeNew(nt))))
	change := filled[tickets.TicketChange](t)
	// ParentTicket and InWorkflow are set in-process by slop-bot from its
	// workflow rows, never carried on the wire: untrusted callers must not
	// be able to claim a parent relation to close tickets they don't own.
	change.ParentTicket, change.InWorkflow = "", false
	assert.Equal(t, change, api.DecodeChange(sent(t, api.EncodeChange(change))))
	assert.Empty(t, api.DecodeChange(sent(t, api.EncodeChange(&tickets.TicketChange{ParentTicket: "7"}))).ParentTicket, "a parent relation is not a wire field")
	event := filled[tickets.TicketEvent](t)
	assert.Equal(t, event, api.DecodeEvent(sent(t, api.EncodeEvent(event))))
	set := filled[tickets.BlockerSet](t)
	out := sent(t, &pb.GetBlockersResponse{BlockedBy: api.EncodeEdges(set.BlockedBy), Blocks: api.EncodeEdges(set.Blocks)})
	assert.Equal(t, set, &tickets.BlockerSet{BlockedBy: api.DecodeEdges(out.BlockedBy), Blocks: api.DecodeEdges(out.Blocks)})
}

// Workflow types and every event cross the wire too.
func TestWorkflowTypesComeBack(t *testing.T) {
	t.Parallel()
	base := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorAgent, Agent: "a1"}}
	events := []tickets.WorkflowEvent{
		tickets.WorkflowStartWork{WorkflowEventBase: base},
		tickets.WorkflowSubmit{WorkflowEventBase: base,
			PRs: []tickets.PullRequest{{ID: "pr1", Head: "h1"}}, NoPRReason: "none", ReportedPR: true, CommitsOnBranch: true},
		tickets.WorkflowReviewerStart{WorkflowEventBase: base},
		tickets.WorkflowApprove{WorkflowEventBase: base, Reviewed: map[string]string{"pr1": "h1"}},
		tickets.WorkflowRequestChanges{WorkflowEventBase: base, Reason: "fix"},
		tickets.WorkflowMarkDone{WorkflowEventBase: base, Reason: "done"},
		tickets.WorkflowCancel{WorkflowEventBase: base, WithChildren: true},
		tickets.WorkflowReopen{WorkflowEventBase: base},
		tickets.WorkflowPRMerged{WorkflowEventBase: base, PR: "pr1", Head: "h1"},
		tickets.WorkflowPRHeadMoved{WorkflowEventBase: base, PR: "pr1", Head: "h2"},
		tickets.WorkflowPRClosed{WorkflowEventBase: base, PR: "pr1"},
		tickets.WorkflowAppoint{WorkflowEventBase: base, Role: tickets.RoleReviewer, Agent: "rev1"},
	}
	for _, ev := range events {
		got := api.DecodeWorkflowEvent(sent(t, api.EncodeWorkflowEvent(ev)))
		assert.Equal(t, ev, got)
	}
	assert.Nil(t, api.EncodeWorkflowEvent(nil))
	assert.Nil(t, api.DecodeWorkflowEvent(nil))
	assert.Nil(t, api.DecodeWorkflowEvent(&pb.WorkflowEvent{Kind: "not_an_event"}))
	at := time.Unix(1700000000, 0).UTC()
	wf := &tickets.Workflow{
		Ticket: "7", Stage: tickets.StageReviewing,
		Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask, Lead: "lead", Dev: "dev", Reviewer: "rev",
			Workers: []ident.AgentID{"dev", "lead"}, EverStarted: true,
			PRs:      []tickets.PullRequest{{ID: "pr1", Head: "h1", Merged: true, MergedHead: "mh", Closed: true}},
			Approved: map[string]string{"pr1": "h1"}, NoPR: true, NoPRReason: "because",
			MergedWithoutReview: true, OpenChildren: []ident.TicketID{"9"}},
		Parent: "1", Epic: "2",
		Messages: []tickets.WorkflowMessage{{ID: 5, Ticket: "7", Kind: "handover", Body: "hi",
			Stage: tickets.StageReviewing, Event: tickets.WorkflowEventApprove, CreatedAt: at}},
		CreatedAt: at, UpdatedAt: at,
	}
	assert.Equal(t, wf, api.DecodeWorkflow(sent(t, api.EncodeWorkflow(wf))))
	res := &tickets.WorkflowResult{Workflow: wf, Effects: []tickets.Effect{tickets.EffectStopLiveAgents, tickets.EffectCancelChildren}}
	assert.Equal(t, res, api.DecodeWorkflowResult(sent(t, api.EncodeWorkflowResult(res))))
	ch := &tickets.WorkflowChange{Event: events[0], Message: &tickets.NewWorkflowMessage{Kind: "handover", Body: "go"}}
	assert.Equal(t, ch, api.DecodeWorkflowChange(sent(t, api.EncodeWorkflowChange(ch))))
	assert.Nil(t, api.EncodeWorkflow(nil))
	assert.Nil(t, api.DecodeWorkflow(nil))
	assert.Nil(t, api.EncodeWorkflowChange(nil))
	assert.Nil(t, api.DecodeWorkflowChange(nil).Event)
	assert.Nil(t, api.EncodeWorkflowResult(nil))
	assert.Nil(t, api.DecodeWorkflowResult(nil))
	assert.Nil(t, api.EncodeWorkflowMessage(nil))
	assert.Nil(t, api.DecodeWorkflowMessage(nil))
	assert.Equal(t, tickets.Actor{}, api.DecodeWorkflowActor(nil))
	assert.Equal(t, "", api.EncodeWorkflowActor(tickets.Actor{Kind: tickets.ActorUnknown}).Kind)
	assert.Equal(t, "user", api.EncodeWorkflowActor(tickets.Actor{Kind: tickets.ActorUser}).Kind)
	assert.Equal(t, "agent", api.EncodeWorkflowActor(tickets.Actor{Kind: tickets.ActorAgent}).Kind)
	assert.Equal(t, "system", api.EncodeWorkflowActor(tickets.Actor{Kind: tickets.ActorSystem}).Kind)
	assert.Equal(t, tickets.ActorUnknown, api.DecodeWorkflowActor(&pb.WorkflowActor{Kind: "nope"}).Kind)
	assert.Equal(t, tickets.ActorUser, api.DecodeWorkflowActor(&pb.WorkflowActor{Kind: "user"}).Kind)
	assert.Equal(t, tickets.ActorAgent, api.DecodeWorkflowActor(&pb.WorkflowActor{Kind: "agent"}).Kind)
	assert.Equal(t, tickets.ActorSystem, api.DecodeWorkflowActor(&pb.WorkflowActor{Kind: "system"}).Kind)
	assert.Nil(t, api.EncodeWorkflowContext(nil))
	assert.Equal(t, tickets.WorkflowCtx{}, api.DecodeWorkflowContext(nil))
	assert.Equal(t, tickets.WorkflowCtx{}, api.DecodeWorkflowContext(&pb.WorkflowContext{}))
}

// A field left alone isn't one set to nothing, and nothing isn't the user.
func TestUnsetStaysUnset(t *testing.T) {
	t.Parallel()
	assert.Equal(t, &tickets.TicketChange{}, api.DecodeChange(sent(t, api.EncodeChange(&tickets.TicketChange{}))))
	cleared := &tickets.TicketChange{Body: new(string), AutoMerge: new(bool), Needs: &[]string{}, Repos: &[]string{}, Agent: &tickets.AgentSpec{}}
	got := api.DecodeChange(sent(t, api.EncodeChange(cleared)))
	require.NotNil(t, got.Needs, "an emptied list is a change")
	require.NotNil(t, got.Repos)
	assert.Empty(t, *got.Needs)
	assert.Equal(t, cleared.Body, got.Body)
	assert.Equal(t, cleared.AutoMerge, got.AutoMerge)
	assert.Equal(t, cleared.Agent, got.Agent)
	assert.Equal(t, &tickets.Query{}, api.DecodeQuery(sent(t, api.EncodeQuery(nil))))
	assert.Equal(t, -1, api.DecodeQuery(api.EncodeQuery(&tickets.Query{Limit: -1 << 40})).Limit, "a limit too low stays refused")

	assert.Equal(t, &tickets.Ticket{}, api.DecodeTicket(sent(t, api.EncodeTicket(&tickets.Ticket{}))))
	assert.Equal(t, &tickets.Ticket{}, api.DecodeTicket(nil))
	assert.Equal(t, &tickets.NewTicket{}, api.DecodeNew(&pb.CreateTicketRequest{}))
	assert.NotNil(t, api.DecodeTickets(nil))

	assert.Equal(t, ident.UserPrincipal(), api.DecodePrincipal(sent(t, api.EncodePrincipal(ident.UserPrincipal()))))
	assert.False(t, api.DecodePrincipal(api.EncodePrincipal(ident.Principal{})).Valid())
	assert.False(t, api.DecodePrincipal(nil).Valid())
	assert.False(t, api.DecodePrincipal(&pb.Principal{Agent: "a"}).Valid(), "half an agent is nobody, not the user")
}

// clientSide are the contract's errors that no server answers with: they are
// about the feed's own life, or about getting no answer.
var clientSide = []string{"ErrAlreadyStarted", "ErrStopped", "ErrUnreachable", "ErrOutcomeUnknown"}

// Every error the contract has crosses the wire with a code. One added
// without fails here, by name.
func TestEveryContractErrorHasACode(t *testing.T) {
	t.Parallel()
	declared := map[string]bool{}
	files, err := filepath.Glob("../tickets/*.go")
	require.NoError(t, err)
	for _, f := range files {
		ast.Inspect(parse(t, f), func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok {
				for _, name := range v.Names {
					if strings.HasPrefix(name.Name, "Err") {
						declared[name.Name] = true
					}
				}
			}
			return true
		})
	}
	require.Greater(t, len(declared), 20)
	coded := map[string]bool{}
	for _, name := range clientSide {
		coded[name] = true
	}
	ast.Inspect(parse(t, "errors.go"), func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok && v.Names[0].Name == "codes" {
			ast.Inspect(v, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok && fmt.Sprint(s.X) == "tickets" {
					coded[s.Sel.Name] = true
				}
				return true
			})
		}
		return true
	})
	assert.Equal(t, declared, coded)
}

func parse(t *testing.T, path string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	return f
}

// answering is a caller of a server that answers every call with err.
func answering(t *testing.T, err error) error {
	t.Helper()
	const procedure = "/test.v1.Test/Call"
	s := httptest.NewServer(connect.NewUnaryHandler(procedure, func(context.Context, *connect.Request[pb.WhoAmIRequest]) (*connect.Response[pb.WhoAmIResponse], error) {
		return nil, err
	}))
	defer s.Close()
	_, got := connect.NewClient[pb.WhoAmIRequest, pb.WhoAmIResponse](s.Client(), s.URL+procedure).
		CallUnary(t.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
	require.Error(t, got)
	return got
}

// An error is the same one at the other end, with what it wraps and what it
// doesn't, and in the server's words.
func TestErrorsKeepTheirIdentity(t *testing.T) {
	t.Parallel()
	for _, err := range api.CodedErrors() {
		decoded, answered := api.DecodeError(answering(t, api.EncodeError(fmt.Errorf("ticket 7: %w", err), "r1")))
		require.True(t, answered)
		assert.Equal(t, "ticket 7: "+err.Error(), decoded.Error())
		assert.True(t, api.Refusal(err))
		for _, other := range api.CodedErrors() {
			assert.Equal(t, errors.Is(err, other), errors.Is(decoded, other), "%v as %v", err, other)
		}
	}
}

// What failed inside the server is for its log, not for a caller.
func TestAnInternalErrorKeepsItsDetail(t *testing.T) {
	t.Parallel()
	err := errors.New("disk /secret/path is full")
	assert.False(t, api.Refusal(err))
	decoded, answered := api.DecodeError(answering(t, api.EncodeError(err, "r1")))
	require.True(t, answered)
	require.ErrorIs(t, decoded, api.ErrInternal)
	assert.NotContains(t, decoded.Error(), "secret")
	assert.Contains(t, decoded.Error(), "r1", "the request to look for in the log")
}

func TestErrorsThatAreNotTheServersOwn(t *testing.T) {
	t.Parallel()
	plain := errors.New("no route to host")
	decoded, answered := api.DecodeError(plain)
	assert.False(t, answered)
	assert.Equal(t, plain, decoded)

	_, answered = api.DecodeError(answering(t, connect.NewError(connect.CodeUnavailable, errors.New("bad gateway"))))
	assert.False(t, answered, "something between answered, not the server")

	decoded, answered = api.DecodeError(answering(t, connect.NewError(connect.CodeUnimplemented, errors.New("404"))))
	assert.True(t, answered)
	require.ErrorIs(t, decoded, api.ErrUnsupported, "a method an older server doesn't have")

	newer := connect.NewError(connect.CodeFailedPrecondition, errors.New("frozen"))
	other, err := connect.NewErrorDetail(&pb.Ticket{})
	require.NoError(t, err)
	newer.AddDetail(other) // passed over
	d, err := connect.NewErrorDetail(&pb.ErrorDetail{Code: "from_the_future"})
	require.NoError(t, err)
	newer.AddDetail(d)
	decoded, answered = api.DecodeError(answering(t, newer))
	assert.True(t, answered, "a newer server's refusal is one all the same")
	assert.ErrorContains(t, decoded, "from_the_future: frozen")
}

func TestPlainHTTPOnlyToThisHostOrTailscale(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"127.0.0.1:7420", "127.8.0.1:1", "[::1]:7420", "[::ffff:127.0.0.1]:1", "100.64.0.0:1", "100.127.255.255:1", "[fd7a:115c:a1e0::1]:7420"} {
		assert.NoError(t, api.CheckPlainHTTP(ok), ok)
	}
	for _, bad := range []string{
		"0.0.0.0:7420", "[::]:7420", ":7420", "localhost:7420", "192.168.1.2:7420", "10.0.0.1:1", "100.63.255.255:1", "100.128.0.0:1",
		"[fd7a:115c:a1e1::1]:1", "[::ffff:192.168.1.2]:1", "8.8.8.8:1", "127.0.0.1", "",
	} {
		assert.Error(t, api.CheckPlainHTTP(bad), bad)
	}
}

func TestUnknownFieldsAreFound(t *testing.T) {
	t.Parallel()
	m := &pb.UpdateTicketRequest{Id: "1", Urgent: &pb.UrgentChange{Urgent: true}, Needs: &pb.StringList{Values: []string{"gpu"}}}
	assert.Empty(t, api.UnknownField(m))
	field99 := []byte{0x98, 0x06, 0x01}
	m.Urgent.ProtoReflect().SetUnknown(field99)
	assert.Equal(t, "sloptickets.v1.UrgentChange", api.UnknownField(m))
	m.ProtoReflect().SetUnknown(field99)
	assert.Equal(t, "sloptickets.v1.UpdateTicketRequest", api.UnknownField(m))
}

func TestEveryMethodSaysWhatItDoes(t *testing.T) {
	t.Parallel()
	methods := pb.File_sloptickets_v1_tickets_proto.Services().Get(0).Methods()
	require.Positive(t, methods.Len())
	for i := range methods.Len() {
		assert.NotEqual(t, pb.Access_ACCESS_UNSPECIFIED, api.AccessOf(methods.Get(i)), methods.Get(i).Name())
	}
}

func TestTextIsMadeSendable(t *testing.T) {
	t.Parallel()
	repos := []string{"fine", "b\xff"}
	m := &pb.ListTicketsResponse{Tickets: []*pb.Ticket{{
		Title: "a\xff", Repos: repos, CreatedBy: &pb.Principal{Agent: "c\xff"}, Comments: []*pb.Comment{{Body: "d\xffé"}},
	}}}
	_, err := proto.Marshal(m)
	require.Error(t, err)
	api.ValidText(m)
	got := sent(t, m).Tickets[0]
	assert.Equal(t, "a\uFFFD", got.Title)
	assert.Equal(t, []string{"fine", "b\uFFFD"}, got.Repos)
	assert.Equal(t, "c\uFFFD", got.CreatedBy.Agent)
	assert.Equal(t, "d\uFFFDé", got.Comments[0].Body)
	assert.Equal(t, "b\xff", repos[1], "the caller's own is left alone")

	// A map's keys and values are made sendable too, without touching the
	// caller's own map.
	reviewed := map[string]string{"pr\xff": "head\xff"}
	w := &pb.WorkflowEvent{Kind: "approve", Reviewed: reviewed}
	api.ValidText(w)
	gotW := sent(t, w)
	assert.Equal(t, map[string]string{"pr\uFFFD": "head\uFFFD"}, gotW.Reviewed)
	assert.Equal(t, "head\xff", reviewed["pr\xff"])
}
