// Package wire maps the control API's Go types (internal/api) to the
// messages of its schema (slopbot.v1), by name: a struct's JSON field name is
// its message's field name. A mapping is built, and checked field by field
// both ways, before it is used, so a field on one side only is an error
// rather than data that silently doesn't arrive.
//
// Values arrive as they did as JSON: text that isn't UTF-8 has its bad bytes
// replaced, a time comes back in UTC, and an empty list is [] unless its
// field is omitted when empty.
package wire

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	timeType      = reflect.TypeFor[time.Time]()
	rawType       = reflect.TypeFor[json.RawMessage]()
	bytesType     = reflect.TypeFor[[]byte]()
	timestampName = (&timestamppb.Timestamp{}).ProtoReflect().Descriptor().FullName()
)

// fields maps a struct to a message.
type fields []field

// field is one struct field and the message field it is.
type field struct {
	index []int
	fd    protoreflect.FieldDescriptor
	value value
}

// value converts a field's values. encode reports false for one that is left
// unset; decode is given only values that are set, and unset makes the
// others.
type value struct {
	encode func(protoreflect.Message, reflect.Value) (protoreflect.Value, bool, error)
	decode func(protoreflect.Value, reflect.Value)
	// unset is what an absent field decodes to, when not the zero value.
	unset func(reflect.Value)
}

func (fs fields) encode(v reflect.Value, m protoreflect.Message) error {
	for i := range fs {
		f := &fs[i]
		pv, set, err := f.value.encode(m, v.FieldByIndex(f.index))
		if err != nil {
			return fmt.Errorf("%s: %w", f.fd.Name(), err)
		}
		if set {
			m.Set(f.fd, pv)
		}
	}
	return nil
}

func (fs fields) decode(m protoreflect.Message, v reflect.Value) {
	for i := range fs {
		f := &fs[i]
		to := v.FieldByIndex(f.index)
		switch {
		case m.Has(f.fd):
			f.value.decode(m.Get(f.fd), to)
		case f.value.unset != nil:
			f.value.unset(to)
		}
	}
}

// unset is v as it decodes from no message at all.
func (fs fields) unset(v reflect.Value) {
	for i := range fs {
		if f := &fs[i]; f.value.unset != nil {
			f.value.unset(v.FieldByIndex(f.index))
		}
	}
}

// mapper builds mappings, each struct's once: a type may hold itself.
type mapper struct{ done map[mapping]*fields }

type mapping struct {
	t  reflect.Type
	md protoreflect.FullName
}

func (b *mapper) structOf(t reflect.Type, md protoreflect.MessageDescriptor) (*fields, error) {
	key := mapping{t, md.FullName()}
	if fs, ok := b.done[key]; ok {
		return fs, nil
	}
	fs := &fields{}
	b.done[key] = fs
	used := map[protoreflect.Name]bool{}
	if err := b.addFields(fs, t, nil, md, used); err != nil {
		return nil, err
	}
	for i := range md.Fields().Len() {
		if n := md.Fields().Get(i).Name(); !used[n] {
			return nil, fmt.Errorf("wire: %s.%s has no field in %s", md.FullName(), n, t)
		}
	}
	return fs, nil
}

func (b *mapper) addFields(fs *fields, t reflect.Type, at []int, md protoreflect.MessageDescriptor, used map[protoreflect.Name]bool) error {
	for i := range t.NumField() {
		sf := t.Field(i)
		index := append(append([]int(nil), at...), i)
		tag, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if tag == "-" || (!sf.IsExported() && !sf.Anonymous) {
			continue
		}
		name := protoreflect.Name(tag)
		if sf.Anonymous && tag == "" {
			// An embedded struct is a message of its own when the schema has
			// one by its name, else its fields are the outer's, as in JSON.
			name = protoreflect.Name(strings.ToLower(sf.Type.Name()))
			if md.Fields().ByName(name) == nil {
				if err := b.addFields(fs, sf.Type, index, md, used); err != nil {
					return err
				}
				continue
			}
		}
		fd := md.Fields().ByName(name)
		if fd == nil {
			return fmt.Errorf("wire: %s.%s (%q) has no field in %s", t, sf.Name, name, md.FullName())
		}
		omit := strings.Contains(opts, "omitempty")
		v, err := b.valueOf(sf.Type, fd, omit)
		if err != nil {
			return fmt.Errorf("wire: %s.%s: %w", t, sf.Name, err)
		}
		used[name] = true
		*fs = append(*fs, field{index: index, fd: fd, value: v})
	}
	return nil
}

