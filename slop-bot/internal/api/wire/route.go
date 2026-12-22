package wire

import (
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// ErrValue is a query value that can't be its request field.
var ErrValue = errors.New("wire: bad value")

// Request is a call as its handler reads it, beside its body: the values that
// say what it acts on, by name, and the query.
type Request struct {
	Params map[string]string
	Query  url.Values
}

// Shape is what a route's request and answer are made of.
type Shape struct {
	// In and Out are the route's Go types. A nil In has no body to map: the
	// route's request is its parameters and query.
	In, Out reflect.Type
	// Query names the query's values.
	Query []string
	// Request and Response are the RPC's messages. A nil Request isn't mapped:
	// an upload's, which its handler reads as it comes.
	Request, Response protoreflect.MessageDescriptor
	// Stream: Response is one of the stream's messages, Out one item of it.
	Stream bool
}

// Route maps a route's requests and answers to its RPC's messages.
type Route struct {
	in     *fields
	params []protoreflect.FieldDescriptor
	query  []protoreflect.FieldDescriptor
	out    answer
}

// answer is how Out sits in the response.
type answer struct {
	// fields is Out's own mapping, or value the one field it is held in.
	fields *fields
	fd     protoreflect.FieldDescriptor
	value  value
	// opened is a stream's StreamOpened field.
	opened protoreflect.FieldDescriptor
	// ok is an answer that says nothing but that it came.
	ok bool
}

// NewRoute is s's mapping, or the first thing about it that doesn't fit.
func NewRoute(s *Shape) (*Route, error) {
	b := &mapper{done: map[mapping]*fields{}}
	r := &Route{in: &fields{}}
	if s.Request != nil {
		if err := b.requestOf(r, s); err != nil {
			return nil, err
		}
	}
	var err error
	if s.Stream {
		r.out, err = b.itemOf(s.Out, s.Response)
	} else {
		r.out, err = b.answerOf(s.Out, s.Response)
	}
	return r, err
}

// requestOf gives each of the request's fields what it holds: a parameter, a
// field of the body or a query value.
func (b *mapper) requestOf(r *Route, s *Shape) error {
	used := map[protoreflect.Name]bool{}
	if s.In != nil {
		if err := b.addFields(r.in, s.In, nil, s.Request, used); err != nil {
			return err
		}
	}
	for _, n := range s.Query {
		fd := s.Request.Fields().ByName(protoreflect.Name(n))
		if fd == nil || used[fd.Name()] {
			return fmt.Errorf("wire: %s needs a field of its own for %q", s.Request.FullName(), n)
		}
		used[fd.Name()] = true
		r.query = append(r.query, fd)
	}
	// The parameters are the fields declared before any other. One left over
	// after those is a field the Go types lack, not another parameter.
	leading := true
	for i := range s.Request.Fields().Len() {
		fd := s.Request.Fields().Get(i)
		switch {
		case used[fd.Name()]:
			leading = false
		case leading && fd.Kind() == protoreflect.StringKind && !fd.IsList() && !fd.HasPresence():
			r.params = append(r.params, fd)
		default:
			return fmt.Errorf("wire: %s is nothing the route takes", fd.FullName())
		}
	}
	return nil
}

// itemOf is a stream's item: a oneof of StreamOpened and the item's message.
func (b *mapper) itemOf(t reflect.Type, md protoreflect.MessageDescriptor) (answer, error) {
	opened := md.Fields().ByName("opened")
	if opened == nil || md.Fields().Len() != 2 {
		return answer{}, fmt.Errorf("wire: %s isn't a stream's: opened, and an item", md.FullName())
	}
	fd := md.Fields().Get(1 - opened.Index())
	v, err := b.single(t, fd)
	return answer{fd: fd, value: v, opened: opened}, err
}

// answerOf is a whole answer. The response holds Out's fields, or Out itself
// in its one field: a list always, and a struct whose response has one
// message field of a name Out has no field for.
func (b *mapper) answerOf(t reflect.Type, md protoreflect.MessageDescriptor) (answer, error) {
	if t == reflect.TypeFor[api.OK]() && md.Fields().Len() == 0 {
		return answer{ok: true}, nil
	}
	if md.Fields().Len() == 1 {
		fd := md.Fields().Get(0)
		if t.Kind() == reflect.Slice {
			v, err := b.listOf(t, fd, false)
			return answer{fd: fd, value: v}, err
		}
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !hasField(t, fd.Name()) {
			v, err := b.single(t, fd)
			return answer{fd: fd, value: v}, err
		}
	}
	if t.Kind() != reflect.Struct {
		return answer{}, fmt.Errorf("wire: %s can't be %s", t, md.FullName())
	}
	fs, err := b.structOf(t, md)
	return answer{fields: fs}, err
}

func hasField(t reflect.Type, name protoreflect.Name) bool {
	for i := range t.NumField() {
		if tag, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); tag == string(name) {
			return true
		}
	}
	return false
}

