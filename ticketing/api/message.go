package api

import (
	"strings"
	"unicode/utf8"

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

// ValidText replaces, in every string of m, the bytes that aren't UTF-8.
// Protobuf refuses to send such a string at all, so an odd byte in an agent's
// comment would fail the call. Only the client needs it: the store replaces
// them too, so none comes back.
func ValidText(m proto.Message) { validIn(m.ProtoReflect()) }

func validIn(m protoreflect.Message) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			validMap(m, fd, v)
		case fd.IsList() && fd.Kind() == protoreflect.MessageKind:
			for i := range v.List().Len() {
				validIn(v.List().Get(i).Message())
			}
		case fd.IsList() && fd.Kind() == protoreflect.StringKind:
			// A new list: the old one may be the caller's own slice.
			list := m.NewField(fd)
			for i := range v.List().Len() {
				list.List().Append(validString(v.List().Get(i)))
			}
			m.Set(fd, list)
		case fd.Kind() == protoreflect.MessageKind:
			validIn(v.Message())
		case fd.Kind() == protoreflect.StringKind && !utf8.ValidString(v.String()):
			m.Set(fd, validString(v))
		}
		return true
	})
}

func validString(v protoreflect.Value) protoreflect.Value {
	return protoreflect.ValueOfString(strings.ToValidUTF8(v.String(), "\uFFFD"))
}

func validMap(m protoreflect.Message, fd protoreflect.FieldDescriptor, v protoreflect.Value) {
	type entry struct {
		key   protoreflect.Value
		value protoreflect.Value
	}
	old := v.Map()
	entries := make([]entry, 0, old.Len())
	old.Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
		key, value := k.Value(), mv
		if fd.MapKey().Kind() == protoreflect.StringKind {
			key = validString(key)
		}
		if fd.MapValue().Kind() == protoreflect.StringKind {
			value = validString(value)
		}
		entries = append(entries, entry{key: key, value: value})
		return true
	})
	m.Set(fd, protoreflect.ValueOfMap(m.NewField(fd).Map()))
	out := m.Mutable(fd).Map()
	for _, e := range entries {
		out.Set(e.key.MapKey(), e.value)
	}
}
