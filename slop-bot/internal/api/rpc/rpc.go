// Package rpc binds the methods of the control API's schema (slopbot.v1) to
// their generated types, so that the route table can name a method once and
// internal/control can call and serve any of them without code per method.
package rpc

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	slopbotv1 "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
)

// Method is one method of the schema.
type Method struct {
	procedure string
	in, out   protoreflect.MessageType
}

// message is a generated message: M is its struct, whose pointer it is.
type message[M any] interface {
	*M
	proto.Message
}

// Of is the method a generated Procedure constant names, with its request
// and response. Describe checks the three belong together.
func Of[Req, Res any, PReq message[Req], PRes message[Res]](procedure string) *Method {
	return &Method{procedure: procedure, in: PReq(nil).ProtoReflect().Type(), out: PRes(nil).ProtoReflect().Type()}
}

// Procedure is the method's path, "/slopbot.v1.TicketService/GetTicket".
func (m *Method) Procedure() string          { return m.procedure }
func (m *Method) NewRequest() proto.Message  { return m.in.New().Interface() }
func (m *Method) NewResponse() proto.Message { return m.out.New().Interface() }

// Conn is where a method is called: the transport, and the server's URL.
type Conn struct {
	HTTP    connect.HTTPClient
	URL     string
	Options []connect.ClientOption
}

// ServerStream is a server stream as its caller reads it.
type ServerStream interface {
	Receive() bool
	Message() proto.Message
	Err() error
	Close() error
}

// ClientStream is a client stream as its caller writes it.
type ClientStream interface {
	Header() http.Header
	// Send returns io.EOF once the server has answered: CloseAndReceive has
	// its answer.
	Send(proto.Message) error
	CloseAndReceive() (proto.Message, error)
}

// Received is a client stream as its handler reads it.
type Received interface {
	Receive() bool
	Message() proto.Message
	Err() error
}

type (
	UnaryHandler        func(ctx context.Context, in proto.Message) (proto.Message, error)
	ServerStreamHandler func(ctx context.Context, in proto.Message, send func(proto.Message) error) error
	ClientStreamHandler func(ctx context.Context, in Received) (proto.Message, error)
)

// envelope is every method's message as Connect's generic types hold it. One
// type for all of them, rather than each method's own, keeps the compiler
// from building Connect's client and handlers once per method, which made
// every start of the CLI slower.
type envelope struct {
	m proto.Message
	// unreadable is why a request's bytes aren't its message.
	unreadable error
}

// UnreadableError is a request that isn't its method's message. The handler
// is given it, not Connect, which would answer before any interceptor ran:
// the caller's policy is checked, and the refusal logged, as for any call.
type UnreadableError struct{ Err error }

func (e *UnreadableError) Error() string { return e.Err.Error() }
func (e *UnreadableError) Unwrap() error { return e.Err }

// codec reads and writes envelopes as Connect's own codecs do messages.
type codec struct {
	name string
	// into is the type of the messages it reads.
	into      protoreflect.MessageType
	marshal   func(proto.Message) ([]byte, error)
	unmarshal func([]byte, proto.Message) error
	// requests has what can't be read kept in its envelope for the handler.
	requests bool
}

func binaryOf(into protoreflect.MessageType) *codec {
	return &codec{name: "proto", into: into, marshal: proto.Marshal, unmarshal: proto.Unmarshal}
}

// jsonOf refuses a field it doesn't know, which JSON has no way to keep for
// the server to refuse.
func jsonOf(into protoreflect.MessageType) *codec {
	return &codec{name: "json", into: into, marshal: protojson.Marshal, unmarshal: protojson.Unmarshal}
}

func (c *codec) ofRequests() *codec {
	c.requests = true
	return c
}

func (c *codec) Name() string { return c.name }

func (c *codec) Marshal(v any) ([]byte, error) {
	switch v := v.(type) {
	case *envelope:
		return c.marshal(v.m)
	case proto.Message:
		return c.marshal(v)
	}
	return nil, fmt.Errorf("rpc: %T isn't a message", v)
}

func (c *codec) Unmarshal(b []byte, v any) error {
	switch v := v.(type) {
	case *envelope:
		v.m = c.into.New().Interface()
		err := c.unmarshal(b, v.m)
		if err != nil && c.requests {
			v.unreadable, err = &UnreadableError{err}, nil
		}
		return err
	case proto.Message:
		return c.unmarshal(b, v)
	}
	return fmt.Errorf("rpc: %T isn't a message", v)
}

// messageOf is what e holds; Connect doesn't have an empty message read.
func messageOf(e *envelope, t protoreflect.MessageType) proto.Message {
	if e == nil || e.m == nil {
		return t.New().Interface()
	}
	return e.m
}

func (m *Method) client(c *Conn) *connect.Client[envelope, envelope] {
	return connect.NewClient[envelope, envelope](c.HTTP, c.URL+m.procedure, append([]connect.ClientOption{connect.WithCodec(binaryOf(m.out))}, c.Options...)...)
}

