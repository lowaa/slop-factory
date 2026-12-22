package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// maxRequestID bounds the name a machine gives a write.
const maxRequestID = 128

// NewToken is a new secret for a machine, and the hash of it to store.
func NewToken() (secret, hash string) {
	// 256 bits: nothing to guess, so a plain hash keeps it.
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails: see crypto/rand
	secret = "slt_" + hex.EncodeToString(b)
	return secret, hashToken(secret)
}

func hashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// access has every method ask for a live token, and nothing more by its
// headers: what it may do turns on its request, which policy reads. A method
// whose option says nothing keeps the server from starting.
var access = rpc.NewAccess(pb.E_Access, map[pb.Access]*rpc.Rule{
	pb.Access_ACCESS_READ: rpc.Authenticated(), pb.Access_ACCESS_WRITE: rpc.Authenticated(),
	pb.Access_ACCESS_CLAIM: rpc.Authenticated(), pb.Access_ACCESS_FEED: rpc.Authenticated(),
})

// caller is an admitted call, all a handler has to reach the store by. It has
// its token from the start, and the rest once its request is read.
type caller struct {
	token *local.Token
	// store is the store as the calling machine may use it.
	store *local.Machine
	// by is who the call is for. It is nobody for a method that isn't
	// declared to write or claim, which the store then refuses to change
	// anything for.
	by ident.Principal
}

type callerKey struct{}

func callerOf(ctx context.Context) *caller { return ctx.Value(callerKey{}).(*caller) }

// policy admits every call by its token and its method's access option, and
// answers every error with its code.
type policy struct {
	*rpc.Bearer
	store *local.System
}

func newPolicy(store *local.System) *policy {
	p := &policy{store: store}
	p.Bearer = rpc.NewBearer(p.verify)
	return p
}

// verify finds the live token a call carries.
func (p *policy) verify(ctx context.Context, secret string) (context.Context, error) {
	token, err := p.store.LiveToken(ctx, hashToken(secret))
	if errors.Is(err, local.ErrNoToken) {
		return nil, rpc.ErrUnauthenticated
	}
	return context.WithValue(ctx, callerKey{}, &caller{token: token}), err
}

// Authenticate implements rpc.Authenticator.
func (p *policy) Authenticate(ctx context.Context, call *rpc.Call) (context.Context, error) {
	admitted, err := p.Bearer.Authenticate(ctx, call)
	if err != nil {
		return nil, refuse(ctx, call, err)
	}
	return admitted, nil
}

// intercept is every admitted call.
func (p *policy) intercept(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		call := rpc.CallFrom(ctx)
		if err := next(ctx, spec, &request{ServerStream: stream, admit: func(m any) error { return p.admit(callerOf(ctx), call, m) }}); err != nil {
			return refuse(ctx, call, err)
		}
		return nil
	}
}

// refuse is what the caller is told of err. A call that ran out of time, or
// whose caller went, is the kit's to answer.
func refuse(ctx context.Context, call *rpc.Call, err error) error {
	if ctx.Err() != nil {
		return err
	}
	return api.Refuse(err, call.ID)
}

// request has a call admitted by its request, before its handler sees it.
type request struct {
	connect.ServerStream
	admit func(m any) error
}

func (r *request) Receive(m any) error {
	if err := r.ServerStream.Receive(m); err != nil {
		return err
	}
	return r.admit(m)
}

// admit gives c what its method and its request let it have.
func (p *policy) admit(c *caller, call *rpc.Call, m any) error {
	var write *local.Request
	switch access := api.AccessOf(call.Method); access {
	case pb.Access_ACCESS_READ, pb.Access_ACCESS_FEED:
	case pb.Access_ACCESS_WRITE, pb.Access_ACCESS_CLAIM:
		r, ok := m.(interface{ GetBy() *pb.Principal })
		if !ok {
			return fmt.Errorf("server: %s changes tickets for nobody", call.Procedure)
		}
		c.by = api.DecodePrincipal(r.GetBy())
		if access == pb.Access_ACCESS_WRITE {
			var err error
			if write, err = requestOf(call.Procedure, m); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("server: %s doesn't say what it does", call.Procedure)
	}
	c.store = p.store.ForMachine(c.token.Machine, write)
	return nil
}

// requestOf names a write, and tells it from any other.
func requestOf(procedure string, m any) (*local.Request, error) {
	r, ok := m.(interface {
		proto.Message
		GetRequestId() string
	})
	if !ok {
		return nil, fmt.Errorf("server: %s has no request id", procedure)
	}
	id := r.GetRequestId()
	if id == "" || len(id) > maxRequestID {
		return nil, fmt.Errorf("%w: a write needs a request id, of at most %d characters", tickets.ErrInvalid, maxRequestID)
	}
	// Unset fields leave no trace in it, so one that a later build adds
	// doesn't change an old write's digest.
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(procedure + "\x00"))
	_, _ = sum.Write(body)
	return &local.Request{ID: id, Digest: hex.EncodeToString(sum.Sum(nil))}, nil
}
