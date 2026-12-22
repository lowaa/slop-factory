package api

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
)

// MaxPage is the most tickets the server puts in one answer.
const MaxPage = 200

// AccessOf is what the schema says md does; unspecified when it doesn't.
func AccessOf(md protoreflect.MethodDescriptor) pb.Access {
	a, _ := proto.GetExtension(md.Options(), pb.E_Access).(pb.Access)
	return a
}

// UnknownField names a message in m that has a field this build doesn't
// know, or is blank. What such a field asked for would be ignored, so a
// server refuses it: the caller is newer.
func UnknownField(m proto.Message) string {
	found := ""
	// Only this function's own error can come back.
	_ = protorange.Range(m.ProtoReflect(), func(p protopath.Values) error {
		if at, ok := p.Index(-1).Value.Interface().(protoreflect.Message); ok && len(at.GetUnknown()) > 0 {
			found = string(at.Descriptor().FullName())
			return protorange.Terminate
		}
		return nil
	})
	return found
}