func (m *Method) CallUnary(ctx context.Context, c *Conn, in proto.Message) (proto.Message, error) {
	out, err := m.client(c).CallUnary(ctx, connect.NewRequest(&envelope{m: in}))
	if err != nil {
		return nil, err
	}
	return messageOf(out.Msg, m.out), nil
}

func (m *Method) CallServerStream(ctx context.Context, c *Conn, in proto.Message) (ServerStream, error) {
	s, err := m.client(c).CallServerStream(ctx, connect.NewRequest(&envelope{m: in}))
	if err != nil {
		return nil, err
	}
	return serverStream{s, m}, nil
}

func (m *Method) CallClientStream(ctx context.Context, c *Conn) ClientStream {
	return clientStream{m.client(c).CallClientStream(ctx), m}
}

func (m *Method) handlerOptions(opts []connect.HandlerOption) []connect.HandlerOption {
	return append([]connect.HandlerOption{
		connect.WithCodec(binaryOf(m.in).ofRequests()), connect.WithCodec(jsonOf(m.in).ofRequests()),
	}, opts...)
}

func (m *Method) HandleUnary(h UnaryHandler, opts ...connect.HandlerOption) http.Handler {
	return connect.NewUnaryHandler(m.procedure, func(ctx context.Context, in *connect.Request[envelope]) (*connect.Response[envelope], error) {
		if in.Msg.unreadable != nil {
			return nil, in.Msg.unreadable
		}
		return m.response(h(ctx, messageOf(in.Msg, m.in)))
	}, m.handlerOptions(opts)...)
}

func (m *Method) HandleServerStream(h ServerStreamHandler, opts ...connect.HandlerOption) http.Handler {
	return connect.NewServerStreamHandler(m.procedure, func(ctx context.Context, in *connect.Request[envelope], out *connect.ServerStream[envelope]) error {
		if in.Msg.unreadable != nil {
			return in.Msg.unreadable
		}
		return h(ctx, messageOf(in.Msg, m.in), func(v proto.Message) error { return out.Send(&envelope{m: v}) })
	}, m.handlerOptions(opts)...)
}

func (m *Method) HandleClientStream(h ClientStreamHandler, opts ...connect.HandlerOption) http.Handler {
	return connect.NewClientStreamHandler(m.procedure, func(ctx context.Context, in *connect.ClientStream[envelope]) (*connect.Response[envelope], error) {
		return m.response(h(ctx, received{in, m}))
	}, m.handlerOptions(opts)...)
}

func (m *Method) response(out proto.Message, err error) (*connect.Response[envelope], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&envelope{m: out}), nil
}

type serverStream struct {
	*connect.ServerStreamForClient[envelope]
	m *Method
}

func (s serverStream) Message() proto.Message { return messageOf(s.Msg(), s.m.out) }

type received struct {
	*connect.ClientStream[envelope]
	m *Method
}

func (r received) Message() proto.Message { return messageOf(r.Msg(), r.m.in) }

func (r received) Receive() bool { return r.ClientStream.Receive() && r.Msg().unreadable == nil }

func (r received) Err() error {
	if err := r.ClientStream.Err(); err != nil || r.Msg() == nil {
		return err
	}
	return r.Msg().unreadable
}

type clientStream struct {
	s *connect.ClientStreamForClient[envelope, envelope]
	m *Method
}

func (s clientStream) Header() http.Header { return s.s.RequestHeader() }

func (s clientStream) Send(m proto.Message) error { return s.s.Send(&envelope{m: m}) }

func (s clientStream) CloseAndReceive() (proto.Message, error) {
	out, err := s.s.CloseAndReceive()
	if err != nil {
		return nil, err
	}
	return messageOf(out.Msg, s.m.out), nil
}

// Describe is m in the schema, once its types are the ones the schema gives
// it: Of can't check that itself.
func Describe(m *Method) (protoreflect.MethodDescriptor, error) {
	name := protoreflect.FullName(strings.ReplaceAll(strings.TrimPrefix(m.Procedure(), "/"), "/", "."))
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
	if err != nil {
		return nil, fmt.Errorf("rpc: %s: %w", m.Procedure(), err)
	}
	md, ok := d.(protoreflect.MethodDescriptor)
	if !ok {
		return nil, fmt.Errorf("rpc: %s isn't a method", m.Procedure())
	}
	in, out := m.NewRequest().ProtoReflect().Descriptor(), m.NewResponse().ProtoReflect().Descriptor()
	if md.Input() != in || md.Output() != out {
		return nil, fmt.Errorf("rpc: %s is %s to %s in the schema, and bound to %s and %s",
			m.Procedure(), md.Input().FullName(), md.Output().FullName(), in.FullName(), out.FullName())
	}
	return md, nil
}

// CallerOf is who the schema lets call md; unspecified for a method that
// doesn't say, which nobody may.
func CallerOf(md protoreflect.MethodDescriptor) slopbotv1.Caller {
	c, _ := proto.GetExtension(md.Options(), slopbotv1.E_Caller).(slopbotv1.Caller)
	return c
}