func (b *mapper) valueOf(t reflect.Type, fd protoreflect.FieldDescriptor, omit bool) (value, error) {
	switch {
	case fd.IsMap():
		return mapOf(t, fd, omit)
	case fd.IsList():
		return b.listOf(t, fd, omit)
	case t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Slice:
		return b.optionalList(t, fd)
	case t.Kind() == reflect.Pointer:
		if !fd.HasPresence() {
			return value{}, fmt.Errorf("%s is optional, and %s can't be left out", t, fd.FullName())
		}
		return b.optional(t, fd)
	case t == rawType || t == bytesType:
		return bytesOf(t, fd, omit)
	}
	return b.single(t, fd)
}

func mismatch(t reflect.Type, fd protoreflect.FieldDescriptor) error {
	return fmt.Errorf("%s can't be %s, a %s", t, fd.FullName(), fd.Kind())
}

// single is one scalar, time or struct.
func (b *mapper) single(t reflect.Type, fd protoreflect.FieldDescriptor) (value, error) {
	if fd.Kind() == protoreflect.MessageKind {
		if t == timeType && fd.Message().FullName() == timestampName {
			return timeValue(false), nil
		}
		if t.Kind() != reflect.Struct || t == timeType {
			return value{}, mismatch(t, fd)
		}
		return b.structValue(t, fd)
	}
	v, ok := scalar(t, fd)
	if !ok {
		return value{}, mismatch(t, fd)
	}
	return v, nil
}

// scalar is a string, bool or number; an unset field is its zero.
func scalar(t reflect.Type, fd protoreflect.FieldDescriptor) (value, bool) {
	var get func(reflect.Value) protoreflect.Value
	var set func(protoreflect.Value, reflect.Value)
	switch k := fd.Kind(); {
	case k == protoreflect.StringKind && t.Kind() == reflect.String:
		get = func(v reflect.Value) protoreflect.Value { return protoreflect.ValueOfString(ValidText(v.String())) }
		set = func(p protoreflect.Value, v reflect.Value) { v.SetString(p.String()) }
	case k == protoreflect.BoolKind && t.Kind() == reflect.Bool:
		get = func(v reflect.Value) protoreflect.Value { return protoreflect.ValueOfBool(v.Bool()) }
		set = func(p protoreflect.Value, v reflect.Value) { v.SetBool(p.Bool()) }
	case k == protoreflect.Int64Kind && (t.Kind() == reflect.Int || t.Kind() == reflect.Int64):
		get = func(v reflect.Value) protoreflect.Value { return protoreflect.ValueOfInt64(v.Int()) }
		set = func(p protoreflect.Value, v reflect.Value) { v.SetInt(p.Int()) }
	case k == protoreflect.DoubleKind && t.Kind() == reflect.Float64:
		get = func(v reflect.Value) protoreflect.Value { return protoreflect.ValueOfFloat64(v.Float()) }
		set = func(p protoreflect.Value, v reflect.Value) { v.SetFloat(p.Float()) }
	default:
		return value{}, false
	}
	return value{
		encode: func(_ protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			return get(v), true, nil
		},
		decode: set,
	}, true
}

// ValidText is s as JSON carries it: each byte that isn't UTF-8 replaced.
// Protobuf refuses to send such a string at all, which would turn an odd byte
// in an agent's message or command into a failed call.
func ValidText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return string([]rune(s))
}

