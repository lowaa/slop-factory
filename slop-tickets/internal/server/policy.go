package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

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

// checkSchema refuses a schema with a method that doesn't say what it does.
func checkSchema() error {
	methods := pb.File_sloptickets_v1_tickets_proto.Services().ByName("TicketingService").Methods()
	for i := range methods.Len() {
		if md := methods.Get(i); api.AccessOf(md) == pb.Access_ACCESS_UNSPECIFIED {
			return fmt.Errorf("server: %s doesn't say what it does: give it the access option", md.FullName())
		}
	}
	return nil
}

// caller is an admitted call, all a handler has to reach the store by.
type caller struct {
	token *local.Token
	// store is the store as the calling machine may use it.
	store *local.Machine
	// by is who the call is for. It is nobody for a method that isn't
	// declared to write or claim, which the store then refuses to change
	// anything for.
	by ident.Principal
	// hash finds the token again, for a call that outlasts one look at it.
	hash string
}

type callerKey struct{}

func callerOf(ctx context.Context) *caller { return ctx.Value(callerKey{}).(*caller) }

// policy admits every call by its token and its method's access option, and
// answers every error with its code.
type policy struct{ s *Server }

// authenticate finds the live token a call carries.
func (p *policy) authenticate(ctx context.Context, h http.Header) (*local.Token, string, error) {
	values := h.Values("Authorization")
	if len(values) != 1 {
		return nil, "", api.ErrUnauthenticated
	}
	scheme, secret, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return nil, "", api.ErrUnauthenticated
	}
	hash := hashToken(secret)
	token, err := p.s.token(ctx, hash)
	return token, hash, err
}

func (s *Server) token(ctx context.Context, hash string) (*local.Token, error) {
	token, err := s.store.LiveToken(ctx, hash)
	if errors.Is(err, local.ErrNoToken) {
		return nil, api.ErrUnauthenticated
	}
	return token, err
}

// admit is the call as its handler may make it. m is nil for a stream,
// whose request isn't read yet.
func (p *policy) admit(ctx context.Context, spec connect.Spec, token *local.Token, hash string, m proto.Message) (*caller, error) {
	md, ok := spec.Schema.(protoreflect.MethodDescriptor)
	if !ok {
		return nil, fmt.Errorf("server: %s has no schema", spec.Procedure)
	}
	c := &caller{token: token, hash: hash}
	var write *local.Request
	switch access := api.AccessOf(md); access {
	case pb.Access_ACCESS_READ, pb.Access_ACCESS_FEED:
	case pb.Access_ACCESS_WRITE, pb.Access_ACCESS_CLAIM:
		r, ok := m.(interface{ GetBy() *pb.Principal })
		if !ok {
			return nil, fmt.Errorf("server: %s changes tickets for nobody", spec.Procedure)
		}
		c.by = api.DecodePrincipal(r.GetBy())
		if access == pb.Access_ACCESS_WRITE {
			var err error
			if write, err = requestOf(spec.Procedure, m); err != nil {
				return nil, err
			}
		}
	default:
		return nil, fmt.Errorf("server: %s doesn't say what it does", spec.Procedure)
	}
	c.store = p.s.store.ForMachine(token.Machine, write)
	return c, nil
}

// requestOf names a write, and tells it from any other.
func requestOf(procedure string, m proto.Message) (*local.Request, error) {
	r, ok := m.(interface{ GetRequestId() string })
	if !ok {
		return nil, fmt.Errorf("server: %s has no request id", procedure)
	}
	id := r.GetRequestId()
	if id == "" || len(id) > maxRequestID {
		return nil, fmt.Errorf("%w: a write needs a request id, of at most %d characters", tickets.ErrInvalid, maxRequestID)
	}
	// Unset fields leave no trace in it, so one that a later build adds
	// doesn't change an old write's digest.
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(procedure + "\x00"))
	_, _ = sum.Write(body)
	return &local.Request{ID: id, Digest: hex.EncodeToString(sum.Sum(nil))}, nil
}

func (p *policy) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		token, hash, err := p.authenticate(ctx, req.Header())
		if err != nil {
			return nil, p.refuse(ctx, req.Spec(), token, err)
		}
		m, ok := req.Any().(proto.Message)
		if !ok {
			return nil, p.refuse(ctx, req.Spec(), token, fmt.Errorf("server: %T isn't a message", req.Any()))
		}
		if in := api.UnknownField(m); in != "" {
			return nil, p.refuse(ctx, req.Spec(), token, unknownField(in))
		}
		c, err := p.admit(ctx, req.Spec(), token, hash, m)
		if err != nil {
			return nil, p.refuse(ctx, req.Spec(), token, err)
		}
		res, err := next(context.WithValue(ctx, callerKey{}, c), req)
		if err != nil {
			return nil, p.refuse(ctx, req.Spec(), token, err)
		}
		return res, nil
	}
}

func unknownField(in string) error {
	return fmt.Errorf("%w: %s has a field it doesn't know", api.ErrUnsupported, in)
}

func (p *policy) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		token, hash, err := p.authenticate(ctx, conn.RequestHeader())
		if err != nil {
			return p.refuse(ctx, conn.Spec(), token, err)
		}
		c, err := p.admit(ctx, conn.Spec(), token, hash, nil)
		if err != nil {
			return p.refuse(ctx, conn.Spec(), token, err)
		}
		if err := next(context.WithValue(ctx, callerKey{}, c), conn); err != nil {
			return p.refuse(ctx, conn.Spec(), token, err)
		}
		return nil
	}
}

func (p *policy) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// refuse logs err and is what the caller is told of it.
func (p *policy) refuse(ctx context.Context, spec connect.Spec, token *local.Token, err error) error {
	if already := (*connect.Error)(nil); errors.As(err, &already) {
		return err
	}
	id := rand.Text()
	level, machine := slog.LevelError, ident.MachineID("")
	if token != nil {
		machine = token.Machine
	}
	if api.Refusal(err) || ctx.Err() != nil {
		level = slog.LevelInfo
	}
	p.s.log.Log(ctx, level, "call refused", "method", spec.Procedure, "machine", machine, "request", id, "err", err)
	return api.EncodeError(err, id)
}
