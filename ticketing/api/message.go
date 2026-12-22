package api

import (
	"google.golang.org/protobuf/proto"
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
func UnknownField(m proto.Message) string { return unknownIn(m.ProtoReflect()) }

func unknownIn(m protoreflect.Message) string {
	if len(m.GetUnknown()) > 0 {
		return string(m.Descriptor().FullName())
	}
	found := ""
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		// No request has a list or a map of messages.
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() {
			found = unknownIn(v.Message())
		}
		return found == ""
	})
	return found
}