// EncodeRequest writes a call into m: params in the order the message declares
// them, and in the body, nil for none.
func (r *Route) EncodeRequest(params []string, query url.Values, in any, m proto.Message) error {
	pm := m.ProtoReflect()
	if v := reflect.ValueOf(in); in != nil && !v.IsNil() {
		if err := r.in.encode(v.Elem(), pm); err != nil {
			return err
		}
	}
	if len(params) != len(r.params) {
		return fmt.Errorf("wire: %s takes %d parameters, given %d", pm.Descriptor().FullName(), len(r.params), len(params))
	}
	for i, fd := range r.params {
		pm.Set(fd, protoreflect.ValueOfString(ValidText(params[i])))
	}
	for name, vals := range query {
		i := slices.IndexFunc(r.query, func(fd protoreflect.FieldDescriptor) bool { return string(fd.Name()) == name })
		if i < 0 {
			return fmt.Errorf("%w: the call takes no %q", ErrValue, name)
		}
		if err := setQuery(pm, r.query[i], vals); err != nil {
			return err
		}
	}
	return nil
}

// setQuery sets a query value as its field's type. A flag is true by being
// there, whatever its value.
func setQuery(m protoreflect.Message, fd protoreflect.FieldDescriptor, vals []string) error {
	if fd.IsList() {
		list := m.Mutable(fd).List()
		for _, v := range vals {
			list.Append(protoreflect.ValueOfString(ValidText(v)))
		}
		return nil
	}
	if fd.Kind() == protoreflect.BoolKind {
		m.Set(fd, protoreflect.ValueOfBool(true))
		return nil
	}
	if len(vals) != 1 {
		return fmt.Errorf("%w: %s given %d times", ErrValue, fd.Name(), len(vals))
	}
	v := vals[0]
	switch fd.Kind() {
	case protoreflect.StringKind:
		m.Set(fd, protoreflect.ValueOfString(ValidText(v)))
	case protoreflect.Int64Kind:
		if v == "" {
			return nil
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("%w: %s: %q isn't a count", ErrValue, fd.Name(), v)
		}
		m.Set(fd, protoreflect.ValueOfInt64(n))
	default:
		if v == "" {
			return nil
		}
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return fmt.Errorf("%w: %s: %q isn't an RFC 3339 time", ErrValue, fd.Name(), v)
		}
		m.Set(fd, protoreflect.ValueOfMessage(timestamppb.New(t).ProtoReflect()))
	}
	return nil
}

// DecodeRequest reads m as its handler takes it, its body into in.
func (r *Route) DecodeRequest(m proto.Message, in any) *Request {
	pm := m.ProtoReflect()
	if v := reflect.ValueOf(in); in != nil {
		r.in.decode(pm, v.Elem())
	}
	out := &Request{Params: map[string]string{}, Query: url.Values{}}
	for _, fd := range r.params {
		out.Params[string(fd.Name())] = pm.Get(fd).String()
	}
	for _, fd := range r.query {
		if pm.Has(fd) {
			out.Query[string(fd.Name())] = queryOf(pm.Get(fd), fd)
		}
	}
	return out
}

func queryOf(v protoreflect.Value, fd protoreflect.FieldDescriptor) []string {
	switch {
	case fd.IsList():
		vals := make([]string, v.List().Len())
		for i := range vals {
			vals[i] = v.List().Get(i).String()
		}
		return vals
	case fd.Kind() == protoreflect.BoolKind:
		return []string{""}
	case fd.Kind() == protoreflect.MessageKind:
		return []string{v.Message().Interface().(*timestamppb.Timestamp).AsTime().Format(time.RFC3339Nano)}
	}
	return []string{v.String()}
}

// EncodeAnswer writes out, a pointer to the route's Out, into m.
func (r *Route) EncodeAnswer(out any, m proto.Message) error {
	if r.out.ok {
		return nil
	}
	v, pm := reflect.ValueOf(out).Elem(), m.ProtoReflect()
	if r.out.fields != nil {
		return r.out.fields.encode(v, pm)
	}
	p, set, err := r.out.value.encode(pm, v)
	if set && err == nil {
		pm.Set(r.out.fd, p)
	}
	return err
}

// DecodeAnswer reads m into out, a pointer to the route's Out. A stream's
// StreamOpened message has none, and is false.
func (r *Route) DecodeAnswer(m proto.Message, out any) bool {
	v, pm := reflect.ValueOf(out).Elem(), m.ProtoReflect()
	switch {
	case r.out.ok:
		v.Set(reflect.ValueOf(api.OK{OK: true}))
	case r.out.fields != nil:
		r.out.fields.decode(pm, v)
	case pm.Has(r.out.fd):
		r.out.value.decode(pm.Get(r.out.fd), v)
	case r.out.opened != nil:
		return false
	case r.out.value.unset != nil:
		r.out.value.unset(v)
	}
	return true
}

// Open makes m a stream's StreamOpened message.
func (r *Route) Open(m proto.Message) {
	pm := m.ProtoReflect()
	pm.Set(r.out.opened, pm.NewField(r.out.opened))
}

// Opened reports whether m is a stream's StreamOpened message.
func (r *Route) Opened(m proto.Message) bool { return m.ProtoReflect().Has(r.out.opened) }