// timeValue is a time; the zero time is an unset field, unless sendZero.
func timeValue(sendZero bool) value {
	return value{
		encode: func(_ protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			t := v.Interface().(time.Time)
			if t.IsZero() && !sendZero {
				return protoreflect.Value{}, false, nil
			}
			ts := timestamppb.New(t)
			if err := ts.CheckValid(); err != nil {
				return protoreflect.Value{}, false, err
			}
			return protoreflect.ValueOfMessage(ts.ProtoReflect()), true, nil
		},
		decode: func(p protoreflect.Value, v reflect.Value) {
			v.Set(reflect.ValueOf(p.Message().Interface().(*timestamppb.Timestamp).AsTime()))
		},
	}
}

func (b *mapper) structValue(t reflect.Type, fd protoreflect.FieldDescriptor) (value, error) {
	fs, err := b.structOf(t, fd.Message())
	if err != nil {
		return value{}, err
	}
	return value{
		encode: func(m protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			p := newElement(m, fd)
			return p, true, fs.encode(v, p.Message())
		},
		decode: func(p protoreflect.Value, v reflect.Value) { fs.decode(p.Message(), v) },
		// A struct that never came still has its empty lists.
		unset: fs.unset,
	}, nil
}

func newElement(m protoreflect.Message, fd protoreflect.FieldDescriptor) protoreflect.Value {
	if fd.IsList() {
		return m.NewField(fd).List().NewElement()
	}
	return m.NewField(fd)
}

// optional is a *T: nil is an unset field.
func (b *mapper) optional(t reflect.Type, fd protoreflect.FieldDescriptor) (value, error) {
	elem, err := b.single(t.Elem(), fd)
	if err != nil {
		return value{}, err
	}
	if t.Elem() == timeType {
		// Unset is nil here, so a zero time has to be sent.
		elem = timeValue(true)
	}
	return value{
		encode: func(m protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			if v.IsNil() {
				return protoreflect.Value{}, false, nil
			}
			return elem.encode(m, v.Elem())
		},
		decode: func(p protoreflect.Value, v reflect.Value) {
			v.Set(reflect.New(t.Elem()))
			elem.decode(p, v.Elem())
		},
	}, nil
}

// optionalList is a *[]T: a message of one list, unset for nil, since a list
// itself can't say whether it was given.
func (b *mapper) optionalList(t reflect.Type, fd protoreflect.FieldDescriptor) (value, error) {
	if fd.Kind() != protoreflect.MessageKind || fd.Message().Fields().Len() != 1 || !fd.Message().Fields().Get(0).IsList() {
		return value{}, mismatch(t, fd)
	}
	inner := fd.Message().Fields().Get(0)
	list, err := b.listOf(t.Elem(), inner, false)
	if err != nil {
		return value{}, err
	}
	return value{
		encode: func(m protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			if v.IsNil() {
				return protoreflect.Value{}, false, nil
			}
			wrap := m.NewField(fd)
			p, set, err := list.encode(wrap.Message(), v.Elem())
			if set {
				wrap.Message().Set(inner, p)
			}
			return wrap, true, err
		},
		decode: func(p protoreflect.Value, v reflect.Value) {
			v.Set(reflect.New(t.Elem()))
			list.decode(p.Message().Get(inner), v.Elem())
		},
	}, nil
}

