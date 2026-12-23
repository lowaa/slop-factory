// Package client is a tickets.TicketingSystem on another host: a
// slop-tickets server, reached over package api. The rules run in the
// server; this only carries calls there and answers back.
//
// A call that gets no answer fails with tickets.ErrUnreachable, or with
// tickets.ErrOutcomeUnknown for a write that may have landed all the same.
// The client doesn't make it again by itself: the caller does, under the
// same request id (tickets.WithRequestID).
package client

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/go-server-kit/clock"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	dialTimeout = 5 * time.Second
	// answerTimeout bounds the wait for an answer to begin.
	answerTimeout = 30 * time.Second
)

// ErrAddress is a server URL the token may not be sent to.
var ErrAddress = errors.New("client: not an address for the ticket server")

// Options configures New.
type Options struct {
	// URL is the server's: https, or http when it is on this host or a
	// Tailscale address (api.CheckPlainHTTP).
	URL string
	// Token reads this machine's token. It is called for every call, so a
	// token can be replaced while the client runs.
	Token func() (string, error)
	// Logger and Clock are required.
	Logger *slog.Logger
	Clock  clock.Clock
}

// Client is the remote system. Close it when done.
type Client struct {
	rpc  pb.TicketingServiceClient
	http *http.Transport
	log  *slog.Logger
	feed *feed
}

var _ tickets.TicketingSystem = (*Client)(nil)

// New is a client of the server at o.URL. It connects as it is used, so it
// may be made while the server is down.
func New(o *Options) (*Client, error) {
	if o.Token == nil || o.Logger == nil || o.Clock == nil {
		return nil, errors.New("client: New needs Token, Logger and Clock")
	}
	u, err := url.Parse(o.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, fmt.Errorf("%w: %q: want http://<ip>:<port> or https://<name>", ErrAddress, o.URL)
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	if u.Scheme == "http" {
		// Judged as it connects, on the address a name resolved to.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			if err := api.CheckPlainHTTP(address); err != nil {
				return fmt.Errorf("%w: %w", ErrAddress, err)
			}
			return nil
		}
	}
	// No Proxy: one from the environment would be handed the token.
	transport := &http.Transport{
		DialContext: dialer.DialContext, TLSHandshakeTimeout: dialTimeout, ResponseHeaderTimeout: answerTimeout,
		IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 4,
	}
	c := &Client{http: transport, log: o.Logger}
	c.rpc = pb.NewTicketingServiceClient(&http.Client{
		Transport: &authorized{next: transport, token: o.Token},
		// A redirect would take the token elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, strings.TrimSuffix(o.URL, "/"))
	c.feed = newFeed(c, o.Clock)
	return c, nil
}

// Close stops the feed and drops the connections.
func (c *Client) Close() error {
	err := c.Stop(context.Background())
	c.http.CloseIdleConnections()
	return err
}

// errToken is a token that couldn't be read: nothing was sent.
var errToken = errors.New("client: reading the token")

type authorized struct {
	next  http.RoundTripper
	token func() (string, error)
}

func (a *authorized) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := a.token()
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, fmt.Errorf("%w: %w", errToken, err)
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return a.next.RoundTrip(r)
}

// failed is a call's error as this package gives it.
func failed(err error, write bool) error {
	decoded, answered := api.DecodeError(err)
	if answered || errors.Is(err, errToken) || errors.Is(err, ErrAddress) {
		return decoded
	}
	var op *net.OpError
	if neverSent := errors.As(err, &op) && op.Op == "dial"; write && !neverSent {
		return fmt.Errorf("%w: %w", tickets.ErrOutcomeUnknown, err)
	}
	return fmt.Errorf("%w: %w", tickets.ErrUnreachable, err)
}

func read[Req, Res any](ctx context.Context, call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), in *Req) (*Res, error) {
	return do(ctx, call, in, false)
}

func write[Req, Res any](ctx context.Context, call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), in *Req) (*Res, error) {
	return do(ctx, call, in, true)
}

