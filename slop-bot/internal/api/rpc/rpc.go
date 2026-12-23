// Package rpc binds the methods of the control API's schema (slopbot.v1) to
// their generated types, so that the route table can name a method once and
// internal/control can call and serve any of them without code per method.
package rpc

import (
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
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

// Spec is the method as Connect calls it. It is looked up nowhere, so a
// client may call one that only another build's schema has.
func (m *Method) Spec(streams connect.StreamType) connect.Spec {
	return connect.Spec{Procedure: m.procedure, StreamType: streams}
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