// listOf is a []T. A list has no presence, so nil and empty arrive alike: as
// nil when the field is omitted when empty, else as an empty list.
func (b *mapper) listOf(t reflect.Type, fd protoreflect.FieldDescriptor, omit bool) (value, error) {
	if t.Kind() != reflect.Slice {
		return value{}, mismatch(t, fd)
	}
	elem, err := b.single(t.Elem(), fd)
	if err != nil {
		return value{}, err
	}
	out := value{
		encode: func(m protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			if v.Len() == 0 {
				return protoreflect.Value{}, false, nil
			}
			list := m.NewField(fd)
			for i := range v.Len() {
				p, _, err := elem.encode(m, v.Index(i))
				if err != nil {
					return protoreflect.Value{}, false, err
				}
				list.List().Append(p)
			}
			return list, true, nil
		},
		decode: func(p protoreflect.Value, v reflect.Value) {
			n := p.List().Len()
			v.Set(reflect.MakeSlice(t, n, n))
			for i := range n {
				elem.decode(p.List().Get(i), v.Index(i))
			}
		},
	}
	if !omit {
		out.unset = func(v reflect.Value) { v.Set(reflect.MakeSlice(t, 0, 0)) }
	}
	return out, nil
}

func mapOf(t reflect.Type, fd protoreflect.FieldDescriptor, omit bool) (value, error) {
	if t.Kind() != reflect.Map || t.Key().Kind() != reflect.String || fd.MapKey().Kind() != protoreflect.StringKind {
		return value{}, mismatch(t, fd)
	}
	elem, ok := scalar(t.Elem(), fd.MapValue())
	if !ok {
		return value{}, mismatch(t, fd)
	}
	out := value{
		encode: func(m protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			p := m.NewField(fd)
			for it := v.MapRange(); it.Next(); {
				e, _, _ := elem.encode(m, it.Value())
				p.Map().Set(protoreflect.ValueOfString(ValidText(it.Key().String())).MapKey(), e)
			}
			return p, v.Len() > 0, nil
		},
		decode: func(p protoreflect.Value, v reflect.Value) {
			v.Set(reflect.MakeMap(t))
			p.Map().Range(func(k protoreflect.MapKey, e protoreflect.Value) bool {
				to := reflect.New(t.Elem()).Elem()
				elem.decode(e, to)
				v.SetMapIndex(reflect.ValueOf(k.String()).Convert(t.Key()), to)
				return true
			})
		},
	}
	if !omit {
		out.unset = func(v reflect.Value) { v.Set(reflect.MakeMap(t)) }
	}
	return out, nil
}

// bytesOf is bytes, or JSON carried as bytes. JSON is compacted, as it is
// inside a JSON answer, and refused if it isn't JSON.
func bytesOf(t reflect.Type, fd protoreflect.FieldDescriptor, omit bool) (value, error) {
	if fd.Kind() != protoreflect.BytesKind {
		return value{}, mismatch(t, fd)
	}
	out := value{
		encode: func(_ protoreflect.Message, v reflect.Value) (protoreflect.Value, bool, error) {
			b := v.Bytes()
			if len(b) == 0 && (omit || t != rawType) {
				return protoreflect.Value{}, false, nil
			}
			if t == rawType {
				var err error
				if b, err = json.Marshal(json.RawMessage(b)); err != nil {
					return protoreflect.Value{}, false, err
				}
			}
			return protoreflect.ValueOfBytes(b), true, nil
		},
		decode: func(p protoreflect.Value, v reflect.Value) { v.SetBytes(p.Bytes()) },
	}
	if !omit && t != rawType {
		out.unset = func(v reflect.Value) { v.SetBytes([]byte{}) }
	}
	return out, nil
}

// UnknownField names a message in m that holds a field this build's schema
// doesn't have, or is "": what a newer build sent.
func UnknownField(m proto.Message) string { return unknownIn(m.ProtoReflect()) }

func unknownIn(m protoreflect.Message) string {
	if len(m.GetUnknown()) > 0 {
		return string(m.Descriptor().FullName())
	}
	found := ""
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap() || fd.Kind() != protoreflect.MessageKind:
		case fd.IsList():
			for i := 0; i < v.List().Len() && found == ""; i++ {
				found = unknownIn(v.List().Get(i).Message())
			}
		default:
			found = unknownIn(v.Message())
		}
		return found == ""
	})
	return found
}