func do[Req, Res any](ctx context.Context, call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), in *Req, write bool) (*Res, error) {
	if m, ok := any(in).(proto.Message); ok {
		api.ValidText(m)
	}
	out, err := call(ctx, connect.NewRequest(in))
	if err != nil {
		return nil, failed(err, write)
	}
	return out.Msg, nil
}

// requestID is what ctx calls the write, or a new name for it.
func requestID(ctx context.Context) string {
	if id := tickets.RequestID(ctx); id != "" {
		return id
	}
	return rand.Text()
}

// Identity is whom a token speaks for.
type Identity struct {
	User    tickets.UserID
	Machine ident.MachineID
}

// WhoAmI is whom this client's token speaks for: how a machine finds out
// that it was given the wrong one.
func (c *Client) WhoAmI(ctx context.Context) (*Identity, error) {
	out, err := read(ctx, c.rpc.WhoAmI, &pb.WhoAmIRequest{})
	if err != nil {
		return nil, err
	}
	return &Identity{User: tickets.UserID(out.User), Machine: ident.MachineID(out.Machine)}, nil
}

// Get implements tickets.TicketingSystem.
func (c *Client) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	out, err := read(ctx, c.rpc.GetTicket, &pb.GetTicketRequest{Id: string(id)})
	return ticketOf(out, err)
}

// List implements tickets.TicketingSystem.
func (c *Client) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	out, err := read(ctx, c.rpc.ListTickets, api.EncodeQuery(q))
	if err != nil {
		return nil, err
	}
	return &tickets.TicketPage{Tickets: api.DecodeTickets(out.Tickets), Next: tickets.PageToken(out.Next)}, nil
}

// RecentlyDone is the up to n done tickets that changed last, newest first.
func (c *Client) RecentlyDone(ctx context.Context, n int) ([]*tickets.Ticket, error) {
	out, err := read(ctx, c.rpc.ListRecentlyDone, &pb.ListRecentlyDoneRequest{Limit: int32(min(max(n, 0), api.MaxPage))}) // #nosec G115 -- bounded
	if err != nil {
		return nil, err
	}
	return api.DecodeTickets(out.Tickets), nil
}

// CountOutstandingAgentCreated implements tickets.TicketingSystem.
func (c *Client) CountOutstandingAgentCreated(ctx context.Context) (int, error) {
	out, err := read(ctx, c.rpc.CountOutstandingAgentCreated, &pb.CountOutstandingAgentCreatedRequest{})
	return int(out.GetCount()), err
}

// Blockers implements tickets.TicketingSystem.
func (c *Client) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	out, err := read(ctx, c.rpc.GetBlockers, &pb.GetBlockersRequest{Ticket: string(id)})
	if err != nil {
		return nil, err
	}
	return &tickets.BlockerSet{BlockedBy: api.DecodeEdges(out.BlockedBy), Blocks: api.DecodeEdges(out.Blocks)}, nil
}

// Create implements tickets.TicketingSystem.
func (c *Client) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	in := api.EncodeNew(nt)
	in.RequestId, in.By = requestID(ctx), api.EncodePrincipal(by)
	out, err := write(ctx, c.rpc.CreateTicket, in)
	return ticketOf(out, err)
}

// Update implements tickets.TicketingSystem.
func (c *Client) Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.TicketChange) (*tickets.Ticket, error) {
	in := api.EncodeChange(change)
	in.RequestId, in.By, in.Id = requestID(ctx), api.EncodePrincipal(by), string(id)
	out, err := write(ctx, c.rpc.UpdateTicket, in)
	return ticketOf(out, err)
}

// Assign implements tickets.TicketingSystem.
func (c *Client) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	return c.AssignVersion(ctx, by, id, assignee, "")
}

// AssignVersion is Assign, refused with tickets.ErrVersionChanged unless the
// ticket is still at version. A blank one is any.
func (c *Client) AssignVersion(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID, version string) (*tickets.Ticket, error) {
	out, err := write(ctx, c.rpc.AssignTicket, &pb.AssignTicketRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Id: string(id), Assignee: string(assignee), IfVersion: version,
	})
	return ticketOf(out, err)
}

// Comment implements tickets.TicketingSystem.
func (c *Client) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	out, err := write(ctx, c.rpc.CommentOnTicket, &pb.CommentOnTicketRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Id: string(id), Body: body,
	})
	if err != nil {
		return nil, err
	}
	return api.DecodeComment(out.Comment), nil
}

// AddBlocker implements tickets.TicketingSystem.
func (c *Client) AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	out, err := write(ctx, c.rpc.AddBlocker, &pb.AddBlockerRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Ticket: string(ticket), Blocker: string(blocker),
	})
	return changeOf(out, err)
}

// RemoveBlocker implements tickets.TicketingSystem.
func (c *Client) RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	out, err := write(ctx, c.rpc.RemoveBlocker, &pb.RemoveBlockerRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Ticket: string(ticket), Blocker: string(blocker),
	})
	return changeOf(out, err)
}

// Claim implements tickets.TicketingSystem. machine must be the one the
// client's token is for.
func (c *Client) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	out, err := write(ctx, c.rpc.ClaimTicket, &pb.ClaimTicketRequest{
		By: api.EncodePrincipal(by), Id: string(id), Machine: string(machine.ID), Provides: machine.Provides,
	})
	return ticketOf(out, err)
}

// Release implements tickets.TicketingSystem, for the machine the client's
// token is for.
func (c *Client) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	out, err := write(ctx, c.rpc.ReleaseTicket, &pb.ReleaseTicketRequest{By: api.EncodePrincipal(by), Id: string(id), Machine: string(machine)})
	return ticketOf(out, err)
}

// GetWorkflow implements tickets.TicketingSystem.
func (c *Client) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	out, err := read(ctx, c.rpc.GetWorkflow, &pb.GetWorkflowRequest{Ticket: string(id)})
	if err != nil {
		return nil, err
	}
	return api.DecodeWorkflow(out.GetWorkflow()), nil
}

// EnsureWorkflow implements tickets.TicketingSystem.
func (c *Client) EnsureWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	out, err := write(ctx, c.rpc.EnsureWorkflow, &pb.EnsureWorkflowRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Workflow: api.EncodeWorkflow(w),
	})
	if err != nil {
		return nil, err
	}
	return api.DecodeWorkflow(out.GetWorkflow()), nil
}

// ImportWorkflow implements tickets.TicketingSystem.
func (c *Client) ImportWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	out, err := write(ctx, c.rpc.ImportWorkflow, &pb.ImportWorkflowRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Workflow: api.EncodeWorkflow(w),
	})
	if err != nil {
		return nil, err
	}
	return api.DecodeWorkflow(out.GetWorkflow()), nil
}

// ChangeWorkflow implements tickets.TicketingSystem.
func (c *Client) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	out, err := write(ctx, c.rpc.ChangeWorkflow, &pb.ChangeWorkflowRequest{
		RequestId: requestID(ctx), By: api.EncodePrincipal(by), Ticket: string(id),
		Change: api.EncodeWorkflowChange(change),
	})
	if err != nil {
		return nil, err
	}
	return api.DecodeWorkflowResult(out.GetResult()), nil
}

// Handled tells the server that this machine has handled every event up to
// the cursor, so that it may prune them. Starting from a cursor says so too,
// but a feed that runs for long has to be told now and then: the server
// keeps every event since the last one it heard was handled.
func (c *Client) Handled(ctx context.Context, upTo tickets.Cursor) error {
	if _, err := read(ctx, c.rpc.AckEvents, &pb.AckEventsRequest{UpTo: string(upTo)}); err != nil {
		return err
	}
	c.feed.handled.Store(&upTo)
	return nil
}

func ticketOf(out interface{ GetTicket() *pb.Ticket }, err error) (*tickets.Ticket, error) {
	if err != nil {
		return nil, err
	}
	return api.DecodeTicket(out.GetTicket()), nil
}

func changeOf(out interface {
	GetTicket() *pb.Ticket
	GetChanged() bool
}, err error,
) (*tickets.BlockerChange, error) {
	if err != nil {
		return nil, err
	}
	return &tickets.BlockerChange{Ticket: api.DecodeTicket(out.GetTicket()), Changed: out.GetChanged()}, nil
}
